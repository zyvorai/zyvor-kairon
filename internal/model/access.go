// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"fmt"
	"strings"
)

// Gateway access condition types and reasons (Machine.status.conditions).
const (
	ConditionGatewayReady    = "GatewayReady"
	ConditionForwardsPending = "ForwardsPending"
	// ConditionHibernationSupported is False while FluxVM would refuse to
	// hibernate the running VM (ReasonHotPlugged).
	ConditionHibernationSupported = "HibernationSupported"
	ReasonHotPlugged              = "HotPlugged"
	// ReasonHibernateFailed (condition Hibernated=False) ends a hibernate
	// request: kairon-node does not repeat it until spec changes.
	ReasonHibernateFailed = "HibernateFailed"
	// ConditionRuntimeConfigReady is False while kairon-node cannot apply
	// hotplug, device, egress, throttle or limit settings to a running VM.
	ConditionRuntimeConfigReady = "RuntimeConfigReady"

	ReasonGatewayAPIMissing   = "GatewayAPINotInstalled"
	ReasonGatewayDisabled     = "MachineGatewayDisabled"
	ReasonGatewayNoParent     = "ParentNotConfigured"
	ReasonForwardMissing      = "ForwardMissing"
	ReasonUnsupportedNetwork  = "UnsupportedNetworkMode"
	ReasonNodeAddressUnknown  = "NodeAddressUnknown"
	ReasonRouteNotAccepted    = "RouteNotAccepted"
	ReasonRoutePending        = "RoutePending"
	ReasonListenerInUse       = "ListenerInUse"
	ReasonGatewayReconcileErr = "ReconcileFailed"
	ReasonGatewayReady        = "Ready"

	AccessProtocolSSH = "ssh"
	AccessProtocolRDP = "rdp"

	SSHGuestPort = 22
	RDPGuestPort = 3389
)

// AccessSpec is Machine.spec.access.
type AccessSpec struct {
	Gateway *GatewayAccessSpec `json:"gateway,omitempty"`
}

// GatewayAccessSpec requests Gateway API routes to the Machine's forwarded
// SSH and/or RDP port. The route's backend is a selector-less Service and
// EndpointSlice pointing at the Machine's node IP and the forward's hostPort,
// so the Machine needs a spec.network.forwards entry for each requested port
// (or AutoForward).
type GatewayAccessSpec struct {
	SSH bool `json:"ssh,omitempty"`
	RDP bool `json:"rdp,omitempty"`
	// Hostname is the SNI/Host name for TLSRoute and the address reported in
	// status. Optional for TCPRoute.
	Hostname string `json:"hostname,omitempty"`
	// SSHListener / RDPListener override the parent Gateway listener
	// (sectionName) the route attaches to; empty takes the chart default.
	// A TCPRoute owns its listener port, so with TCPRoute each Machine and
	// protocol needs its own listener; a second one gets ListenerInUse.
	SSHListener string `json:"sshListener,omitempty"`
	RDPListener string `json:"rdpListener,omitempty"`
	// AutoForward lets kairon-controller add the missing spec.network.forwards
	// entries itself (a free host port from the node's configured range).
	// They take effect when the runtime is next created.
	AutoForward bool `json:"autoForward,omitempty"`
}

// Requested reports whether any protocol is asked for.
func (g *GatewayAccessSpec) Requested() bool { return g != nil && (g.SSH || g.RDP) }

// AccessStatus is Machine.status.access.
type AccessStatus struct {
	Gateway []GatewayEndpointStatus `json:"gateway,omitempty"`
}

// GatewayEndpointStatus is one published protocol.
type GatewayEndpointStatus struct {
	Protocol string `json:"protocol"`
	// Address is the parent Gateway's address, Hostname the name to dial
	// (spec.access.gateway.hostname or the listener hostname), Port the
	// listener port.
	Address   string `json:"address,omitempty"`
	Hostname  string `json:"hostname,omitempty"`
	Port      int32  `json:"port,omitempty"`
	RouteKind string `json:"routeKind,omitempty"`
	Route     string `json:"route,omitempty"`
	Service   string `json:"service,omitempty"`
	HostPort  int32  `json:"hostPort,omitempty"`
	// NodeIP is the endpoint for user-mode networking (the forward's
	// hostPort lives on it); GuestIP is the endpoint for tap/macvtap.
	NodeIP  string `json:"nodeIP,omitempty"`
	GuestIP string `json:"guestIP,omitempty"`
	// Listener is the parent Gateway listener the route attaches to;
	// Managed is true when kairon-controller created it.
	Listener string `json:"listener,omitempty"`
	Managed  bool   `json:"managed,omitempty"`
}

// ValidateGatewayAccess checks spec.access.gateway.
func ValidateGatewayAccess(a *AccessSpec) error {
	if a == nil || a.Gateway == nil {
		return nil
	}
	g := a.Gateway
	if g.Hostname != "" {
		if len(g.Hostname) > 253 || strings.ContainsAny(g.Hostname, " /:") || strings.HasPrefix(g.Hostname, ".") || strings.HasSuffix(g.Hostname, ".") {
			return fmt.Errorf("spec.access.gateway.hostname %q is not a valid DNS name", g.Hostname)
		}
	}
	return nil
}

// ForwardFor returns the tcp forward whose guest port is guestPort.
func ForwardFor(forwards []PortForward, guestPort uint16) (PortForward, bool) {
	for _, f := range forwards {
		if f.GuestPort == guestPort && (f.Protocol == "" || strings.EqualFold(f.Protocol, "tcp")) {
			return f, true
		}
	}
	return PortForward{}, false
}

// ForwardsDiffer reports whether the forward lists differ as sets.
func ForwardsDiffer(a, b []PortForward) bool {
	norm := func(l []PortForward) map[PortForward]bool {
		m := map[PortForward]bool{}
		for _, f := range l {
			if f.Protocol == "" {
				f.Protocol = "tcp"
			}
			f.Protocol = strings.ToLower(f.Protocol)
			m[f] = true
		}
		return m
	}
	x, y := norm(a), norm(b)
	if len(x) != len(y) {
		return true
	}
	for k := range x {
		if !y[k] {
			return true
		}
	}
	return false
}

// ConditionRuntimeControllable is False while FluxVM reports an error on a
// VM it still lists as running or paused: the guest runs, but control
// operations on it may fail. kairon-node adds the condition only once there
// is such an error, and sets it True again when the error goes.
const (
	ConditionRuntimeControllable = "RuntimeControllable"
	ReasonControlSocketMissing   = "ControlSocketMissing"
	ReasonRuntimeError           = "RuntimeError"
	ReasonRuntimeControllable    = "Controllable"
)

// ControlSocketMissingPrefix starts FluxVM's report of a QEMU VM whose
// control socket was deleted under it (fluxvm-qemu QMP_SOCKET_LOST). Only a
// new QEMU process brings the socket back.
const ControlSocketMissingPrefix = "QEMU control socket is missing"
