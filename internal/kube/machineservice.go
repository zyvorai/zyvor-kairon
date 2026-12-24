// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kube

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/zyvorai/kairon/internal/model"
)

// A Machine Service is a selectorless Service whose backends are every
// Machine in its namespace carrying the labels named by
// AnnotationMachineSelector. kairon-controller writes its EndpointSlice.
// See docs/design-machine-service-networking.md.
const (
	LabelMachineService       = "kairon.zyvor.dev/machine-service"
	AnnotationMachineSelector = "kairon.zyvor.dev/machine-selector"

	// maxSliceEndpoints is the apiserver's limit for one EndpointSlice.
	maxSliceEndpoints = 1000
)

// ParseMachineSelector reads "k=v,k2=v2". An empty selector is refused, so
// that a Service can never select every Machine by accident.
func ParseMachineSelector(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" || strings.ContainsAny(k, "!<> ") || strings.ContainsAny(v, "=!<> ") {
			return nil, fmt.Errorf("machine selector %q: want key=value[,key=value]", s)
		}
		if prev, dup := out[k]; dup && prev != v {
			return nil, fmt.Errorf("machine selector %q: %q given twice", s, k)
		}
		out[k] = v
	}
	return out, nil
}

// MachineMatches reports whether m carries every label in selector.
func MachineMatches(m model.Machine, selector map[string]string) bool {
	if len(selector) == 0 {
		return false
	}
	for k, v := range selector {
		if got, ok := m.Metadata.Labels[k]; !ok || got != v {
			return false
		}
	}
	return true
}

// MachineEndpoint returns the address m can serve a Machine Service on, or
// why it has none. nodeAddresses are refused: the guest IP is reported by
// the guest, and must not steer a Service onto a node.
func MachineEndpoint(m model.Machine, nodeAddresses map[string]bool) (addr, reason string) {
	switch {
	case m.Metadata.DeletionTimestamp != nil:
		return "", "being deleted"
	case m.Status.Phase != "Running":
		return "", "not Running"
	case m.Spec.Network.VirtualNetwork != nil:
		return "", "on a VirtualNetwork (its guest IP is not reachable from the pod network)"
	case m.Spec.Network.Mode == "" || m.Spec.Network.Mode == "user":
		// The guest agent reports QEMU's private 10.0.2.x here, which in a
		// cluster may well be some pod's address.
		return "", "user-mode networking (needs a tap or macvtap network)"
	}
	ip := net.ParseIP(m.Status.GuestIP)
	switch {
	case ip == nil:
		return "", "no guest IP reported yet"
	case ip.To4() == nil:
		return "", "IPv6 guest IP (Machine Services are IPv4 only)"
	case !RoutableAddress(ip):
		return "", fmt.Sprintf("guest IP %s is reachable only on its node", ip)
	case nodeAddresses[ip.String()]:
		return "", fmt.Sprintf("guest IP %s is a node address", ip)
	}
	return ip.String(), ""
}

// DesiredMachineSlice is the EndpointSlice of Machine Service svc. It has no
// endpoints when the Service also has a pod selector, or its Machine
// selector is missing or malformed.
func DesiredMachineSlice(svc Service, machines []model.Machine, nodeAddresses map[string]bool) (EndpointSlice, error) {
	s := DesiredExposeSlice(svc, nil)
	s.Metadata.Labels = map[string]string{
		LabelServiceName:       svc.Metadata.Name,
		LabelEndpointManagedBy: EndpointSliceManager,
		LabelMachineService:    "true",
	}
	if len(svc.Spec.Selector) > 0 {
		return s, fmt.Errorf("spec.selector is set; a Machine Service must not select pods")
	}
	selector, err := ParseMachineSelector(svc.Metadata.Annotations[AnnotationMachineSelector])
	if err != nil {
		return s, err
	}
	sorted := slices.Clone(machines)
	slices.SortFunc(sorted, func(a, b model.Machine) int { return strings.Compare(a.Metadata.Name, b.Metadata.Name) })
	seen := map[string]bool{}
	for _, m := range sorted {
		if m.Namespace() != svc.Metadata.Namespace || !MachineMatches(m, selector) {
			continue
		}
		addr, _ := MachineEndpoint(m, nodeAddresses)
		if addr == "" || seen[addr] || len(s.Endpoints) == maxSliceEndpoints {
			continue
		}
		seen[addr] = true
		ready := model.MachineReady(m)
		s.Endpoints = append(s.Endpoints, Endpoint{Addresses: []string{addr}, Conditions: EndpointConditions{Ready: &ready}, NodeName: m.Status.NodeName})
	}
	return s, nil
}

// ListMachineServices lists every Machine Service in the cluster.
func (c *Client) ListMachineServices(ctx context.Context) ([]Service, error) {
	var list ServiceList
	err := c.request(ctx, http.MethodGet, "/api/v1/services?labelSelector="+url.QueryEscape(LabelMachineService), nil, &list, "")
	return list.Items, err
}
