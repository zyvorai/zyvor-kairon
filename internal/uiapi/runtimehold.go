// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

const (
	// restoreRelayTimeout outlasts the node's own bound on a restore.
	restoreRelayTimeout = fluxvm.RestoreTimeout + 15*time.Second
	// restoreHoldTTL outlasts the relay call, so only a restore nobody is
	// waiting for any more expires.
	restoreHoldTTL = restoreRelayTimeout + 2*time.Minute
)

func refuseWhileHeld(w http.ResponseWriter, m model.Machine) bool {
	hold, ok := model.ActiveRuntimeHold(m.Metadata, time.Now())
	if !ok {
		return false
	}
	writeError(w, http.StatusConflict, "a "+hold.Operation+" of this machine is in progress; try again when it finishes (at the latest "+hold.ExpiresAt.UTC().Format(time.RFC3339)+")")
	return true
}

// holdRuntime tells kairon-node to leave the Machine's runtime alone while it
// is restored. The resourceVersion precondition lets only one restore win.
func (s *Server) holdRuntime(ctx context.Context, namespace, name string) (model.RuntimeHold, error) {
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return model.RuntimeHold{}, err
	}
	for attempt := 1; ; attempt++ {
		m, err := s.Kube.GetMachine(ctx, namespace, name)
		if err != nil {
			return model.RuntimeHold{}, err
		}
		if _, ok := model.ActiveRuntimeHold(m.Metadata, time.Now()); ok {
			return model.RuntimeHold{}, &kube.APIError{StatusCode: http.StatusConflict, Body: "another operation on this machine is in progress"}
		}
		hold := model.RuntimeHold{Operation: model.RuntimeHoldRestore, ID: hex.EncodeToString(id[:]), ExpiresAt: time.Now().Add(restoreHoldTTL).UTC().Truncate(time.Second)}
		err = s.patchRuntimeHold(ctx, m, hold.String())
		if err == nil {
			return hold, nil
		}
		// A status write between the read and the patch is routine.
		if !kube.IsConflict(err) || attempt >= 5 {
			return model.RuntimeHold{}, err
		}
	}
}

// releaseRuntime removes the hold if it is still ours. Failing only delays
// kairon-node until the hold expires.
func (s *Server) releaseRuntime(ctx context.Context, namespace, name string, hold model.RuntimeHold) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for attempt := 1; ; attempt++ {
		m, err := s.Kube.GetMachine(ctx, namespace, name)
		if err == nil {
			if m.Metadata.Annotations[model.AnnotationRuntimeHold] != hold.String() {
				return
			}
			if err = s.patchRuntimeHold(ctx, m, nil); err == nil {
				return
			}
		}
		if !kube.IsConflict(err) || attempt >= 5 {
			if s.Log != nil {
				s.Log.Warn("could not release the runtime hold; it expires by itself", "namespace", namespace, "name", name, "expiresAt", hold.ExpiresAt, "error", err)
			}
			return
		}
	}
}

func (s *Server) patchRuntimeHold(ctx context.Context, m model.Machine, value any) error {
	meta := map[string]any{"annotations": map[string]any{model.AnnotationRuntimeHold: value}}
	if m.Metadata.ResourceVersion != "" {
		meta["resourceVersion"] = m.Metadata.ResourceVersion
	}
	return s.Kube.PatchMachine(ctx, m.Namespace(), m.Metadata.Name, map[string]any{"metadata": meta})
}
