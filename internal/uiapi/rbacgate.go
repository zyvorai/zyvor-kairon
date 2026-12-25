// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

// Per-action Kubernetes RBAC (ui.auth.rbacActions, off by default). When on,
// every route listed in routeRules below must be allowed by a
// SubjectAccessReview for the caller's mapped Kubernetes identity, in
// addition to (never instead of) every gate the route already has. A route
// that is in neither list is refused. See
// docs/guides/kairon-ui-rbac-actions.md.

const (
	kaironGroup = "kairon.zyvor.dev"
	fleetGroup  = "fleet.kairon.zyvor.dev"

	// localRBACPrefix namespaces ui.auth.users[] accounts so that a local
	// account can never be mistaken for a real cluster user of the same name.
	localRBACPrefix = "kairon-ui:"

	rbacReviewTimeout = 10 * time.Second
)

// accessCheck is one question for the authorizer.
type accessCheck struct {
	group, resource, subresource, verb string
	namespace, name                    string
}

type routeRule func(s *Server, r *http.Request) []accessCheck

// machineSub checks a virtual subresource of one Machine.
func machineSub(subresource, verb string) routeRule {
	return func(_ *Server, r *http.Request) []accessCheck {
		return []accessCheck{{kaironGroup, "machines", subresource, verb, r.PathValue("namespace"), r.PathValue("name")}}
	}
}

// named checks a real (or virtual) resource addressed by {namespace}/{name}.
func named(resource, subresource, verb string) routeRule {
	return func(_ *Server, r *http.Request) []accessCheck {
		return []accessCheck{{kaironGroup, resource, subresource, verb, r.PathValue("namespace"), r.PathValue("name")}}
	}
}

// inQueryNamespace checks a verb on a collection in ?namespace=.
func inQueryNamespace(resource, verb string) routeRule {
	return func(_ *Server, r *http.Request) []accessCheck {
		return []accessCheck{{group: kaironGroup, resource: resource, verb: verb, namespace: namespaceParam(r)}}
	}
}

// nodeRuntime checks the cluster-scoped virtual resource "noderuntimes",
// which stands for one node's FluxVM (sandboxes, templates, catalog, pools).
func nodeRuntime(verb string) routeRule {
	return func(_ *Server, r *http.Request) []accessCheck {
		return []accessCheck{{group: kaironGroup, resource: "noderuntimes", verb: verb, name: r.PathValue("node")}}
	}
}

func clusterWide(resource, verb string) routeRule {
	return func(_ *Server, _ *http.Request) []accessCheck {
		return []accessCheck{{group: kaironGroup, resource: resource, verb: verb}}
	}
}

func consoleTicketRule(_ *Server, r *http.Request) []accessCheck {
	sub, verb := "console", "get"
	if strings.HasPrefix(r.URL.Query().Get("kind"), "guestfs") {
		sub, verb = "guestfs", "create"
	}
	return []accessCheck{{kaironGroup, "machines", sub, verb, r.PathValue("namespace"), r.PathValue("name")}}
}

func forkRule(s *Server, r *http.Request) []accessCheck {
	return append(machineSub("fork", "create")(s, r), accessCheck{group: kaironGroup, resource: "machines", verb: "create", namespace: r.PathValue("namespace")})
}

func agentSessionProxyRule(_ *Server, r *http.Request) []accessCheck {
	rest := r.PathValue("rest")
	first, _, _ := strings.Cut(rest, "/")
	sub := "exec"
	switch {
	case first == "grants":
		sub = "grants"
	case first == "approvals" && r.Method != http.MethodGet && r.Method != http.MethodHead:
		sub = "approve"
	}
	verb := "create"
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		verb = "get"
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	checks := []accessCheck{{kaironGroup, "agentsessions", sub, verb, ns, name}}
	if rest == "fork" && r.Method == http.MethodPost {
		checks = append(checks, accessCheck{group: kaironGroup, resource: "agentsessions", verb: "create", namespace: ns})
	}
	return checks
}

func fleetCreateRule(_ *Server, r *http.Request) []accessCheck {
	return []accessCheck{{group: fleetGroup, resource: r.PathValue("resource"), verb: "create", namespace: namespaceParam(r)}}
}

func fleetDeleteRule(_ *Server, r *http.Request) []accessCheck {
	return []accessCheck{{fleetGroup, r.PathValue("resource"), "", "delete", r.PathValue("namespace"), r.PathValue("name")}}
}

func selftestRule(verb string) routeRule {
	return func(s *Server, _ *http.Request) []accessCheck {
		ns := s.SelftestNamespace
		if ns == "" {
			ns = "default"
		}
		return []accessCheck{{group: kaironGroup, resource: "machines", verb: verb, namespace: ns}}
	}
}

// routeRules lists every route that reaches a guest, a guest's disk or
// memory, a node runtime, or that changes something. The key is the exact
// ServeMux pattern. TestEveryRouteClassified fails for a route missing from
// both this table and rbacExemptRoutes.
var routeRules = map[string]routeRule{
	// Guest access.
	"POST /api/v1/machines/{namespace}/{name}/console/ticket":            consoleTicketRule,
	"GET /api/v1/machines/{namespace}/{name}/portforward":                machineSub("portforward", "create"),
	"POST /api/v1/machines/{namespace}/{name}/exec":                      machineSub("exec", "create"),
	"POST /api/v1/machines/{namespace}/{name}/agent-exec":                machineSub("exec", "create"),
	"POST /api/v1/machines/{namespace}/{name}/agent-file/put":            machineSub("files", "create"),
	"POST /api/v1/machines/{namespace}/{name}/agent-file/get":            machineSub("files", "get"),
	"/api/v1/machines/{namespace}/{name}/sandbox-http/{port}/{rest...}":  machineSub("proxy", "create"),
	"GET /api/v1/machines/{namespace}/{name}/logs":                       machineSub("logs", "get"),
	"POST /api/v1/machines/{namespace}/{name}/qga/firewall/open":         machineSub("firewall", "update"),
	"POST /api/v1/machines/{namespace}/{name}/qga/firewall/close":        machineSub("firewall", "update"),
	"POST /api/v1/machines/{namespace}/{name}/forwards":                  machineSub("forwards", "update"),
	"POST /api/v1/machines/{namespace}/{name}/network-capture":           machineSub("networkcapture", "create"),
	"GET /api/v1/machines/{namespace}/{name}/network-capture":            machineSub("networkcapture", "get"),
	"GET /api/v1/machines/{namespace}/{name}/network-capture/{token}":    machineSub("networkcapture", "get"),
	"GET /api/v1/machines/{namespace}/{name}/network-flows":              machineSub("networkcapture", "get"),
	"GET /api/v1/machines/{namespace}/{name}/network-drops":              machineSub("networkcapture", "get"),
	"POST /api/v1/machines/{namespace}/{name}/diagnostics":               machineSub("diagnostics", "create"),
	"GET /api/v1/machines/{namespace}/{name}/diagnostics/{token}":        machineSub("diagnostics", "get"),
	"DELETE /api/v1/machines/{namespace}/{name}/diagnostics/{token}":     machineSub("diagnostics", "delete"),
	"GET /api/v1/machines/{namespace}/{name}/diagnostics/{token}/{file}": machineSub("diagnostics", "get"),
	"POST /api/v1/machines/{namespace}/{name}/vm-snapshot":               machineSub("vmsnapshots", "create"),
	"GET /api/v1/machines/{namespace}/{name}/vm-snapshots":               machineSub("vmsnapshots", "get"),
	"DELETE /api/v1/machines/{namespace}/{name}/vm-snapshots/{tag}":      machineSub("vmsnapshots", "delete"),
	"POST /api/v1/machines/{namespace}/{name}/vm-restore-snapshot":       machineSub("vmrestore", "update"),
	"/api/v1/agentsessions/{namespace}/{name}/{rest...}":                 agentSessionProxyRule,
	"GET /api/v1/exports/{namespace}/{name}/download":                    named("machineexports", "download", "get"),
	"POST /api/v1/exports/{namespace}/{name}/link":                       named("machineexports", "download", "get"),

	// Power and runtime state.
	"POST /api/v1/machines/{namespace}/{name}/start":                 machineSub("start", "update"),
	"POST /api/v1/machines/{namespace}/{name}/stop":                  machineSub("stop", "update"),
	"POST /api/v1/machines/{namespace}/{name}/pause":                 machineSub("pause", "update"),
	"POST /api/v1/machines/{namespace}/{name}/resume":                machineSub("resume", "update"),
	"POST /api/v1/machines/{namespace}/{name}/halt":                  machineSub("halt", "update"),
	"POST /api/v1/machines/{namespace}/{name}/hibernate":             machineSub("hibernate", "update"),
	"POST /api/v1/machines/{namespace}/{name}/discard-hibernation":   machineSub("hibernate", "update"),
	"POST /api/v1/machines/{namespace}/{name}/restart":               machineSub("restart", "update"),
	"POST /api/v1/machines/{namespace}/{name}/rearm-health-restarts": machineSub("restart", "update"),
	"POST /api/v1/machines/{namespace}/{name}/soft-reboot":           machineSub("soft-reboot", "update"),
	"POST /api/v1/machines/{namespace}/{name}/freeze":                machineSub("freeze", "update"),
	"POST /api/v1/machines/{namespace}/{name}/thaw":                  machineSub("freeze", "update"),
	"POST /api/v1/machines/{namespace}/{name}/fsfreeze":              machineSub("freeze", "update"),
	"POST /api/v1/machines/{namespace}/{name}/fsthaw":                machineSub("freeze", "update"),
	"POST /api/v1/machines/{namespace}/{name}/fork":                  forkRule,

	// Object changes: the same verb kubectl would need.
	"POST /api/v1/machines":                                         inQueryNamespace("machines", "create"),
	"DELETE /api/v1/machines/{namespace}/{name}":                    named("machines", "", "delete"),
	"POST /api/v1/machines/{namespace}/{name}/priority":             named("machines", "", "patch"),
	"POST /api/v1/machines/{namespace}/{name}/lifetime":             named("machines", "", "patch"),
	"POST /api/v1/machines/{namespace}/{name}/disks":                named("machines", "", "patch"),
	"POST /api/v1/machines/{namespace}/{name}/nics":                 named("machines", "", "patch"),
	"POST /api/v1/migrations":                                       inQueryNamespace("machinemigrations", "create"),
	"POST /api/v1/migrations/evacuate":                              clusterWide("machinemigrations", "create"),
	"POST /api/v1/migrations/{namespace}/{name}/recover":            named("machinemigrations", "", "patch"),
	"POST /api/v1/migrations/{namespace}/{name}/cancel":             named("machinemigrations", "", "patch"),
	"POST /api/v1/snapshots":                                        inQueryNamespace("machinesnapshots", "create"),
	"DELETE /api/v1/snapshots/{namespace}/{name}":                   named("machinesnapshots", "", "delete"),
	"POST /api/v1/restores":                                         inQueryNamespace("machinesnapshotrestores", "create"),
	"DELETE /api/v1/restores/{namespace}/{name}":                    named("machinesnapshotrestores", "", "delete"),
	"POST /api/v1/exports":                                          inQueryNamespace("machineexports", "create"),
	"DELETE /api/v1/exports/{namespace}/{name}":                     named("machineexports", "", "delete"),
	"POST /api/v1/agentsessions":                                    inQueryNamespace("agentsessions", "create"),
	"DELETE /api/v1/agentsessions/{namespace}/{name}":               named("agentsessions", "", "delete"),
	"POST /api/v1/machines/{namespace}/{name}/backups":              inPathNamespace("machinebackups", "create"),
	"POST /api/v1/machinebackups/{namespace}/{name}/restore":        inPathNamespace("machinebackuprestores", "create"),
	"DELETE /api/v1/machinebackups/{namespace}/{name}":              named("machinebackups", "", "delete"),
	"DELETE /api/v1/machinebackuprestores/{namespace}/{name}":       named("machinebackuprestores", "", "delete"),
	"POST /api/v1/machinebackuppolicies/{namespace}":                inPathNamespace("machinebackuppolicies", "create"),
	"POST /api/v1/machinebackuppolicies/{namespace}/{name}/suspend": named("machinebackuppolicies", "", "patch"),
	"DELETE /api/v1/machinebackuppolicies/{namespace}/{name}":       named("machinebackuppolicies", "", "delete"),
	"DELETE /api/v1/machinesets/{namespace}/{name}":                 named("machinesets", "", "delete"),
	"PATCH /api/v1/machinesets/{namespace}/{name}/scale":            named("machinesets", "", "patch"),
	"PATCH /api/v1/machinesets/{namespace}/{name}/pause":            named("machinesets", "", "patch"),
	"PATCH /api/v1/snapshot-schedules/{namespace}/{name}/suspend":   named("machinesnapshotschedules", "", "patch"),
	"POST /api/v1/snapshot-schedules/{namespace}/{name}/trigger":    named("machinesnapshotschedules", "", "patch"),
	"POST /api/v1/fleet/{resource}":                                 fleetCreateRule,
	"DELETE /api/v1/fleet/{resource}/{namespace}/{name}":            fleetDeleteRule,
	"POST /api/v1/selftest":                                         selftestRule("create"),
	"DELETE /api/v1/selftest/{id}":                                  selftestRule("delete"),
	"PUT /api/v1/images/{name}":                                     clusterWide("imageuploads", "create"),
	"DELETE /api/v1/images/{name}":                                  clusterWide("imageuploads", "delete"),

	// Node runtimes: sandboxes and pools are guests too.
	"GET /api/v1/nodes/{node}/sandboxes":                 nodeRuntime("get"),
	"GET /api/v1/nodes/{node}/templates":                 nodeRuntime("get"),
	"POST /api/v1/nodes/{node}/templates":                nodeRuntime("create"),
	"GET /api/v1/nodes/{node}/catalog":                   nodeRuntime("get"),
	"POST /api/v1/nodes/{node}/catalog":                  nodeRuntime("create"),
	"DELETE /api/v1/nodes/{node}/catalog/{name}":         nodeRuntime("delete"),
	"POST /api/v1/nodes/{node}/catalog/{name}/rename":    nodeRuntime("update"),
	"POST /api/v1/nodes/{node}/catalog/{name}/clone":     nodeRuntime("create"),
	"POST /api/v1/nodes/{node}/catalog/{name}/export":    nodeRuntime("create"),
	"POST /api/v1/nodes/{node}/catalog/{name}/read-only": nodeRuntime("update"),
	"POST /api/v1/nodes/{node}/catalog/clean":            nodeRuntime("delete"),
	"POST /api/v1/nodes/{node}/egress-check":             nodeRuntime("create"),
	"GET /api/v1/nodes/{node}/pools":                     nodeRuntime("get"),
	"POST /api/v1/nodes/{node}/pools":                    nodeRuntime("create"),
	"GET /api/v1/nodes/{node}/pools/{name}":              nodeRuntime("get"),
	"DELETE /api/v1/nodes/{node}/pools/{name}":           nodeRuntime("delete"),
	"POST /api/v1/nodes/{node}/pools/{name}/claim":       nodeRuntime("create"),
}

func inPathNamespace(resource, verb string) routeRule {
	return func(_ *Server, r *http.Request) []accessCheck {
		return []accessCheck{{group: kaironGroup, resource: resource, verb: verb, namespace: r.PathValue("namespace")}}
	}
}

// rbacExemptRoutes are the routes rbacActions does not add a check to: they
// read metadata or status (kairon-ui's own rules still apply), compute
// without writing, or manage the caller's kairon-ui account.
var rbacExemptRoutes = map[string]bool{
	"GET /api/v1/overview": true, "GET /api/v1/namespaces": true, "GET /api/v1/stream": true,
	"GET /api/v1/insights": true, "GET /api/v1/health": true, "GET /api/v1/pods": true,
	"GET /api/v1/config": true, "GET /api/v1/atlas/{path...}": true, "GET /api/v1/usage.csv": true,
	"GET /api/v1/selftest/scenarios": true, "GET /api/v1/selftest": true, "GET /api/v1/selftest/{id}": true,
	"GET /api/v1/fleet/{resource}": true,
	"GET /api/v1/machines":         true, "GET /api/v1/machines/{namespace}/{name}": true,
	"GET /api/v1/machines/{namespace}/{name}/timeline":             true,
	"GET /api/v1/machines/{namespace}/{name}/metrics":              true,
	"GET /api/v1/machines/{namespace}/{name}/pressure":             true,
	"GET /api/v1/machines/{namespace}/{name}/cpuset":               true,
	"GET /api/v1/machines/{namespace}/{name}/frozen":               true,
	"GET /api/v1/machines/{namespace}/{name}/network-effective":    true,
	"GET /api/v1/machines/{namespace}/{name}/network-stats":        true,
	"GET /api/v1/machines/{namespace}/{name}/network-drop-reasons": true,
	"GET /api/v1/machines/{namespace}/{name}/qga/fsfreeze-status":  true,
	"GET /api/v1/machines/{namespace}/{name}/backup-chains":        true,
	"GET /api/v1/migrations":                                       true, "GET /api/v1/migrations/{namespace}/{name}": true,
	// Previews of what an action would affect: names and relations only.
	"GET /api/v1/machines/{namespace}/{name}/blast-radius":  true,
	"GET /api/v1/snapshots/{namespace}/{name}/blast-radius": true,
	"GET /api/v1/migrations/evacuate/blast-radius":          true,
	"GET /api/v1/snapshots":                                 true, "GET /api/v1/restores": true, "GET /api/v1/exports": true,
	"GET /api/v1/quotas": true, "GET /api/v1/agentsessions": true,
	"GET /api/v1/agentsessions/{namespace}/{name}": true,
	"GET /api/v1/machinepools":                     true, "GET /api/v1/machineclaims": true,
	"GET /api/v1/machinebackups": true, "GET /api/v1/machinebackuprestores": true,
	"GET /api/v1/machinebackuppolicies": true, "GET /api/v1/disruption-budgets": true,
	"GET /api/v1/machinesets": true, "GET /api/v1/instancetypes": true, "GET /api/v1/preferences": true,
	"GET /api/v1/cluster-instancetypes": true, "GET /api/v1/cluster-preferences": true,
	"GET /api/v1/migration-policies": true, "GET /api/v1/snapshot-schedules": true,
	"GET /api/v1/network-policies": true, "GET /api/v1/security-groups": true,
	"GET /api/v1/nodes": true, "GET /api/v1/nodes/usage": true, "GET /api/v1/nodes/capacity": true,
	"GET /api/v1/nodes/{node}/topology": true, "GET /api/v1/nodes/{node}/capabilities": true,
	"GET /api/v1/machine-images": true, "GET /api/v1/images": true,

	"POST /api/v1/auth/password": true, "POST /api/v1/users/{username}/password": true,

	// Pure computations over the request body; nothing is written.
	"POST /api/v1/agent/compile-policy": true, "POST /api/v1/agent/explain-drops": true,
	"POST /api/v1/agent/anomalies": true, "POST /api/v1/agent/cpu-label": true,
	"POST /api/v1/agent/claims/step": true, "POST /api/v1/agent/confidential": true,
	"POST /api/v1/agent/gateway": true, "POST /api/v1/agent/ask": true,
	"GET /api/v1/agent/diagnose/{namespace}/{kind}/{name}": true,
}

// rbacGate wraps one registered route. With RBACActions off it returns next
// unchanged.
func (s *Server) rbacGate(pattern string, next http.HandlerFunc) http.HandlerFunc {
	if !s.RBACActions || rbacExemptRoutes[pattern] {
		return next
	}
	rule := routeRules[pattern]
	return func(w http.ResponseWriter, r *http.Request) {
		if rule == nil {
			writeError(w, http.StatusForbidden, "Kubernetes RBAC is enforced and this route has no permission defined")
			return
		}
		username := usernameFromContext(r.Context())
		kubeUser, groups, err := s.kubeIdentity(username, groupsFromContext(r.Context()))
		if err != nil {
			s.logRBACDenied(r, username, "", err.Error())
			writeError(w, http.StatusForbidden, "Kubernetes RBAC is enforced: "+err.Error())
			return
		}
		for _, c := range rule(s, r) {
			allowed, err := s.reviewAccess(r.Context(), kubeUser, groups, c)
			what := c.describe()
			if err != nil {
				s.logRBACDenied(r, username, what, err.Error())
				writeError(w, http.StatusServiceUnavailable, "Kubernetes RBAC check failed; refusing the request")
				return
			}
			if !allowed {
				s.logRBACDenied(r, username, what, "not allowed")
				writeError(w, http.StatusForbidden, "Kubernetes user \""+kubeUser+"\" may not "+what)
				return
			}
		}
		next(w, r)
	}
}

func (c accessCheck) describe() string {
	res := c.resource
	if c.subresource != "" {
		res += "/" + c.subresource
	}
	out := c.verb + " " + res + "." + c.group
	if c.name != "" {
		out += " " + c.name
	}
	if c.namespace != "" {
		out += " in namespace " + c.namespace
	}
	return out
}

func (s *Server) logRBACDenied(r *http.Request, username, what, reason string) {
	if s.Log != nil {
		s.Log.Warn("uiapi RBAC denied", "username", username, "method", r.Method, "path", r.URL.Path, "permission", what, "reason", reason)
	}
}

// reviewAccess asks kube-apiserver. There is no cache, so a revoked binding
// applies to the next request.
func (s *Server) reviewAccess(ctx context.Context, user string, groups []string, c accessCheck) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, rbacReviewTimeout)
	defer cancel()
	status, err := s.Kube.SubjectAccessReview(ctx, model.SubjectAccessReview{Spec: model.SubjectAccessReviewSpec{
		User:   user,
		Groups: groups,
		ResourceAttributes: &model.ResourceAttributes{
			Group: c.group, Resource: c.resource, Subresource: c.subresource, Verb: c.verb,
			Namespace: c.namespace, Name: c.name,
		},
	}})
	if err != nil {
		return false, err
	}
	return status.Allowed && !status.Denied, nil
}

// kubeIdentity maps an authenticated kairon-ui identity to the Kubernetes
// user and groups a review is asked about. It never produces a "system:"
// name, and an identity-provider name can never equal a local account's
// mapping.
func (s *Server) kubeIdentity(username string, sessionGroups []string) (string, []string, error) {
	if username == "" {
		return "", nil, errors.New("this request has no per-operator identity (the shared token and unauthenticated mode cannot be mapped to a Kubernetes user)")
	}
	name, isOIDC := strings.CutPrefix(username, oidcSubjectPrefix)
	if !isOIDC {
		return localRBACPrefix + username, nil, nil
	}
	user := s.RBACOIDCUserPrefix + name
	if name == "" || reservedKubeName(user) {
		return "", nil, errors.New("the identity provider's user name maps to a reserved Kubernetes name")
	}
	var groups []string
	for _, g := range sessionGroups {
		if mapped := s.RBACOIDCGroupPrefix + g; g != "" && !reservedKubeName(mapped) {
			groups = append(groups, mapped)
		}
	}
	return user, groups, nil
}

func reservedKubeName(n string) bool {
	return strings.HasPrefix(n, "system:") || strings.HasPrefix(n, localRBACPrefix)
}
