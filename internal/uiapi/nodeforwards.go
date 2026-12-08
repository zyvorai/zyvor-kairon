// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/zyvorai/kairon/internal/model"
)

type forwardRequest struct {
	Action    string `json:"action"` // add | remove
	HostPort  uint16 `json:"hostPort"`
	GuestPort uint16 `json:"guestPort"`
	Protocol  string `json:"protocol,omitempty"`
}

func forwardProto(p string) string {
	if p == "" {
		return "tcp"
	}
	return strings.ToLower(p)
}

// handleMachineForwards serves POST /api/v1/machines/{ns}/{name}/forwards:
// add or remove one spec.network.forwards entry. A forward is a listening
// port on the node, so adding one follows the create form's rule
// (validateTenantForwards) and respects the Machine's console allow list.
// kairon-node applies the change to a running QEMU guest.
func (s *Server) handleMachineForwards(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	var req forwardRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	proto := forwardProto(req.Protocol)
	if (req.Action != "add" && req.Action != "remove") || (proto != "tcp" && proto != "udp") || req.HostPort == 0 || req.GuestPort == 0 {
		writeError(w, http.StatusBadRequest, "action (add or remove), non-zero hostPort and guestPort, and protocol tcp or udp are required")
		return
	}
	m, err := s.Kube.GetMachine(r.Context(), ns, name)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	username := usernameFromContext(r.Context())
	if m.Metadata.Annotations[model.AnnotationConsoleAllowedUsers] != "" && !s.consoleAuthorized(r.Context(), m, username) {
		writeError(w, http.StatusForbidden, "not authorized to change port forwards of this machine")
		return
	}
	want := model.PortForward{HostPort: req.HostPort, GuestPort: req.GuestPort, Protocol: proto}
	same := func(f model.PortForward) bool {
		return f.HostPort == want.HostPort && f.GuestPort == want.GuestPort && forwardProto(f.Protocol) == proto
	}
	forwards := append([]model.PortForward{}, m.Spec.Network.Forwards...)
	if req.Action == "add" {
		if mode := m.EffectiveNetwork().Mode; mode != "" && mode != "user" {
			writeError(w, http.StatusConflict, fmt.Sprintf("port forwards are a user-mode networking feature; this machine uses %s", mode))
			return
		}
		if m.Spec.Network.NetNS {
			writeError(w, http.StatusConflict, "this machine runs in its own network namespace; node port forwards are not offered for it")
			return
		}
		if err := validateTenantForwards([]model.PortForward{want}, s.isAdminIdentity(r.Context(), username)); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if slices.ContainsFunc(forwards, func(f model.PortForward) bool {
			return f.HostPort == want.HostPort && forwardProto(f.Protocol) == proto
		}) {
			writeError(w, http.StatusConflict, fmt.Sprintf("host port %d/%s is already forwarded by this machine", want.HostPort, proto))
			return
		}
		forwards = append(forwards, want)
	} else {
		i := slices.IndexFunc(forwards, same)
		if i < 0 {
			writeError(w, http.StatusConflict, "this machine has no such port forward")
			return
		}
		// Without a record of what is open, kairon-node would take the
		// shorter list as already applied and leave the port listening.
		if m.Status.RuntimeID != "" && !m.Status.AppliedForwardsRecorded {
			writeError(w, http.StatusConflict, "the node has not recorded this VM's forwards yet; try again once the machine has run")
			return
		}
		forwards = slices.Delete(forwards, i, i+1)
	}
	patch := map[string]any{
		"metadata": map[string]any{"resourceVersion": m.Metadata.ResourceVersion},
		"spec":     map[string]any{"network": map[string]any{"forwards": forwards}},
	}
	if err := s.Kube.PatchMachine(r.Context(), ns, name, patch); err != nil {
		writeUpstreamError(w, err)
		return
	}
	if s.Log != nil {
		s.Log.Info("uiapi port forward "+req.Action, "username", username, "namespace", ns, "name", name, "hostPort", want.HostPort, "guestPort", want.GuestPort, "protocol", proto)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleHibernate is the hibernate power action, refused up front when
// kairon-node already knows FluxVM would refuse it: the refusal would leave
// spec asking for something that cannot happen.
func (s *Server) handleHibernate(w http.ResponseWriter, r *http.Request) {
	m, err := s.Kube.GetMachine(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if c, ok := model.FindCondition(m.Status.Conditions, model.ConditionHibernationSupported); ok && c.Status == "False" && m.Status.Phase == "Running" {
		writeError(w, http.StatusConflict, "cannot hibernate: "+c.Message)
		return
	}
	s.handlePowerMachine(model.PowerStateHibernated)(w, r)
}
