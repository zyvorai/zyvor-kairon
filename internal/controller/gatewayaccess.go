// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"reflect"
	"strings"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// MachineGateway configures Gateway API machine access
// (spec.access.gateway). The zero value is off: nothing is read or written.
type MachineGateway struct {
	Enabled bool
	// RouteKind is TCPRoute (default) or TLSRoute.
	RouteKind string
	// APIVersion of the route kind, e.g. v1alpha2 (default).
	APIVersion string
	// ParentName/ParentNamespace name the Gateway routes attach to.
	ParentName      string
	ParentNamespace string
	// SSHListener/RDPListener are the default listener sectionNames.
	SSHListener string
	RDPListener string
	// AutoForwardMin/Max bound host ports picked for autoForward.
	AutoForwardMin uint16
	AutoForwardMax uint16
	// ManageListeners lets the controller add and remove TCP listeners
	// (named kairon-*) on the parent Gateway, one per Machine and protocol,
	// with a port from ListenerPortMin..Max. See gatewaylisteners.go.
	ManageListeners bool
	ListenerPortMin uint16
	ListenerPortMax uint16
}

func (g MachineGateway) kind() string {
	if g.RouteKind == "TLSRoute" {
		return "TLSRoute"
	}
	return "TCPRoute"
}

func (g MachineGateway) version() string {
	if g.APIVersion == "" {
		return "v1alpha2"
	}
	return g.APIVersion
}

func (g MachineGateway) portRange() (uint16, uint16) {
	lo, hi := g.AutoForwardMin, g.AutoForwardMax
	if lo == 0 || hi < lo {
		return 20000, 29999
	}
	return lo, hi
}

type accessProto struct {
	name      string
	guestPort uint16
	svcPort   int32
}

var accessProtos = []accessProto{
	{model.AccessProtocolSSH, model.SSHGuestPort, 22},
	{model.AccessProtocolRDP, model.RDPGuestPort, 3389},
}

func (p accessProto) requested(g *model.GatewayAccessSpec) bool {
	if g == nil {
		return false
	}
	if p.name == model.AccessProtocolSSH {
		return g.SSH
	}
	return g.RDP
}

// accessResult is one machine's computed status.
type accessResult struct {
	endpoints []model.GatewayEndpointStatus
	// gateway is the GatewayReady condition; nil leaves it untouched/removed.
	gateway *model.Condition
}

// reconcileMachineAccess publishes spec.access.gateway for every Machine and
// reports the ForwardsPending condition. Machines without an access request
// are untouched apart from clearing leftovers of an earlier one.
func (c *Controller) reconcileMachineAccess(ctx context.Context, machines []model.Machine, nodes []model.Node) {
	nodeIP := map[string]string{}
	for _, n := range nodes {
		nodeIP[n.Metadata.Name] = model.NodeInternalIP(n)
	}
	used := usedHostPorts(machines)

	wanted := false
	for _, m := range machines {
		if m.Metadata.DeletionTimestamp == nil && m.Spec.Access != nil && m.Spec.Access.Gateway.Requested() {
			wanted = true
			break
		}
	}
	// served is only asked when a Machine requests access and the feature is on.
	servedKnown, served := false, false
	if c.MachineGateway.Enabled && wanted {
		ok, err := c.Kube.GatewayRouteServed(ctx, c.MachineGateway.version(), c.MachineGateway.kind())
		if err != nil {
			c.Log.Warn("cannot discover Gateway API; machine gateway access not reconciled this tick", "error", err)
			return
		}
		servedKnown, served = true, ok
	}

	lst := &listenerState{}
	if c.MachineGateway.Enabled && c.MachineGateway.ManageListeners && (!wanted || served) {
		desired := map[string]string{}
		for _, m := range machines {
			g := accessOf(m)
			if m.Metadata.DeletionTimestamp != nil || !g.Requested() {
				continue
			}
			for _, p := range accessProtos {
				if p.requested(g) && c.MachineGateway.wantsManagedListener(p, g) && (p.name != model.AccessProtocolSSH || c.MachineGateway.kind() != "TLSRoute") {
					desired[managedListenerName(m.Namespace(), m.Metadata.Name, p.name)] = m.Namespace()
				}
			}
		}
		lst.ports, lst.fault = c.syncManagedListeners(ctx, desired)
		if lst.fault != nil && !wanted {
			c.Log.Warn("cannot garbage-collect managed Gateway listeners", "reason", lst.fault.reason, "message", lst.fault.msg)
		}
	}

	var owners *listenerOwners
	var ownersErr error
	if served && c.MachineGateway.ParentName != "" {
		owners, ownersErr = c.loadListenerOwners(ctx, namespacesRequestingAccess(machines))
		if ownersErr != nil {
			c.Log.Warn("cannot tell which Gateway listeners are in use; no route is created or changed this tick", "error", ownersErr)
		} else if c.MachineGateway.ManageListeners {
			owners.reserveManaged(machines, c.MachineGateway)
		}
	}

	// Oldest Machine first, so that of several Machines asking for one free
	// listener the same one gets it on every tick and after a restart.
	for _, i := range claimOrder(machines) {
		m := machines[i]
		var res *accessResult
		switch {
		case m.Metadata.DeletionTimestamp != nil:
		case ownersErr != nil && accessOf(m).Requested():
			res = ownershipUnknownResult(m, ownersErr)
		default:
			res = c.machineAccessResult(ctx, m, nodeIP, used, servedKnown && served, servedKnown, lst, owners)
		}
		if err := c.patchMachineAccess(ctx, m, res); err != nil {
			c.Log.Error("machine access status patch failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", err)
			if c.Metrics != nil {
				c.Metrics.ObserveReconcileItemError("machineaccess")
			}
		}
	}
}

// listenerState is this tick's managed-listener sync result.
type listenerState struct {
	ports map[string]int32
	fault *listenerFault
}

func accessOf(m model.Machine) *model.GatewayAccessSpec {
	if m.Spec.Access == nil {
		return nil
	}
	return m.Spec.Access.Gateway
}

func usedHostPorts(machines []model.Machine) map[string]map[uint16]bool {
	used := map[string]map[uint16]bool{}
	for _, m := range machines {
		node := m.Status.NodeName
		if node == "" {
			node = m.Spec.NodeName
		}
		for _, f := range m.Spec.Network.Forwards {
			if used[node] == nil {
				used[node] = map[uint16]bool{}
			}
			used[node][f.HostPort] = true
		}
	}
	return used
}

// machineAccessResult reconciles the Service/EndpointSlice/route for m and
// returns the status to publish. A nil result means no access is requested.
func (c *Controller) machineAccessResult(ctx context.Context, m model.Machine, nodeIP map[string]string, used map[string]map[uint16]bool, served, servedKnown bool, lst *listenerState, owners *listenerOwners) *accessResult {
	g := accessOf(m)
	cfg := c.MachineGateway
	res := &accessResult{}

	// Clean up protocols no longer requested (only possible when enabled:
	// the RBAC to delete exists only then). Managed listeners are removed by
	// syncManagedListeners.
	if cfg.Enabled {
		for _, p := range accessProtos {
			if p.requested(g) || (!hadAccess(m, p.name) && !owners.hasOwnRoute(m, p.name)) {
				continue
			}
			c.deleteAccessObjects(ctx, m, p.name)
		}
	}
	if !g.Requested() {
		return nil
	}
	fail := func(reason, msg string) *accessResult {
		res.gateway = &model.Condition{Type: model.ConditionGatewayReady, Status: "False", Reason: reason, Message: msg}
		return res
	}
	if !cfg.Enabled {
		return fail(model.ReasonGatewayDisabled, "spec.access.gateway is set but machine gateway access is off; enable machineGateway.enabled in the chart (default off)")
	}
	if servedKnown && !served {
		return fail(model.ReasonGatewayAPIMissing, fmt.Sprintf("Gateway API %s %s (gateway.networking.k8s.io/%s) is not served by this cluster; install the Gateway API CRDs (experimental channel for TCPRoute/TLSRoute) and a Gateway controller", cfg.kind(), cfg.version(), cfg.version()))
	}
	if cfg.ParentName == "" {
		return fail(model.ReasonGatewayNoParent, "machineGateway.parentRef.name is not set; routes need a parent Gateway")
	}
	if err := model.ValidateGatewayAccess(m.Spec.Access); err != nil {
		return fail(model.ReasonGatewayReconcileErr, err.Error())
	}
	node := m.Status.NodeName
	if node == "" {
		node = m.Spec.NodeName
	}
	nip := net.ParseIP(nodeIP[node])
	mode := m.Spec.Network.Mode
	bridged := mode == "tap" || mode == "macvtap"
	switch {
	case mode != "" && mode != "user" && !bridged:
		return fail(model.ReasonUnsupportedNetwork, fmt.Sprintf("spec.network.mode %q: gateway access supports user (hostPort forward), tap and macvtap (guest IP)", mode))
	case !bridged && (node == "" || nip == nil):
		return fail(model.ReasonNodeAddressUnknown, "the Machine is not scheduled yet or its node has no InternalIP; the route is created once it is")
	}
	guestIP := ""
	if bridged {
		guestIP = routableGuestIP(m)
		if guestIP == "" {
			return fail(ReasonGuestAddressAbsent, fmt.Sprintf("%s networking: waiting for a cluster-routable guest IP in status.guestIPs (a link-local or in-namespace address is reachable only on its node)", mode))
		}
	}

	var notReady []string
	var firstReason string
	note := func(reason, msg string) {
		notReady = append(notReady, msg)
		if firstReason == "" {
			firstReason = reason
		}
	}
	for _, p := range accessProtos {
		if !p.requested(g) {
			continue
		}
		if p.name == model.AccessProtocolSSH && cfg.kind() == "TLSRoute" {
			note(ReasonRouteKindForSSH, "ssh cannot use a TLSRoute (plain SSH carries no TLS/SNI to route on); use routeKind TCPRoute with machineGateway.manageListeners for one port per Machine")
			continue
		}
		listener, lport := listenerFor(cfg, p, g), int32(0)
		if cfg.wantsManagedListener(p, g) {
			listener = managedListenerName(m.Namespace(), m.Metadata.Name, p.name)
			port, ok := lst.ports[listener]
			if !ok {
				if lst.fault != nil {
					note(lst.fault.reason, p.name+": "+lst.fault.msg)
				} else {
					note(ReasonListenerConflict, p.name+": the managed listener is not on the Gateway yet")
				}
				continue
			}
			lport = port
		}
		// Before anything is created: a listener another route already uses
		// would carry this Machine's clients to that route's backend.
		claim := owners.claimFor(cfg, m, p, g, listener)
		if holder, slot, taken := owners.takenBy(claim); taken {
			if hadAccess(m, p.name) || owners.hasOwnRoute(m, p.name) {
				c.deleteAccessObjects(ctx, m, p.name)
			}
			if cond, _ := model.FindCondition(m.Status.Conditions, model.ConditionGatewayReady); cond.Reason != model.ReasonListenerInUse {
				c.Log.Warn("Gateway listener already in use; no route published", "namespace", m.Namespace(), "machine", m.Metadata.Name, "protocol", p.name, "listener", slot.listener, "heldBy", holder.key())
			}
			note(model.ReasonListenerInUse, listenerInUseMessage(cfg, m, p, slot, holder)+". It is published automatically once the listener is free")
			continue
		}
		var tgt accessTarget
		if bridged {
			tgt = accessTarget{ip: guestIP, port: p.guestPort}
		} else {
			fwd, ok := model.ForwardFor(m.Spec.Network.Forwards, p.guestPort)
			if !ok {
				if !g.AutoForward {
					note(model.ReasonForwardMissing, fmt.Sprintf("%s needs a hostPort forward: add spec.network.forwards [{hostPort: <free port>, guestPort: %d}] (applied live when FluxVM supports it, else when the Machine is recreated) or set spec.access.gateway.autoForward", p.name, p.guestPort))
					continue
				}
				port, perr := c.autoForward(ctx, m, node, p, used)
				if perr != nil {
					note(model.ReasonForwardMissing, fmt.Sprintf("%s: cannot add the forward automatically: %v", p.name, perr))
					continue
				}
				fwd = model.PortForward{HostPort: port, GuestPort: p.guestPort, Protocol: "tcp"}
				m.Spec.Network.Forwards = append(m.Spec.Network.Forwards, fwd)
			}
			tgt = accessTarget{ip: nip.String(), port: fwd.HostPort, hostPort: fwd.HostPort, nodeIP: nip.String()}
		}
		owners.take(claim)
		ep, reason, msg := c.ensureAccessObjects(ctx, m, p, g, tgt, listener, lport, cfg)
		res.endpoints = append(res.endpoints, ep)
		if reason != "" {
			note(reason, msg)
		}
	}
	if len(notReady) > 0 {
		return fail(firstReason, strings.Join(notReady, "; "))
	}
	res.gateway = &model.Condition{Type: model.ConditionGatewayReady, Status: "True", Reason: model.ReasonGatewayReady, Message: "routes accepted by the parent Gateway"}
	return res
}

// accessTarget is where the Service's endpoint points: the node IP and the
// forward's hostPort (user mode), or the guest IP and guest port (bridged).
type accessTarget struct {
	ip       string
	port     uint16
	hostPort uint16
	nodeIP   string
}

// routableGuestIP picks the first cluster-routable address of m's guest
// (status.guestIPs, then guestIP), the same filter `kaironctl expose` uses.
func routableGuestIP(m model.Machine) string {
	cands := append(append([]string{}, m.Status.GuestIPs...), m.Status.GuestIP)
	for _, a := range cands {
		if ip := net.ParseIP(a); ip != nil && kube.RoutableAddress(ip) {
			return ip.String()
		}
	}
	return ""
}

func hadAccess(m model.Machine, protocol string) bool {
	if m.Status.Access == nil {
		return false
	}
	for _, e := range m.Status.Access.Gateway {
		if e.Protocol == protocol {
			return true
		}
	}
	return false
}

// autoForward appends a forward for p on a free host port of node.
func (c *Controller) autoForward(ctx context.Context, m model.Machine, node string, p accessProto, used map[string]map[uint16]bool) (uint16, error) {
	lo, hi := c.MachineGateway.portRange()
	var port uint16
	for cand := uint32(lo); cand <= uint32(hi); cand++ {
		if !used[node][uint16(cand)] {
			port = uint16(cand)
			break
		}
	}
	if port == 0 {
		return 0, fmt.Errorf("no free host port in %d-%d on node %s", lo, hi, node)
	}
	forwards := append(append([]model.PortForward{}, m.Spec.Network.Forwards...), model.PortForward{HostPort: port, GuestPort: p.guestPort, Protocol: "tcp"})
	if err := c.Kube.PatchMachine(ctx, m.Namespace(), m.Metadata.Name, map[string]any{
		"spec": map[string]any{"network": map[string]any{"forwards": forwards}},
	}); err != nil {
		return 0, err
	}
	if used[node] == nil {
		used[node] = map[uint16]bool{}
	}
	used[node][port] = true
	c.Log.Info("added gateway access forward; it applies when the VM runtime is next created", "namespace", m.Namespace(), "machine", m.Metadata.Name, "hostPort", port, "guestPort", p.guestPort)
	return port, nil
}

func (c *Controller) deleteAccessObjects(ctx context.Context, m model.Machine, protocol string) {
	cfg := c.MachineGateway
	name := kube.GatewayAccessName(m.Metadata.Name, protocol)
	if err := c.Kube.DeleteRoute(ctx, cfg.version(), cfg.kind(), m.Namespace(), name); err != nil && !kube.IsNotFound(err) {
		c.Log.Warn("delete gateway access route failed", "namespace", m.Namespace(), "route", name, "error", err)
	}
	// The EndpointSlice is owned by the Service and goes with it. A managed
	// Gateway listener is removed by syncManagedListeners (it is not in the
	// desired set any more).
	if err := c.Kube.DeleteService(ctx, m.Namespace(), name); err != nil && !kube.IsNotFound(err) {
		c.Log.Warn("delete gateway access service failed", "namespace", m.Namespace(), "service", name, "error", err)
	}
}

func machineOwner(m model.Machine) kube.OwnerReference {
	f := false
	return kube.OwnerReference{APIVersion: model.APIVersion, Kind: model.KindMachine, Name: m.Metadata.Name, UID: m.Metadata.UID, BlockOwnerDeletion: &f}
}

func accessLabels(m model.Machine, protocol string) map[string]string {
	return map[string]string{
		kube.LabelGatewayAccess:         m.Metadata.Name,
		kube.LabelGatewayAccessProtocol: protocol,
		model.LabelManagedBy:            model.ManagedByKairon,
	}
}

// ensureAccessObjects creates or repairs the Service, EndpointSlice and
// route for one protocol. reason is non-empty when the route is not ready.
func (c *Controller) ensureAccessObjects(ctx context.Context, m model.Machine, p accessProto, g *model.GatewayAccessSpec, tgt accessTarget, listener string, listenerPort int32, cfg MachineGateway) (ep model.GatewayEndpointStatus, reason, msg string) {
	ns := m.Namespace()
	name := kube.GatewayAccessName(m.Metadata.Name, p.name)
	ep = model.GatewayEndpointStatus{Protocol: p.name, RouteKind: cfg.kind(), Route: name, Service: name, HostPort: int32(tgt.hostPort), NodeIP: tgt.nodeIP, GuestIP: guestOf(tgt), Hostname: g.Hostname, Listener: listener, Port: listenerPort, Managed: listenerPort != 0}
	errOut := func(what string, err error) (model.GatewayEndpointStatus, string, string) {
		return ep, model.ReasonGatewayReconcileErr, fmt.Sprintf("%s %s: %v (check the controller's RBAC for services, endpointslices and %s)", p.name, what, err, kube.RoutePlural(cfg.kind()))
	}

	target := tgt.port
	tp := &kube.IntOrString{Int: int32(target)}
	ports := []kube.ServicePort{{Name: p.name, Protocol: "TCP", Port: p.svcPort, TargetPort: tp}}
	svc, err := c.Kube.GetService(ctx, ns, name)
	if kube.IsNotFound(err) {
		svc, err = c.Kube.CreateService(ctx, ns, kube.Service{
			Metadata: kube.ObjectMeta{Name: name, Namespace: ns, Labels: accessLabels(m, p.name), OwnerReferences: []kube.OwnerReference{machineOwner(m)}},
			Spec:     kube.ServiceSpec{Type: "ClusterIP", Ports: ports},
		})
	} else if err == nil && !servicePortsMatch(svc.Spec.Ports, ports) {
		err = c.Kube.PatchServicePorts(ctx, ns, name, ports)
		svc.Spec.Ports = ports
	}
	if err != nil {
		return errOut("service", err)
	}

	ready := m.Status.Phase == "Running" && model.MachineReady(m)
	slice := desiredAccessSlice(svc, m, p, tgt.ip, target, ready)
	cur, err := c.Kube.GetEndpointSlice(ctx, ns, slice.Metadata.Name)
	switch {
	case kube.IsNotFound(err):
		_, err = c.Kube.CreateEndpointSlice(ctx, ns, slice)
	case err == nil && !kube.SameEndpoints(cur, slice):
		slice.Metadata.ResourceVersion = cur.Metadata.ResourceVersion
		_, err = c.Kube.UpdateEndpointSlice(ctx, ns, slice)
	}
	if err != nil {
		return errOut("endpointslice", err)
	}

	spec := routeSpec(cfg, name, listener, p, g)
	route, err := c.Kube.GetRoute(ctx, cfg.version(), cfg.kind(), ns, name)
	switch {
	case kube.IsNotFound(err):
		route, err = c.Kube.CreateRoute(ctx, cfg.version(), kube.Route{
			Kind:     cfg.kind(),
			Metadata: kube.ObjectMeta{Name: name, Namespace: ns, Labels: accessLabels(m, p.name), OwnerReferences: []kube.OwnerReference{machineOwner(m)}},
			Spec:     spec,
		})
	case err == nil && !jsonEqual(route.Spec, spec):
		err = c.Kube.PatchRouteSpec(ctx, cfg.version(), cfg.kind(), ns, name, spec)
		route.Status.Parents = nil
	}
	if err != nil {
		return errOut("route", err)
	}

	c.fillGatewayEndpoint(ctx, &ep, cfg, listener)
	reason, msg = routeAcceptance(route, cfg, p.name)
	return ep, reason, msg
}

func servicePortsMatch(a, b []kube.ServicePort) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Port != b[i].Port || a[i].Name != b[i].Name || a[i].TargetPort == nil || b[i].TargetPort == nil || a[i].TargetPort.Int != b[i].TargetPort.Int {
			return false
		}
	}
	return true
}

func desiredAccessSlice(svc kube.Service, m model.Machine, p accessProto, nodeIP string, target uint16, ready bool) kube.EndpointSlice {
	t := true
	name, port := p.name, int32(target)
	addrType := "IPv4"
	if ip := net.ParseIP(nodeIP); ip != nil && ip.To4() == nil {
		addrType = "IPv6"
	}
	return kube.EndpointSlice{
		Metadata: kube.ObjectMeta{
			Name:            kube.ExposeSliceName(svc.Metadata.Name),
			Namespace:       svc.Metadata.Namespace,
			Labels:          map[string]string{kube.LabelServiceName: svc.Metadata.Name, kube.LabelEndpointManagedBy: kube.EndpointSliceManager, kube.LabelGatewayAccess: m.Metadata.Name},
			OwnerReferences: []kube.OwnerReference{{APIVersion: "v1", Kind: "Service", Name: svc.Metadata.Name, UID: svc.Metadata.UID, Controller: &t}},
		},
		AddressType: addrType,
		Endpoints:   []kube.Endpoint{{Addresses: []string{nodeIP}, Conditions: kube.EndpointConditions{Ready: &ready}, NodeName: m.Status.NodeName}},
		Ports:       []kube.EndpointPort{{Name: &name, Protocol: "TCP", Port: &port}},
	}
}

func listenerFor(cfg MachineGateway, p accessProto, g *model.GatewayAccessSpec) string {
	l := cfg.SSHListener
	o := g.SSHListener
	if p.name == model.AccessProtocolRDP {
		l, o = cfg.RDPListener, g.RDPListener
	}
	if o != "" {
		return o
	}
	return l
}

func routeSpec(cfg MachineGateway, svcName, listener string, p accessProto, g *model.GatewayAccessSpec) map[string]any {
	parent := map[string]any{"name": cfg.ParentName}
	if cfg.ParentNamespace != "" {
		parent["namespace"] = cfg.ParentNamespace
	}
	if listener != "" {
		parent["sectionName"] = listener
	}
	spec := map[string]any{
		"parentRefs": []any{parent},
		"rules":      []any{map[string]any{"backendRefs": []any{map[string]any{"name": svcName, "port": p.svcPort}}}},
	}
	if cfg.kind() == "TLSRoute" && g.Hostname != "" {
		spec["hostnames"] = []any{g.Hostname}
	}
	return spec
}

// jsonEqual compares want against have after a JSON round trip, ignoring
// fields the apiserver defaulted that want does not name.
func jsonEqual(have, want map[string]any) bool {
	var w any
	b, _ := json.Marshal(want)
	_ = json.Unmarshal(b, &w)
	var h any
	b, _ = json.Marshal(have)
	_ = json.Unmarshal(b, &h)
	return subsetOf(w, h)
}

func subsetOf(want, have any) bool {
	switch w := want.(type) {
	case map[string]any:
		h, ok := have.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range w {
			if !subsetOf(v, h[k]) {
				return false
			}
		}
		return true
	case []any:
		h, ok := have.([]any)
		if !ok || len(h) != len(w) {
			return false
		}
		for i := range w {
			if !subsetOf(w[i], h[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(want, have)
	}
}

// routeAcceptance reads the route's parent status: ready only when the
// configured parent reports Accepted=True (and ResolvedRefs not False).
func routeAcceptance(r kube.Route, cfg MachineGateway, protocol string) (reason, msg string) {
	for _, ps := range r.Status.Parents {
		if ps.ParentRef.Name != cfg.ParentName {
			continue
		}
		accepted := false
		for _, cnd := range ps.Conditions {
			switch {
			case cnd.Type == "Accepted" && cnd.Status == "True":
				accepted = true
			case cnd.Type == "Accepted":
				return model.ReasonRouteNotAccepted, fmt.Sprintf("%s: the parent Gateway did not accept the %s (%s: %s)", protocol, cfg.kind(), cnd.Reason, cnd.Message)
			case cnd.Type == "ResolvedRefs" && cnd.Status == "False":
				return model.ReasonRouteNotAccepted, fmt.Sprintf("%s: the %s backend did not resolve (%s: %s)", protocol, cfg.kind(), cnd.Reason, cnd.Message)
			}
		}
		if accepted {
			return "", ""
		}
	}
	return model.ReasonRoutePending, fmt.Sprintf("%s: waiting for a Gateway controller to accept the %s on Gateway %q", protocol, cfg.kind(), cfg.ParentName)
}

// fillGatewayEndpoint adds the parent Gateway's address, port and hostname.
// Best effort: a Gateway that cannot be read leaves them empty.
func (c *Controller) fillGatewayEndpoint(ctx context.Context, ep *model.GatewayEndpointStatus, cfg MachineGateway, listener string) {
	ns := cfg.ParentNamespace
	if ns == "" {
		ns = model.DefaultNamespace
	}
	gw, err := c.Kube.GetGateway(ctx, ns, cfg.ParentName)
	if err != nil {
		return
	}
	if len(gw.Status.Addresses) > 0 {
		ep.Address = gw.Status.Addresses[0].Value
	}
	for _, l := range gw.Spec.Listeners {
		if l.Name != listener {
			continue
		}
		if ep.Port == 0 {
			ep.Port = l.Port
		}
		if ep.Hostname == "" {
			ep.Hostname = l.Hostname
		}
	}
}

// forwardsPendingCondition reports a spec.network.forwards change the live
// runtime does not have yet. ok is false when there is nothing to say.
func forwardsPendingCondition(m model.Machine) (model.Condition, bool) {
	if m.Status.RuntimeID == "" || !m.Status.AppliedForwardsRecorded {
		return model.Condition{}, false
	}
	if !model.ForwardsDiffer(m.Spec.Network.Forwards, m.Status.AppliedForwards) {
		return model.Condition{}, false
	}
	return model.Condition{
		Type: model.ConditionForwardsPending, Status: "True", Reason: "RuntimeCreatedWithOtherForwards",
		Message: "spec.network.forwards differs from the forwards the VM has. kairon-node applies the difference live through FluxVM (QEMU, user-mode networking, FluxVM with PUT /network/forwards); if this stays True, that is not available here and the change only takes effect when the Machine is recreated",
	}, true
}

// patchMachineAccess writes status.access, GatewayReady and ForwardsPending
// when they changed. res nil means no access is requested.
func (c *Controller) patchMachineAccess(ctx context.Context, m model.Machine, res *accessResult) error {
	conds := m.Status.Conditions
	var access *model.AccessStatus
	if res != nil && len(res.endpoints) > 0 {
		access = &model.AccessStatus{Gateway: res.endpoints}
	}
	if res != nil && res.gateway != nil {
		conds = model.SetCondition(conds, *res.gateway)
	} else {
		conds = dropCondition(conds, model.ConditionGatewayReady)
	}
	if cond, ok := forwardsPendingCondition(m); ok {
		conds = model.SetCondition(conds, cond)
	} else {
		conds = dropCondition(conds, model.ConditionForwardsPending)
	}
	if reflect.DeepEqual(m.Status.Access, access) && conditionsEqual(m.Status.Conditions, conds) {
		return nil
	}
	fields := map[string]any{"conditions": conds, "access": access}
	return c.Kube.PatchMachineStatusFields(ctx, m.Namespace(), m.Metadata.Name, fields)
}

func dropCondition(conds []model.Condition, t string) []model.Condition {
	out := make([]model.Condition, 0, len(conds))
	for _, c := range conds {
		if c.Type != t {
			out = append(out, c)
		}
	}
	return out
}

func conditionsEqual(a, b []model.Condition) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// guestOf is the guest IP a bridged target points at ("" for user mode,
// whose target is the node).
func guestOf(t accessTarget) string {
	if t.nodeIP == "" {
		return t.ip
	}
	return ""
}
