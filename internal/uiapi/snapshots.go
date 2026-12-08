// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"fmt"
	"net/http"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

// createSnapshotRequest mirrors cmdSnapshot's flags exactly.
type createSnapshotRequest struct {
	Name    string `json:"name"`
	Machine string `json:"machine"`
	Class   string `json:"class"`
	// RequireQuiesce is passed through, so a retry keeps the requirement.
	RequireQuiesce bool `json:"requireQuiesce,omitempty"`
}

func (s *Server) handleListSnapshots(w http.ResponseWriter, r *http.Request) {
	items, err := s.Kube.ListMachineSnapshotsNamespace(r.Context(), namespaceParam(r))
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

// handleListAllSnapshots serves GET /api/v1/snapshots?namespace=_all: every
// MachineSnapshot in the namespaces the caller is authorized for.
func (s *Server) handleListAllSnapshots(w http.ResponseWriter, r *http.Request) {
	if !s.allNamespacesAllowed(w, r) {
		return
	}
	items, err := s.Kube.ListMachineSnapshots(r.Context())
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	visible := make([]model.MachineSnapshot, 0, len(items))
	for _, sn := range items {
		if s.authorizedForNamespace(r.Context(), sn.Metadata.Namespace) {
			visible = append(visible, sn)
		}
	}
	writeJSON(w, http.StatusOK, visible)
}

func (s *Server) handleCreateSnapshot(w http.ResponseWriter, r *http.Request) {
	var req createSnapshotRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Machine == "" {
		writeError(w, http.StatusBadRequest, "machine is required")
		return
	}
	ns := namespaceParam(r)
	// A MachineSnapshot copies PVC-backed spec.volumes only; without any the
	// controller can only mark it Failed, so refuse it with the reason.
	machine, err := s.Kube.GetMachine(r.Context(), ns, req.Machine)
	if writeMissingMachine(w, ns, req.Machine, err) {
		return
	}
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if len(machine.Spec.Volumes) == 0 {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("machine %s/%s has no PVC-backed volumes (spec.volumes), so a snapshot of it can only fail; use a VM-state checkpoint instead", ns, req.Machine))
		return
	}
	if req.Name == "" {
		req.Name = resourceName(req.Machine + "-" + time.Now().UTC().Format("20060102-150405"))
	}
	snapshot := model.MachineSnapshot{
		TypeMeta: model.TypeMeta{APIVersion: model.APIVersion, Kind: model.KindMachineSnapshot},
		Metadata: model.ObjectMeta{Name: req.Name, Namespace: ns},
		Spec:     model.MachineSnapshotSpec{MachineName: req.Machine, VolumeSnapshotClassName: req.Class, RequireQuiesce: req.RequireQuiesce},
	}
	out, err := s.Kube.CreateMachineSnapshot(r.Context(), ns, snapshot)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

// handleDeleteSnapshot serves DELETE /api/v1/snapshots/{namespace}/{name},
// the dashboard's counterpart to `kaironctl delete snapshot`.
func (s *Server) handleDeleteSnapshot(w http.ResponseWriter, r *http.Request) {
	if err := s.Kube.DeleteMachineSnapshot(r.Context(), r.PathValue("namespace"), r.PathValue("name")); err != nil {
		writeUpstreamError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
