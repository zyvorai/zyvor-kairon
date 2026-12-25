// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"net/http"

	"github.com/zyvorai/kairon/internal/blastradius"
)

// The blast radius previews only read. Each is scoped like the action it
// previews: the object's namespace, and for an evacuation every namespace
// with a Machine on the node.

func (s *Server) blastOptions(r *http.Request) blastradius.Options {
	return blastradius.Options{Visible: func(ns string) bool { return s.authorizedForNamespace(r.Context(), ns) }}
}

func (s *Server) handleMachineBlastRadius(w http.ResponseWriter, r *http.Request) {
	action := blastradius.Action(r.URL.Query().Get("action"))
	if !blastradius.MachineAction(action) {
		writeError(w, http.StatusBadRequest, "action must be stop, halt, restart or delete")
		return
	}
	m, err := s.Kube.GetMachine(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, blastradius.Machine(r.Context(), s.Kube, m, action, s.blastOptions(r)))
}

func (s *Server) handleSnapshotBlastRadius(w http.ResponseWriter, r *http.Request) {
	snap, err := s.Kube.GetMachineSnapshot(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, blastradius.Snapshot(r.Context(), s.Kube, snap))
}

func (s *Server) handleEvacuateBlastRadius(w http.ResponseWriter, r *http.Request) {
	node := r.URL.Query().Get("node")
	if node == "" {
		writeError(w, http.StatusBadRequest, "node is required")
		return
	}
	report, ok := blastradius.PreviewEvacuation(r.Context(), s.Kube, node, s.blastOptions(r))
	if !ok {
		writeError(w, http.StatusForbidden, "evacuation includes an unauthorized namespace")
		return
	}
	writeJSON(w, http.StatusOK, report)
}
