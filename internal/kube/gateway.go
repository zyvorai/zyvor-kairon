// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kube

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// Gateway API access for Machines (docs/guides/machine-gateway-access.md).
// Raw REST like the rest of this package: no Gateway API Go SDK.
const (
	GatewayGroup = "gateway.networking.k8s.io"
	// LabelGatewayAccess marks objects kairon-controller owns for a
	// Machine's Gateway access; the value is the Machine name. It is
	// deliberately not LabelExposeMachine, whose Services follow the guest
	// IP instead of the node IP.
	LabelGatewayAccess         = "kairon.zyvor.dev/gateway-access"
	LabelGatewayAccessProtocol = "kairon.zyvor.dev/gateway-access-protocol"
)

// GatewayAccessName is the Service, EndpointSlice base name and route name
// for one protocol of a Machine.
func GatewayAccessName(machine, protocol string) string { return machine + "-gw-" + protocol }

type GatewayListener struct {
	Name          string         `json:"name"`
	Port          int32          `json:"port"`
	Protocol      string         `json:"protocol,omitempty"`
	Hostname      string         `json:"hostname,omitempty"`
	AllowedRoutes *AllowedRoutes `json:"allowedRoutes,omitempty"`
}

// AllowedRoutes is a listener's attachment filter.
type AllowedRoutes struct {
	Kinds []struct {
		Group string `json:"group,omitempty"`
		Kind  string `json:"kind"`
	} `json:"kinds,omitempty"`
	Namespaces *struct {
		From     string `json:"from,omitempty"`
		Selector *struct {
			MatchLabels      map[string]string `json:"matchLabels,omitempty"`
			MatchExpressions []any             `json:"matchExpressions,omitempty"`
		} `json:"selector,omitempty"`
	} `json:"namespaces,omitempty"`
}

type Gateway struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     struct {
		Listeners []GatewayListener `json:"listeners,omitempty"`
	} `json:"spec"`
	Status struct {
		Addresses []struct {
			Type  string `json:"type,omitempty"`
			Value string `json:"value"`
		} `json:"addresses,omitempty"`
	} `json:"status"`
}

type RouteCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

type RouteParentStatus struct {
	ParentRef struct {
		Name        string `json:"name"`
		Namespace   string `json:"namespace,omitempty"`
		SectionName string `json:"sectionName,omitempty"`
	} `json:"parentRef"`
	ControllerName string           `json:"controllerName,omitempty"`
	Conditions     []RouteCondition `json:"conditions,omitempty"`
}

// Route is a TCPRoute or TLSRoute; Spec stays generic.
type Route struct {
	APIVersion string         `json:"apiVersion,omitempty"`
	Kind       string         `json:"kind,omitempty"`
	Metadata   ObjectMeta     `json:"metadata"`
	Spec       map[string]any `json:"spec"`
	Status     struct {
		Parents []RouteParentStatus `json:"parents,omitempty"`
	} `json:"status"`
}

type RouteList struct {
	Items []Route `json:"items"`
}

// RoutePlural maps a route kind to its resource name.
func RoutePlural(kind string) string {
	switch kind {
	case "TLSRoute":
		return "tlsroutes"
	default:
		return "tcproutes"
	}
}

func gatewayPath(version, ns, plural, name string) string {
	p := fmt.Sprintf("/apis/%s/%s/namespaces/%s/%s", GatewayGroup, version, url.PathEscape(ns), plural)
	if name != "" {
		p += "/" + url.PathEscape(name)
	}
	return p
}

// GatewayRouteServed reports whether the API server serves kind at version.
// A missing group or version (Gateway API CRDs not installed) is (false, nil).
func (c *Client) GatewayRouteServed(ctx context.Context, version, kind string) (bool, error) {
	var list struct {
		Resources []struct {
			Name string `json:"name"`
		} `json:"resources"`
	}
	err := c.request(ctx, http.MethodGet, fmt.Sprintf("/apis/%s/%s", GatewayGroup, version), nil, &list, "")
	if IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, r := range list.Resources {
		if r.Name == RoutePlural(kind) {
			return true, nil
		}
	}
	return false, nil
}

// GetGateway reads a Gateway (v1) for its listeners and addresses.
func (c *Client) GetGateway(ctx context.Context, ns, name string) (Gateway, error) {
	var g Gateway
	err := c.request(ctx, http.MethodGet, fmt.Sprintf("/apis/%s/v1/namespaces/%s/gateways/%s", GatewayGroup, url.PathEscape(ns), url.PathEscape(name)), nil, &g, "")
	return g, err
}

// ListRoutes reads every route of kind in the cluster: whether a listener is
// free depends on routes in all namespaces, Kairon's or not.
func (c *Client) ListRoutes(ctx context.Context, version, kind string) ([]Route, error) {
	var l RouteList
	err := c.request(ctx, http.MethodGet, fmt.Sprintf("/apis/%s/%s/%s", GatewayGroup, version, RoutePlural(kind)), nil, &l, "")
	return l.Items, err
}

func (c *Client) GetRoute(ctx context.Context, version, kind, ns, name string) (Route, error) {
	var r Route
	err := c.request(ctx, http.MethodGet, gatewayPath(version, ns, RoutePlural(kind), name), nil, &r, "")
	return r, err
}

func (c *Client) CreateRoute(ctx context.Context, version string, r Route) (Route, error) {
	r.APIVersion = GatewayGroup + "/" + version
	var out Route
	err := c.request(ctx, http.MethodPost, gatewayPath(version, r.Metadata.Namespace, RoutePlural(r.Kind), ""), r, &out, "")
	return out, err
}

// PatchRouteSpec merge-patches spec (arrays replace wholesale).
func (c *Client) PatchRouteSpec(ctx context.Context, version, kind, ns, name string, spec map[string]any) error {
	return c.request(ctx, http.MethodPatch, gatewayPath(version, ns, RoutePlural(kind), name), map[string]any{"spec": spec}, nil, "application/merge-patch+json")
}

func (c *Client) DeleteRoute(ctx context.Context, version, kind, ns, name string) error {
	return c.request(ctx, http.MethodDelete, gatewayPath(version, ns, RoutePlural(kind), name), nil, nil, "")
}

// PatchServicePorts replaces svc ports (merge patch).
func (c *Client) PatchServicePorts(ctx context.Context, ns, name string, ports []ServicePort) error {
	return c.request(ctx, http.MethodPatch, servicesPath(ns)+"/"+url.PathEscape(name), map[string]any{"spec": map[string]any{"ports": ports}}, nil, "application/merge-patch+json")
}

// GetGatewayRaw reads a Gateway as a generic object, so a caller that edits
// spec.listeners round-trips every field it does not know about.
func (c *Client) GetGatewayRaw(ctx context.Context, ns, name string) (map[string]any, error) {
	var g map[string]any
	err := c.request(ctx, http.MethodGet, fmt.Sprintf("/apis/%s/v1/namespaces/%s/gateways/%s", GatewayGroup, url.PathEscape(ns), url.PathEscape(name)), nil, &g, "")
	return g, err
}

// PatchGatewayListeners replaces spec.listeners, guarded by resourceVersion
// so a concurrent edit of the Gateway surfaces as IsConflict instead of
// being overwritten.
func (c *Client) PatchGatewayListeners(ctx context.Context, ns, name, resourceVersion string, listeners []any) error {
	body := map[string]any{
		"metadata": map[string]any{"resourceVersion": resourceVersion},
		"spec":     map[string]any{"listeners": listeners},
	}
	return c.request(ctx, http.MethodPatch, fmt.Sprintf("/apis/%s/v1/namespaces/%s/gateways/%s", GatewayGroup, url.PathEscape(ns), url.PathEscape(name)), body, nil, "application/merge-patch+json")
}
