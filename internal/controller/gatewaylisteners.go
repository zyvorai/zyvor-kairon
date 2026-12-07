// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

const (
	// ManagedListenerPrefix names every listener kairon-controller creates
	// on the parent Gateway. Only listeners with this prefix are ever
	// edited or removed.
	ManagedListenerPrefix = "kairon-"
	// AnnotationManageListeners must be "true" on the Gateway: the
	// operator's consent, on top of the chart RBAC, to let the controller
	// edit its listeners.
	AnnotationManageListeners = "kairon.zyvor.dev/manage-listeners"

	ReasonGatewayNotManaged  = "GatewayNotManaged"
	ReasonGatewayNotFound    = "ParentGatewayNotFound"
	ReasonListenerConflict   = "ListenerConflict"
	ReasonListenerExhausted  = "ListenerPortsExhausted"
	ReasonRouteKindForSSH    = "RouteKindUnsupported"
	ReasonGuestAddressAbsent = "GuestAddressUnknown"
)

// managedListenerName is the listener name for one Machine protocol. Names
// over 63 characters are shortened with a hash so they stay unique.
func managedListenerName(ns, machine, protocol string) string {
	n := ManagedListenerPrefix + ns + "-" + machine + "-" + protocol
	if len(n) <= 63 {
		return n
	}
	sum := sha256.Sum256([]byte(n))
	return n[:50] + "-" + hex.EncodeToString(sum[:4])
}

// listenerFault is why the managed listeners could not be synced; every
// Machine that needs one gets it as its GatewayReady reason.
type listenerFault struct{ reason, msg string }

// wantsManagedListener reports whether protocol p of g gets a listener the
// controller allocates: manageListeners on, TCPRoute (which owns its port),
// and no listener chosen on the Machine itself (the chart-wide default
// listeners are ignored in this mode).
func (g MachineGateway) wantsManagedListener(p accessProto, spec *model.GatewayAccessSpec) bool {
	explicit := spec.SSHListener
	if p.name == model.AccessProtocolRDP {
		explicit = spec.RDPListener
	}
	return g.ManageListeners && g.kind() == "TCPRoute" && explicit == ""
}

func (g MachineGateway) listenerRange() (uint16, uint16) {
	if g.ListenerPortMin == 0 || g.ListenerPortMax < g.ListenerPortMin {
		return 30000, 30999
	}
	return g.ListenerPortMin, g.ListenerPortMax
}

// syncManagedListeners makes the parent Gateway carry exactly one TCP
// listener per desired name (allocating a free port from the range) and
// removes controller-created listeners nobody wants any more. It returns
// name -> port for the desired set.
func (c *Controller) syncManagedListeners(ctx context.Context, desired map[string]string) (map[string]int32, *listenerFault) {
	cfg := c.MachineGateway
	ns := cfg.ParentNamespace
	if ns == "" {
		ns = model.DefaultNamespace
	}
	gw, err := c.Kube.GetGatewayRaw(ctx, ns, cfg.ParentName)
	if kube.IsNotFound(err) {
		return nil, &listenerFault{ReasonGatewayNotFound, fmt.Sprintf("parent Gateway %s/%s does not exist", ns, cfg.ParentName)}
	}
	if err != nil {
		return nil, &listenerFault{model.ReasonGatewayReconcileErr, fmt.Sprintf("reading Gateway %s/%s: %v (the controller needs gateways get/patch; set machineGateway.manageListeners in the chart)", ns, cfg.ParentName, err)}
	}
	meta, _ := gw["metadata"].(map[string]any)
	if ann, _ := meta["annotations"].(map[string]any); ann[AnnotationManageListeners] != "true" {
		return nil, &listenerFault{ReasonGatewayNotManaged, fmt.Sprintf("Gateway %s/%s is not annotated %s=true, so kairon will not edit its listeners", ns, cfg.ParentName, AnnotationManageListeners)}
	}
	spec, _ := gw["spec"].(map[string]any)
	existing, _ := spec["listeners"].([]any)

	usedPorts := map[int32]bool{}
	have := map[string]int32{}
	var keep []any
	changed := false
	for _, raw := range existing {
		l, _ := raw.(map[string]any)
		name, _ := l["name"].(string)
		port := int32(numberOf(l["port"]))
		usedPorts[port] = true
		if strings.HasPrefix(name, ManagedListenerPrefix) {
			if _, want := desired[name]; !want {
				changed = true // withdrawn Machine or deleted: drop our listener
				delete(usedPorts, port)
				continue
			}
			have[name] = port
		}
		keep = append(keep, raw)
	}

	names := make([]string, 0, len(desired))
	for n := range desired {
		names = append(names, n)
	}
	sort.Strings(names)
	lo, hi := cfg.listenerRange()
	ports := map[int32]string{}
	out := map[string]int32{}
	var fault *listenerFault
	for _, name := range names {
		if p, ok := have[name]; ok {
			out[name] = p
			continue
		}
		var port int32
		for cand := int32(lo); cand <= int32(hi); cand++ {
			if !usedPorts[cand] {
				port = cand
				break
			}
		}
		if port == 0 {
			fault = &listenerFault{ReasonListenerExhausted, fmt.Sprintf("no free listener port in %d-%d on Gateway %s/%s", lo, hi, ns, cfg.ParentName)}
			continue
		}
		usedPorts[port] = true
		ports[port] = name
		out[name] = port
		keep = append(keep, map[string]any{
			"name": name, "port": port, "protocol": "TCP",
			"allowedRoutes": map[string]any{
				"kinds": []any{map[string]any{"group": kube.GatewayGroup, "kind": "TCPRoute"}},
				"namespaces": map[string]any{"from": "Selector", "selector": map[string]any{
					"matchLabels": map[string]any{"kubernetes.io/metadata.name": desired[name]},
				}},
			},
		})
		changed = true
	}
	if changed {
		if keep == nil {
			keep = []any{}
		}
		rv, _ := meta["resourceVersion"].(string)
		if err := c.Kube.PatchGatewayListeners(ctx, ns, cfg.ParentName, rv, keep); err != nil {
			if kube.IsConflict(err) {
				return nil, &listenerFault{ReasonListenerConflict, "the Gateway changed while its listeners were being updated; retrying next tick"}
			}
			return nil, &listenerFault{model.ReasonGatewayReconcileErr, fmt.Sprintf("updating Gateway listeners: %v (check gateways patch RBAC and that the Gateway allows these listeners)", err)}
		}
	}
	if fault != nil {
		return out, fault
	}
	return out, nil
}

func numberOf(v any) float64 {
	f, _ := v.(float64)
	return f
}
