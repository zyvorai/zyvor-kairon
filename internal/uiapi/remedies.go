// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"net/http"

	"github.com/zyvorai/kairon/internal/model"
)

// The routes behind the dashboard's "fix it" buttons that had no route yet.
// Each is one patch or delete the kairon-ui ClusterRole already allows.

// handleDiscardHibernation asks kairon-node to throw a hibernated Machine's
// saved memory away and boot from disk (model.AnnotationDiscardHibernation),
// the way out of a resume that cannot succeed.
func (s *Server) handleDiscardHibernation(w http.ResponseWriter, r *http.Request) {
	namespace, name := r.PathValue("namespace"), r.PathValue("name")
	m, err := s.Kube.GetMachine(r.Context(), namespace, name)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if m.Status.Hibernation == nil {
		writeError(w, http.StatusConflict, "machine has no saved hibernation state to discard")
		return
	}
	patch := map[string]any{"metadata": map[string]any{"annotations": map[string]any{model.AnnotationDiscardHibernation: "true"}}}
	if err := s.Kube.PatchMachine(r.Context(), namespace, name, patch); err != nil {
		writeUpstreamError(w, err)
		return
	}
	if s.Log != nil {
		s.Log.Info("uiapi discard hibernation requested", "username", usernameFromContext(r.Context()), "namespace", namespace, "name", name)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleRearmHealthRestarts clears the automatic-restart counter of a Machine
// whose restart policy gave up, so the policy may restart it again.
func (s *Server) handleRearmHealthRestarts(w http.ResponseWriter, r *http.Request) {
	namespace, name := r.PathValue("namespace"), r.PathValue("name")
	m, err := s.Kube.GetMachine(r.Context(), namespace, name)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if m.Metadata.Annotations[model.AnnotationHealthExhausted] != "true" {
		writeError(w, http.StatusConflict, "the restart policy has not given up on this machine")
		return
	}
	patch := map[string]any{"metadata": map[string]any{"annotations": map[string]any{
		model.AnnotationHealthRestarts:  nil,
		model.AnnotationHealthExhausted: nil,
	}}}
	if err := s.Kube.PatchMachine(r.Context(), namespace, name, patch); err != nil {
		writeUpstreamError(w, err)
		return
	}
	if s.Log != nil {
		s.Log.Info("uiapi health restarts re-armed", "username", usernameFromContext(r.Context()), "namespace", namespace, "name", name)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleDeleteBackupRestore removes the record of a finished
// MachineBackupRestore. One still in progress is refused: deleting it would
// not stop the copy the node is already making.
func (s *Server) handleDeleteBackupRestore(w http.ResponseWriter, r *http.Request) {
	namespace, name := r.PathValue("namespace"), r.PathValue("name")
	restore, err := s.Kube.GetMachineBackupRestore(r.Context(), namespace, name)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if p := restore.Status.Phase; p != "Succeeded" && p != "Failed" {
		writeError(w, http.StatusConflict, "only a finished (Succeeded or Failed) restore can be deleted here")
		return
	}
	if err := s.Kube.DeleteMachineBackupRestore(r.Context(), namespace, name); err != nil {
		writeUpstreamError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type pauseMachineSetRequest struct {
	Paused *bool `json:"paused"`
}

// handlePauseMachineSet sets spec.paused: no replicas are created or deleted
// while it is true.
func (s *Server) handlePauseMachineSet(w http.ResponseWriter, r *http.Request) {
	var req pauseMachineSetRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Paused == nil {
		writeError(w, http.StatusBadRequest, "paused is required")
		return
	}
	patch := map[string]any{"spec": map[string]any{"paused": *req.Paused}}
	if err := s.Kube.PatchMachineSet(r.Context(), r.PathValue("namespace"), r.PathValue("name"), patch); err != nil {
		writeUpstreamError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
