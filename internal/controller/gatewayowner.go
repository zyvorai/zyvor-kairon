// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// One listener, one Machine and protocol.
//
// A TCPRoute has nothing to match on, so Setura sends every connection on a
// TCP listener to one route while reporting every attached route Accepted.
// The route status therefore cannot tell Kairon who is served; Kairon works
// it out from the routes themselves, with Setura's own order (oldest
// creationTimestamp, then "namespace/name"), and publishes no route for
// anyone but that holder. A TLS listener is shared by hostname: there the
// unit that can be held is (listener, hostname).
//
// Nothing is remembered between ticks: the holder is the route that is on the
// listener, so a restarted controller reaches the same answer.

// anyListener stands for every listener of a Gateway: a parentRef without
// sectionName when the Gateway cannot be read.
const anyListener = "*"

const labelNamespaceName = "kubernetes.io/metadata.name"

type listenerSlot struct{ gwNamespace, listener, host string }

func (a listenerSlot) overlaps(b listenerSlot) bool {
	return a.gwNamespace == b.gwNamespace && a.host == b.host &&
		(a.listener == b.listener || a.listener == anyListener || b.listener == anyListener)
}

// routeRef identifies a route holding (or asking for) listener slots.
// machine and protocol are set for Kairon's own routes.
type routeRef struct {
	namespace, name   string
	machine, protocol string
}

func (r routeRef) key() string { return r.namespace + "/" + r.name }

type listenerClaim struct {
	route routeRef
	slots []listenerSlot
}

type listenerOwners struct {
	kind   string
	parent string
	routes map[string]kube.Route // "namespace/name"
	// gateways holds the parent Gateway per namespace; nil: it does not exist.
	gateways map[string]*kube.Gateway
	// held is in precedence order: the first overlapping entry is served.
	held []listenerClaim
	// reserved lists, per managed listener, the routes it was made for.
	reserved map[string][]routeRef
}

type parentTarget struct {
	namespace, sectionName string
	port                   int32
}

func namespacesRequestingAccess(machines []model.Machine) []string {
	var out []string
	for _, m := range machines {
		if accessOf(m).Requested() && !slices.Contains(out, m.Namespace()) {
			out = append(out, m.Namespace())
		}
	}
	return out
}

// loadListenerOwners reads every route and the parent Gateway. namespaces are
// those of the Machines asking for access: without a parentRef namespace a
// route's parent Gateway lives next to the route.
func (c *Controller) loadListenerOwners(ctx context.Context, namespaces []string) (*listenerOwners, error) {
	cfg := c.MachineGateway
	routes, err := c.Kube.ListRoutes(ctx, cfg.version(), cfg.kind())
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w (the controller needs list on %s)", kube.RoutePlural(cfg.kind()), err, kube.RoutePlural(cfg.kind()))
	}
	o := &listenerOwners{kind: cfg.kind(), parent: cfg.ParentName, routes: map[string]kube.Route{}, gateways: map[string]*kube.Gateway{}}
	gwNamespaces := []string{cfg.ParentNamespace}
	if cfg.ParentNamespace == "" {
		gwNamespaces = namespaces
	}
	for _, ns := range gwNamespaces {
		gw, err := c.Kube.GetGateway(ctx, ns, cfg.ParentName)
		switch {
		case kube.IsNotFound(err):
			o.gateways[ns] = nil
		case err != nil:
			return nil, fmt.Errorf("reading Gateway %s/%s: %w", ns, cfg.ParentName, err)
		default:
			o.gateways[ns] = &gw
		}
	}

	sort.Slice(routes, func(i, j int) bool {
		a, b := routeCreated(routes[i]), routeCreated(routes[j])
		if !a.Equal(b) {
			return a.Before(b)
		}
		return routes[i].Metadata.Namespace+"/"+routes[i].Metadata.Name < routes[j].Metadata.Namespace+"/"+routes[j].Metadata.Name
	})
	for _, r := range routes {
		ref := routeRef{namespace: r.Metadata.Namespace, name: r.Metadata.Name}
		if r.Metadata.Labels[model.LabelManagedBy] == model.ManagedByKairon {
			ref.machine = r.Metadata.Labels[kube.LabelGatewayAccess]
			ref.protocol = r.Metadata.Labels[kube.LabelGatewayAccessProtocol]
		}
		o.routes[ref.key()] = r
		if !hasBackend(r) {
			continue
		}
		var slots []listenerSlot
		parents, _ := r.Spec["parentRefs"].([]any)
		for _, raw := range parents {
			p, _ := raw.(map[string]any)
			group, hasGroup := p["group"].(string)
			kind, _ := p["kind"].(string)
			if p["name"] != cfg.ParentName || (hasGroup && group != kube.GatewayGroup) || (kind != "" && kind != "Gateway") {
				continue
			}
			t := parentTarget{namespace: ref.namespace, port: int32(numberOf(p["port"]))}
			if ns, _ := p["namespace"].(string); ns != "" {
				t.namespace = ns
			}
			t.sectionName, _ = p["sectionName"].(string)
			if _, ours := o.gateways[t.namespace]; !ours {
				continue
			}
			slots = append(slots, o.slots(ref.namespace, t, stringList(r.Spec["hostnames"]), rejectedBy(r, cfg.ParentName))...)
		}
		if len(slots) > 0 {
			o.held = append(o.held, listenerClaim{route: ref, slots: slots})
		}
	}
	return o, nil
}

func routeCreated(r kube.Route) time.Time {
	t, _ := time.Parse(time.RFC3339, r.Metadata.CreationTimestamp)
	return t
}

// hasBackend mirrors Setura, which passes over a route with no backendRefs.
func hasBackend(r kube.Route) bool {
	rules, _ := r.Spec["rules"].([]any)
	for _, raw := range rules {
		rule, _ := raw.(map[string]any)
		if refs, _ := rule["backendRefs"].([]any); len(refs) > 0 {
			return true
		}
	}
	return false
}

func rejectedBy(r kube.Route, parent string) bool {
	rejected := false
	for _, ps := range r.Status.Parents {
		if ps.ParentRef.Name != parent {
			continue
		}
		for _, c := range ps.Conditions {
			if c.Type == "Accepted" && c.Status == "True" {
				return false
			}
			if c.Type == "Accepted" && c.Status == "False" {
				rejected = true
			}
		}
	}
	return rejected
}

func stringList(v any) []string {
	var out []string
	list, _ := v.([]any)
	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// slots is what a route in routeNS with this parentRef attaches to. It is
// computed from the specs, not from status, so that a listener that is
// briefly not serving does not free it. rejected (Accepted=False) only
// decides when the namespace selector cannot be evaluated here.
func (o *listenerOwners) slots(routeNS string, t parentTarget, hostnames []string, rejected bool) []listenerSlot {
	gw := o.gateways[t.namespace]
	var out []listenerSlot
	found := false
	if gw != nil {
		for _, l := range gw.Spec.Listeners {
			if (t.sectionName != "" && l.Name != t.sectionName) || (t.port != 0 && l.Port != t.port) {
				continue
			}
			found = true
			allowed, known := listenerAllows(l, o.kind, t.namespace, routeNS)
			if !allowed || (!known && rejected) {
				continue
			}
			for _, h := range o.hosts(hostnames, l.Hostname) {
				out = append(out, listenerSlot{t.namespace, l.Name, h})
			}
		}
	}
	if found {
		return out
	}
	// No such listener (yet): hold it by name, so that two Machines cannot
	// both get a route that attaches once it appears.
	name := t.sectionName
	if name == "" {
		name = anyListener
	}
	for _, h := range o.hosts(hostnames, "") {
		out = append(out, listenerSlot{t.namespace, name, h})
	}
	return out
}

// hosts is the part of a slot a hostname selects: only TLS routes have one.
func (o *listenerOwners) hosts(routeHosts []string, listenerHost string) []string {
	if o.kind != "TLSRoute" {
		return []string{""}
	}
	listenerHost = strings.ToLower(listenerHost)
	if len(routeHosts) == 0 {
		return []string{listenerHost}
	}
	var out []string
	for _, h := range routeHosts {
		if v, ok := intersectHost(strings.ToLower(h), listenerHost); ok {
			out = append(out, v)
		}
	}
	return out
}

// intersectHost is the hostname both a route and a listener accept.
func intersectHost(route, listener string) (string, bool) {
	switch {
	case listener == "":
		return route, true
	case route == "" || route == listener:
		return listener, true
	case strings.HasPrefix(route, "*.") && strings.HasSuffix(listener, route[1:]):
		return listener, true
	case strings.HasPrefix(listener, "*.") && strings.HasSuffix(route, listener[1:]):
		return route, true
	}
	return "", false
}

// listenerAllows applies a listener's protocol and allowedRoutes. known is
// false when it depends on namespace labels the controller does not read;
// allowed is then true.
func listenerAllows(l kube.GatewayListener, kind, gwNS, routeNS string) (allowed, known bool) {
	want := "TCP"
	if kind == "TLSRoute" {
		want = "TLS"
	}
	if l.Protocol != "" && !strings.EqualFold(l.Protocol, want) {
		return false, true
	}
	a := l.AllowedRoutes
	if a != nil && len(a.Kinds) > 0 {
		ok := false
		for _, k := range a.Kinds {
			ok = ok || (k.Kind == kind && (k.Group == "" || k.Group == kube.GatewayGroup))
		}
		if !ok {
			return false, true
		}
	}
	from := "Same"
	if a != nil && a.Namespaces != nil && a.Namespaces.From != "" {
		from = a.Namespaces.From
	}
	switch from {
	case "All":
		return true, true
	case "Same":
		return routeNS == gwNS, true
	case "Selector":
		s := a.Namespaces.Selector
		if s == nil {
			return false, true
		}
		known = len(s.MatchExpressions) == 0
		for k, v := range s.MatchLabels {
			if k != labelNamespaceName {
				known = false
			} else if v != routeNS {
				return false, true
			}
		}
		return true, known
	}
	return false, true
}

// reserveManaged keeps each managed listener for the Machine it was made for,
// even before that Machine has a route.
func (o *listenerOwners) reserveManaged(machines []model.Machine, cfg MachineGateway) {
	o.reserved = map[string][]routeRef{}
	for _, m := range machines {
		g := accessOf(m)
		if m.Metadata.DeletionTimestamp != nil || !g.Requested() {
			continue
		}
		for _, p := range accessProtos {
			if p.requested(g) && cfg.wantsManagedListener(p, g) {
				name := managedListenerName(m.Namespace(), m.Metadata.Name, p.name)
				o.reserved[name] = append(o.reserved[name], accessRouteRef(m, p))
			}
		}
	}
}

func accessRouteRef(m model.Machine, p accessProto) routeRef {
	return routeRef{namespace: m.Namespace(), name: kube.GatewayAccessName(m.Metadata.Name, p.name), machine: m.Metadata.Name, protocol: p.name}
}

// claimFor is what the route for m's protocol p on listener would attach to.
func (o *listenerOwners) claimFor(cfg MachineGateway, m model.Machine, p accessProto, g *model.GatewayAccessSpec, listener string) listenerClaim {
	c := listenerClaim{route: accessRouteRef(m, p)}
	if o == nil {
		return c
	}
	t := parentTarget{namespace: cfg.ParentNamespace, sectionName: listener}
	if t.namespace == "" {
		t.namespace = m.Namespace()
	}
	var hosts []string
	if g.Hostname != "" {
		hosts = []string{g.Hostname}
	}
	c.slots = o.slots(m.Namespace(), t, hosts, false)
	return c
}

// takenBy reports the route that is served instead of c on one of c's slots.
func (o *listenerOwners) takenBy(c listenerClaim) (routeRef, listenerSlot, bool) {
	if o == nil {
		return routeRef{}, listenerSlot{}, false
	}
	for _, s := range c.slots {
		if made := o.reserved[s.listener]; len(made) > 0 && !slices.Contains(made, c.route) {
			return made[0], s, true
		}
		for _, h := range o.held {
			if !slices.ContainsFunc(h.slots, s.overlaps) {
				continue
			}
			if h.route.key() != c.route.key() {
				return h.route, s, true
			}
			break // c's own route is first on this slot
		}
	}
	return routeRef{}, listenerSlot{}, false
}

// take records that c's route is (about to be) on its slots, behind whatever
// is already there.
func (o *listenerOwners) take(c listenerClaim) {
	if o != nil {
		o.held = append(o.held, c)
	}
}

// hasOwnRoute reports whether Kairon's route for m's protocol exists.
func (o *listenerOwners) hasOwnRoute(m model.Machine, protocol string) bool {
	if o == nil {
		return false
	}
	r, ok := o.routes[m.Namespace()+"/"+kube.GatewayAccessName(m.Metadata.Name, protocol)]
	return ok && r.Metadata.Labels[model.LabelManagedBy] == model.ManagedByKairon && r.Metadata.Labels[kube.LabelGatewayAccess] == m.Metadata.Name
}

// listenerInUseMessage names the holder only when it is in the Machine's own
// namespace: readers of this status may have no access to any other.
func listenerInUseMessage(cfg MachineGateway, m model.Machine, p accessProto, slot listenerSlot, holder routeRef) string {
	who := "a route in another namespace"
	switch {
	case holder.namespace != m.Namespace():
	case holder.machine == m.Metadata.Name && holder.protocol != "":
		who = "this Machine's " + holder.protocol + " route"
	case holder.machine != "":
		who = fmt.Sprintf("Machine %q (%s)", holder.machine, holder.protocol)
	default:
		who = fmt.Sprintf("%s %q", cfg.kind(), holder.name)
	}
	listener := fmt.Sprintf("listener %q", slot.listener)
	if slot.listener == anyListener {
		listener = "every listener (no sectionName)"
	}
	if slot.host != "" {
		listener += fmt.Sprintf(" hostname %q", slot.host)
	}
	fix := fmt.Sprintf("give each Machine and protocol its own listener (spec.access.gateway.%sListener)", p.name)
	if cfg.kind() == "TLSRoute" {
		fix = "set a distinct spec.access.gateway.hostname"
	}
	return fmt.Sprintf("%s: %s of Gateway %q is already used by %s, which would receive this Machine's clients, so no route is published for it; %s", p.name, listener, cfg.ParentName, who, fix)
}

// checkGatewayListeners is the admission-time form of the same rule: it
// returns why m's access request names a listener that is already in use, or
// "". Listeners Kairon manages are not named by the request and are skipped.
// A failure to read the cluster allows the write: the reconcile loop is the
// authority, with or without the webhook.
func (c *Controller) checkGatewayListeners(ctx context.Context, m model.Machine) string {
	cfg := c.MachineGateway
	g := accessOf(m)
	if !cfg.Enabled || cfg.ParentName == "" || !g.Requested() {
		return ""
	}
	owners, err := c.loadListenerOwners(ctx, []string{m.Namespace()})
	if err != nil {
		c.Log.Warn("admission: cannot check Gateway listener use; leaving it to the reconcile loop", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", err)
		return ""
	}
	for _, p := range accessProtos {
		if !p.requested(g) || cfg.wantsManagedListener(p, g) || (p.name == model.AccessProtocolSSH && cfg.kind() == "TLSRoute") {
			continue
		}
		claim := owners.claimFor(cfg, m, p, g, listenerFor(cfg, p, g))
		if holder, slot, taken := owners.takenBy(claim); taken {
			return "spec.access.gateway: " + listenerInUseMessage(cfg, m, p, slot, holder)
		}
		owners.take(claim)
	}
	return ""
}

// claimOrder indexes machines oldest first, then by namespace/name.
func claimOrder(machines []model.Machine) []int {
	order := make([]int, len(machines))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := machines[order[i]], machines[order[j]]
		if x, y := a.Metadata.CreationTimestamp, b.Metadata.CreationTimestamp; !x.Equal(y) {
			return x.Before(y)
		}
		return a.Namespace()+"/"+a.Metadata.Name < b.Namespace()+"/"+b.Metadata.Name
	})
	return order
}

// ownershipUnknownResult keeps what was published (it is also what cleanup
// goes by) but does not call it ready.
func ownershipUnknownResult(m model.Machine, err error) *accessResult {
	res := &accessResult{gateway: &model.Condition{
		Type: model.ConditionGatewayReady, Status: "False", Reason: model.ReasonGatewayReconcileErr,
		Message: fmt.Sprintf("cannot tell whether the Gateway listener is free, so no route is created or changed: %v", err),
	}}
	if m.Status.Access != nil {
		res.endpoints = m.Status.Access.Gateway
	}
	return res
}
