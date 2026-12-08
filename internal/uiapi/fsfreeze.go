// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"fmt"
	"net/http"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

// Guest filesystem freeze (qemu-guest-agent fsfreeze), as opposed to
// handleFreeze, which suspends the whole VMM process. These write the same
// request kaironctl freeze does, so kairon-node freezes, confirms, and thaws
// by itself at the deadline.

const (
	defaultFsFreeze = 5 * time.Minute
	maxFsFreeze     = time.Hour
)

type fsFreezeRequest struct {
	TimeoutSeconds int64 `json:"timeoutSeconds,omitempty"`
}

// fsFreezeAccess is the same admin gate requireFreezeAccess applies.
func (s *Server) fsFreezeAccess(w http.ResponseWriter, r *http.Request) (model.Machine, bool) {
	namespace, name := r.PathValue("namespace"), r.PathValue("name")
	m, err := s.Kube.GetMachine(r.Context(), namespace, name)
	if err != nil {
		writeUpstreamError(w, err)
		return m, false
	}
	username := usernameFromContext(r.Context())
	if !s.isAdminIdentity(r.Context(), username) {
		writeError(w, http.StatusForbidden, "freezing/thawing guest filesystems requires an admin account")
		return m, false
	}
	if !s.consoleAuthorized(r.Context(), m, username) {
		writeError(w, http.StatusForbidden, "not authorized to freeze/thaw this machine")
		return m, false
	}
	return m, true
}

func (s *Server) patchFsFreeze(w http.ResponseWriter, r *http.Request, until any, action string) {
	namespace, name := r.PathValue("namespace"), r.PathValue("name")
	patch := map[string]any{"metadata": map[string]any{"annotations": map[string]any{model.AnnotationFsFreezeUntil: until}}}
	if err := s.Kube.PatchMachine(r.Context(), namespace, name, patch); err != nil {
		writeUpstreamError(w, err)
		return
	}
	if s.Log != nil {
		s.Log.Info("uiapi guest filesystem "+action+" requested", "username", usernameFromContext(r.Context()), "namespace", namespace, "name", name)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleFsFreeze serves POST /api/v1/machines/{ns}/{name}/fsfreeze. 204 means
// the request is recorded; the freeze is confirmed by the Machine's
// kairon.zyvor.dev/fs-frozen annotation.
func (s *Server) handleFsFreeze(w http.ResponseWriter, r *http.Request) {
	var req fsFreezeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	timeout := defaultFsFreeze
	if req.TimeoutSeconds != 0 {
		if req.TimeoutSeconds < 0 || req.TimeoutSeconds > int64(maxFsFreeze/time.Second) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("timeoutSeconds must be 1-%d", int64(maxFsFreeze/time.Second)))
			return
		}
		timeout = time.Duration(req.TimeoutSeconds) * time.Second
	}
	m, ok := s.fsFreezeAccess(w, r)
	if !ok {
		return
	}
	switch {
	case !m.Spec.GuestAgent.Enabled:
		writeError(w, http.StatusConflict, "a guest filesystem freeze needs the guest agent (spec.guestAgent.enabled)")
	case m.Status.Phase != "Running" || m.DesiredPowerState() != "Running":
		writeError(w, http.StatusConflict, "a guest filesystem freeze needs a Running machine")
	case m.Metadata.Annotations[model.AnnotationQuiesceRequest] != "" || m.Metadata.Annotations[model.AnnotationQuiesceStatus] != "":
		writeError(w, http.StatusConflict, "a snapshot is freezing this guest; try again when it has finished")
	default:
		s.patchFsFreeze(w, r, time.Now().Add(timeout).UTC().Format(time.RFC3339), "freeze")
	}
}

// handleFsThaw serves POST /api/v1/machines/{ns}/{name}/fsthaw.
func (s *Server) handleFsThaw(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.fsFreezeAccess(w, r); !ok {
		return
	}
	s.patchFsFreeze(w, r, nil, "thaw")
}
