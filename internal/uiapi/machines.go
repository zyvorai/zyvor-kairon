// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

// setPriorityRequest is handleSetMachinePriority's own request body --
// deliberately just the one field, mirroring cmdEditMachine's own
// "priority is the one Machine-spec field this project's edit verb
// supports patching after creation" posture (see kaironctl's own
// cmdEditMachine doc comment and docs/guides/machine-placement.md).
type setPriorityRequest struct {
	Priority int32 `json:"priority"`
}

// createMachineRequest mirrors cmd/kaironctl's cmdCreate flags exactly
// (image/cpu/memory/backend/network/netns/forward/hostname/user/ssh-key/
// package/runcmd), not the full MachineSpec -- the UI's create form offers
// the same surface kaironctl create does, not every field a Machine
// manifest could theoretically set.
type createMachineRequest struct {
	Name   string `json:"name"`
	CPU    string `json:"cpu"`
	Memory string `json:"memory"`
	// Exactly one of Image (a path on the node), ImageRef (a MachineImage),
	// CatalogName (a node catalog entry), UploadedImage (the image store) or
	// OCIImage (a containerDisk pinned by Digest; administrators only).
	Image             string              `json:"image"`
	ImageRef          string              `json:"imageRef,omitempty"`
	CatalogName       string              `json:"catalogName,omitempty"`
	UploadedImage     string              `json:"uploadedImage,omitempty"`
	OCIImage          string              `json:"ociImage,omitempty"`
	Digest            string              `json:"digest,omitempty"`
	Backend           string              `json:"backend"`
	Network           string              `json:"network"`
	NetNS             bool                `json:"netns"`
	Forwards          []model.PortForward `json:"forwards,omitempty"`
	Hostname          string              `json:"hostname,omitempty"`
	GuestUser         string              `json:"guestUser,omitempty"`
	SSHAuthorizedKeys []string            `json:"sshAuthorizedKeys,omitempty"`
	Packages          []string            `json:"packages,omitempty"`
	RunCmd            []string            `json:"runCmd,omitempty"`
	// Telecom fields (the dashboard's advanced section). Absent on the
	// default request, which then builds exactly the spec it always did.
	Topology   *model.TopologySpec   `json:"topology,omitempty"`
	Hugepages  bool                  `json:"hugepages,omitempty"`
	CPUPinning bool                  `json:"cpuPinning,omitempty"`
	Devices    []model.MachineDevice `json:"devices,omitempty"`
	// MaxLifetimeSeconds sets spec.lifecycle: the Machine is deleted this
	// long after creation. 0 (the default) means it does not expire.
	MaxLifetimeSeconds int64 `json:"maxLifetimeSeconds,omitempty"`
}

// lifetimeRequest either moves the expiry later or removes it. Neither can
// shorten a Machine's life.
type lifetimeRequest struct {
	ExtendSeconds int64 `json:"extendSeconds,omitempty"`
	KeepForever   bool  `json:"keepForever,omitempty"`
}

func (s *Server) handleListMachines(w http.ResponseWriter, r *http.Request) {
	items, err := s.Kube.ListMachinesNamespace(r.Context(), namespaceParam(r))
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

// handleListAllMachines serves GET /api/v1/machines?namespace=_all: every
// Machine in every namespace the caller is authorized for. With namespace
// scoping on, a caller without a per-operator identity is refused (the same
// rule requireNamespace applies) and everyone else sees only the namespaces
// authorizedForNamespace grants -- an admin identity sees all of them.
func (s *Server) handleListAllMachines(w http.ResponseWriter, r *http.Request) {
	if !s.allNamespacesAllowed(w, r) {
		return
	}
	items, err := s.Kube.ListMachines(r.Context())
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	visible := make([]model.Machine, 0, len(items))
	for _, m := range items {
		if s.authorizedForNamespace(r.Context(), m.Namespace()) {
			visible = append(visible, m)
		}
	}
	writeJSON(w, http.StatusOK, visible)
}

func (s *Server) handleGetMachine(w http.ResponseWriter, r *http.Request) {
	m, err := s.Kube.GetMachine(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) handleCreateMachine(w http.ResponseWriter, r *http.Request) {
	var req createMachineRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	// A registry reference makes the node connect to a host of the caller's
	// choosing, which the other image sources do not allow a tenant.
	if req.OCIImage != "" && !s.isAdminIdentity(r.Context(), usernameFromContext(r.Context())) {
		writeError(w, http.StatusForbidden, "only administrators may create a Machine from an OCI image reference")
		return
	}
	image, code, err := s.createImageSpec(req)
	if err != nil {
		writeError(w, code, err.Error())
		return
	}
	if req.CPU == "" {
		req.CPU = "2"
	}
	if req.Memory == "" {
		req.Memory = "2Gi"
	}
	if req.Backend == "" {
		req.Backend = "qemu"
	}
	if req.Network == "" {
		req.Network = "user"
	}
	if err := validateTenantForwards(req.Forwards, s.isAdminIdentity(r.Context(), usernameFromContext(r.Context()))); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := model.ValidateQuantities(model.ResourceSpec{CPU: req.CPU, Memory: req.Memory}); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.MaxLifetimeSeconds < 0 || req.MaxLifetimeSeconds > int64(model.MaxLifetimeLimit/time.Second) {
		writeError(w, http.StatusBadRequest, "maxLifetimeSeconds is out of range")
		return
	}
	ns := namespaceParam(r)
	m := model.Machine{
		TypeMeta: model.TypeMeta{APIVersion: model.APIVersion, Kind: model.KindMachine},
		Metadata: model.ObjectMeta{Name: req.Name, Namespace: ns},
		Spec: model.MachineSpec{
			Image:     image,
			Resources: model.ResourceSpec{CPU: req.CPU, Memory: req.Memory},
			Runtime:   model.RuntimeSpec{Backend: req.Backend},
			Network:   model.NetworkSpec{Mode: req.Network, NetNS: req.NetNS, Forwards: req.Forwards},
			CloudInit: model.CloudInitSpec{
				Hostname:          req.Hostname,
				User:              req.GuestUser,
				SSHAuthorizedKeys: req.SSHAuthorizedKeys,
				Packages:          req.Packages,
				RunCmd:            req.RunCmd,
			},
			PowerState: "Running",
			Topology:   req.Topology,
			Devices:    req.Devices,
		},
	}
	m.Spec.Resources.Hugepages = req.Hugepages
	m.Spec.Resources.CPUPinning = req.CPUPinning
	if req.MaxLifetimeSeconds > 0 {
		m.Spec.Lifecycle = &model.LifecycleSpec{MaxLifetimeSeconds: req.MaxLifetimeSeconds}
	}
	// Same check kaironctl create and the admission webhook run, so a bad
	// combination fails here with the webhook's message instead of upstream.
	if err := model.ValidateTopology(m.Spec); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := s.Kube.CreateMachine(r.Context(), ns, m)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleDeleteMachine(w http.ResponseWriter, r *http.Request) {
	if err := s.Kube.DeleteMachine(r.Context(), r.PathValue("namespace"), r.PathValue("name")); err != nil {
		writeUpstreamError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleSetMachinePriority patches spec.priority via the exact same
// single-field merge-patch pattern handlePowerMachine already uses for
// spec.powerState -- the dashboard's own counterpart to
// `kaironctl edit machine NAME --priority N`
// (docs/guides/machine-placement.md's "Scheduling priority" section),
// which until now was kaironctl/kubectl-only. Any int32 is accepted,
// including negative or zero (the field's own default) -- there's no
// fixed range for priority, same posture kaironctl's own cmdEditMachine
// already takes. Reuses the ClusterRole's existing "patch" grant on
// machines (already required for power actions); no new RBAC.
func (s *Server) handleSetMachinePriority(w http.ResponseWriter, r *http.Request) {
	var req setPriorityRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	patch := map[string]any{"spec": map[string]any{"priority": req.Priority}}
	if err := s.Kube.PatchMachine(r.Context(), r.PathValue("namespace"), r.PathValue("name"), patch); err != nil {
		writeUpstreamError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleMachineLifetime extends or clears spec.lifecycle.maxLifetimeSeconds,
// the dashboard's counterpart to `kaironctl edit machine NAME
// --extend-lifetime|--keep-forever`. It needs the "patch" grant on machines.
func (s *Server) handleMachineLifetime(w http.ResponseWriter, r *http.Request) {
	var req lifetimeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	maxSeconds := int64(model.MaxLifetimeLimit / time.Second)
	if req.KeepForever == (req.ExtendSeconds != 0) || req.ExtendSeconds < 0 || req.ExtendSeconds > maxSeconds {
		writeError(w, http.StatusBadRequest, "send either a positive extendSeconds or keepForever: true")
		return
	}
	_, err := s.Kube.ChangeMachineLifetime(r.Context(), r.PathValue("namespace"), r.PathValue("name"), time.Duration(req.ExtendSeconds)*time.Second, req.KeepForever)
	switch {
	case errors.Is(err, model.ErrNoExpiry), errors.Is(err, model.ErrBeingDeleted):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		writeUpstreamError(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// handlePowerMachine returns a handler for the given desired powerState --
// shared by the start/stop/pause/resume routes, mirroring cmdPower's
// single spec.powerState merge-patch (internal/kube.Client.PatchMachine).
func (s *Server) handlePowerMachine(state string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		patch := map[string]any{"spec": map[string]any{"powerState": state}}
		if err := s.Kube.PatchMachine(r.Context(), r.PathValue("namespace"), r.PathValue("name"), patch); err != nil {
			writeUpstreamError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// privilegedPortMax is the highest privileged TCP/UDP port. User-mode forwards
// bind on the node's network (kairon-node runs with hostNetwork), so a tenant
// asking for a privileged host port could squat well-known node ports.
const privilegedPortMax = 1023

// validateTenantForwards rejects forwards that bind privileged host ports unless
// the caller is an administrator, and zero ports for everyone.
func validateTenantForwards(forwards []model.PortForward, admin bool) error {
	for _, f := range forwards {
		if f.HostPort == 0 || f.GuestPort == 0 {
			return fmt.Errorf("port forward needs a non-zero hostPort and guestPort")
		}
		if !admin && f.HostPort <= privilegedPortMax {
			return fmt.Errorf("hostPort %d is a privileged port; only administrators may forward ports 1-%d", f.HostPort, privilegedPortMax)
		}
	}
	return nil
}
