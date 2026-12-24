// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/yaml"

	"github.com/zyvorai/kairon/internal/model"
)

// registeredPatterns reads every api.HandleFunc pattern out of the source.
func registeredPatterns(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`api\.HandleFunc\("([^"]+)"`)
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			out = append(out, m[1])
		}
	}
	return out
}

// A new route must be put in routeRules or rbacExemptRoutes.
func TestEveryRouteClassified(t *testing.T) {
	patterns := registeredPatterns(t)
	s := &Server{}
	s.Handler()
	if len(patterns) != s.apiRoutes {
		t.Fatalf("found %d patterns in source but %d routes are registered; this test must see them all", len(patterns), s.apiRoutes)
	}
	for _, p := range patterns {
		_, gated := routeRules[p]
		if gated == rbacExemptRoutes[p] {
			t.Errorf("route %q must be in exactly one of routeRules and rbacExemptRoutes", p)
		}
	}
	for p := range routeRules {
		if !slices.Contains(patterns, p) {
			t.Errorf("routeRules has %q, which is not registered", p)
		}
	}
	for p := range rbacExemptRoutes {
		if !slices.Contains(patterns, p) {
			t.Errorf("rbacExemptRoutes has %q, which is not registered", p)
		}
		if method, _, _ := strings.Cut(p, " "); method != http.MethodGet && !strings.HasPrefix(p, "POST /api/v1/agent/") && !strings.HasSuffix(p, "/password") {
			t.Errorf("route %q changes something and is exempt", p)
		}
	}
}

// Every permission a route asks for is granted by a shipped ClusterRole.
func TestShippedRolesCoverEveryPermission(t *testing.T) {
	b, err := os.ReadFile("../../deploy/rbac.yaml")
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]rbacv1.ClusterRole{}
	for _, doc := range strings.Split(string(b), "\n---\n") {
		var r rbacv1.ClusterRole
		if err := yaml.Unmarshal([]byte(doc), &r); err == nil && r.Kind == "ClusterRole" {
			roles[r.Name] = r
		}
	}
	grants := func(role, group, resource, verb string) bool {
		for _, rule := range roles[role].Rules {
			if slices.Contains(rule.APIGroups, group) && slices.Contains(rule.Resources, resource) && slices.Contains(rule.Verbs, verb) {
				return true
			}
		}
		return false
	}
	s := &Server{}
	for pattern, rule := range routeRules {
		if strings.Contains(pattern, "/fleet/") {
			continue // fleet.kairon.zyvor.dev is not part of these roles
		}
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			for _, target := range []string{"/x?kind=vnc", "/x?kind=guestfs"} {
				r := httptest.NewRequest(method, target, nil)
				for _, c := range rule(s, r) {
					res := c.resource
					if c.subresource != "" {
						res += "/" + c.subresource
					}
					if !grants("kairon-admin", c.group, res, c.verb) && !grants("kairon-node-admin", c.group, res, c.verb) {
						t.Errorf("%s: no role grants %s %s", pattern, c.verb, res)
					}
				}
			}
		}
	}
	for _, name := range []string{"kairon-view", "kairon-edit", "kairon-admin", "kairon-node-admin"} {
		if len(roles[name].Rules) == 0 {
			t.Fatalf("ClusterRole %s missing from deploy/rbac.yaml", name)
		}
		if len(roles[name].Labels) != 0 {
			for k := range roles[name].Labels {
				if strings.Contains(k, "aggregate-to") {
					t.Errorf("%s is aggregated in the raw bundle; aggregation must stay opt-in", name)
				}
			}
		}
	}
	for _, rule := range roles["kairon-view"].Rules {
		for _, v := range rule.Verbs {
			if v != "get" && v != "list" && v != "watch" {
				t.Errorf("kairon-view grants %s", v)
			}
		}
		for _, res := range rule.Resources {
			if strings.Contains(res, "/") || res == "*" {
				t.Errorf("kairon-view grants %s", res)
			}
		}
	}
	for _, res := range []string{"machines/guestfs", "machines/diagnostics", "machineexports/download", "agentsessions/approve", "agentsessions/grants"} {
		for _, verb := range []string{"get", "create"} {
			if grants("kairon-edit", kaironGroup, res, verb) {
				t.Errorf("kairon-edit grants %s %s", verb, res)
			}
		}
	}
}

func TestKubeIdentity(t *testing.T) {
	s := &Server{RBACOIDCUserPrefix: "oidc:", RBACOIDCGroupPrefix: "oidc:"}
	user, groups, err := s.kubeIdentity("alice", []string{"ignored"})
	if err != nil || user != "kairon-ui:alice" || groups != nil {
		t.Fatalf("local: %q %v %v", user, groups, err)
	}
	user, groups, err = s.kubeIdentity("oidc:bob", []string{"ops", ""})
	if err != nil || user != "oidc:bob" || !reflect.DeepEqual(groups, []string{"oidc:ops"}) {
		t.Fatalf("oidc: %q %v %v", user, groups, err)
	}
	if _, _, err := s.kubeIdentity("", nil); err == nil {
		t.Fatal("no identity must be refused")
	}
	bare := &Server{}
	for _, name := range []string{"oidc:system:admin", "oidc:system:serviceaccount:kube-system:x", "oidc:kairon-ui:alice", "oidc:"} {
		if _, _, err := bare.kubeIdentity(name, nil); err == nil {
			t.Errorf("%q must be refused", name)
		}
	}
	_, groups, err = bare.kubeIdentity("oidc:bob", []string{"system:masters", "kairon-ui:x", "dev"})
	if err != nil || !reflect.DeepEqual(groups, []string{"dev"}) {
		t.Fatalf("reserved groups must be dropped: %v %v", groups, err)
	}
}

type sarLog struct {
	mu    sync.Mutex
	specs []model.SubjectAccessReviewSpec
}

func rbacServer(t *testing.T, fk *fakeKube, allow func(model.SubjectAccessReviewSpec) bool) (*Server, *sarLog) {
	t.Helper()
	log := &sarLog{}
	if allow != nil {
		fk.sar = func(sar model.SubjectAccessReview) model.SubjectAccessReviewStatus {
			log.mu.Lock()
			log.specs = append(log.specs, sar.Spec)
			log.mu.Unlock()
			return model.SubjectAccessReviewStatus{Allowed: allow(sar.Spec)}
		}
	}
	s := newTestServer(t, fk, "shared")
	s.SessionSecret = []byte("0123456789abcdef0123456789abcdef")
	s.Users = []User{{Username: "root", IsAdmin: true}, {Username: "eve"}}
	s.RBACActions, s.RBACOIDCUserPrefix, s.RBACOIDCGroupPrefix = true, "oidc:", "oidc:"
	return s, log
}

func sessionFor(t *testing.T, s *Server, user string, groups ...string) string {
	t.Helper()
	tok, _, err := signSession(s.SessionSecret, user, groups, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestRBACGateAllowsAndDenies(t *testing.T) {
	s, log := rbacServer(t, newFakeKube(), func(spec model.SubjectAccessReviewSpec) bool {
		return spec.ResourceAttributes.Subresource == "stop"
	})
	h := s.Handler()
	tok := sessionFor(t, s, "eve")
	if rr := doJSON(t, h, "POST", "/api/v1/machines/default/web/start", tok, nil); rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "machines/start") {
		t.Fatalf("start = %d %s", rr.Code, rr.Body)
	}
	if rr := doJSON(t, h, "POST", "/api/v1/machines/default/web/stop", tok, nil); rr.Code == http.StatusForbidden {
		t.Fatalf("stop = %d %s", rr.Code, rr.Body)
	}
	got := log.specs[0]
	want := model.ResourceAttributes{Group: kaironGroup, Resource: "machines", Subresource: "start", Verb: "update", Namespace: "default", Name: "web"}
	if got.User != "kairon-ui:eve" || *got.ResourceAttributes != want {
		t.Fatalf("review = %q %+v", got.User, got.ResourceAttributes)
	}
}

func TestRBACGateRefusesCallersWithoutIdentity(t *testing.T) {
	s, log := rbacServer(t, newFakeKube(), func(model.SubjectAccessReviewSpec) bool { return true })
	rr := doJSON(t, s.Handler(), "POST", "/api/v1/machines/default/web/stop", "shared", nil)
	if rr.Code != http.StatusForbidden || len(log.specs) != 0 {
		t.Fatalf("shared token = %d, %d reviews", rr.Code, len(log.specs))
	}
}

func TestRBACGateFailsClosedOnReviewError(t *testing.T) {
	fk := newFakeKube() // fk.sar nil: the review endpoint errors
	s, _ := rbacServer(t, fk, nil)
	rr := doJSON(t, s.Handler(), "POST", "/api/v1/machines/default/web/stop", sessionFor(t, s, "root"), nil)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
}

// RBAC never replaces an existing gate: a non-admin stays unable to exec.
func TestRBACGateOnlyRestricts(t *testing.T) {
	s, _ := rbacServer(t, newFakeKube(), func(model.SubjectAccessReviewSpec) bool { return true })
	s.ConsoleToken, s.ConsolePort = "c", "1"
	rr := doJSON(t, s.Handler(), "POST", "/api/v1/machines/default/web/exec", sessionFor(t, s, "eve"), map[string]any{"path": "id"})
	if rr.Code == http.StatusOK {
		t.Fatalf("non-admin exec = %d", rr.Code)
	}
}

func TestRBACGateOIDCGroupsAndSessionProxy(t *testing.T) {
	s, log := rbacServer(t, newFakeKube(), func(model.SubjectAccessReviewSpec) bool { return false })
	s.OIDC = &OIDCAuth{}
	h := s.Handler()
	tok := sessionFor(t, s, "oidc:bob", "ops")
	for _, c := range []struct{ method, path, sub, verb string }{
		{"POST", "/api/v1/agentsessions/default/w/exec", "exec", "create"},
		{"GET", "/api/v1/agentsessions/default/w/approvals", "exec", "get"},
		{"POST", "/api/v1/agentsessions/default/w/approvals/x/approve", "approve", "create"},
		{"POST", "/api/v1/agentsessions/default/w/grants", "grants", "create"},
		{"POST", "/api/v1/machines/default/web/console/ticket?kind=guestfs-rw", "guestfs", "create"},
		{"POST", "/api/v1/machines/default/web/console/ticket", "console", "get"},
		{"GET", "/api/v1/machines/default/web/portforward?port=22", "portforward", "create"},
		{"GET", "/api/v1/exports/default/e/download", "download", "get"},
	} {
		log.specs = nil
		if rr := doJSON(t, h, c.method, c.path, tok, nil); rr.Code != http.StatusForbidden {
			t.Errorf("%s %s = %d", c.method, c.path, rr.Code)
			continue
		}
		spec := log.specs[0]
		if spec.User != "oidc:bob" || !reflect.DeepEqual(spec.Groups, []string{"oidc:ops"}) || spec.ResourceAttributes.Subresource != c.sub || spec.ResourceAttributes.Verb != c.verb {
			t.Errorf("%s %s reviewed %q %v %+v", c.method, c.path, spec.User, spec.Groups, spec.ResourceAttributes)
		}
	}
}

func TestRBACGateOffAsksNothing(t *testing.T) {
	s := newTestServer(t, newFakeKube(), "shared") // fk.sar nil
	rr := doJSON(t, s.Handler(), "POST", "/api/v1/machines/default/web/stop", "shared", nil)
	if rr.Code == http.StatusForbidden || rr.Code == http.StatusServiceUnavailable {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
}

func TestRBACActionsDisablesSessionPreviews(t *testing.T) {
	s := &Server{AgentSessionPreviews: true, RBACActions: true}
	rr := doJSON(t, s.Handler(), "GET", "/preview/default/w/"+strings.Repeat("a", 64)+"/", "", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("preview = %d", rr.Code)
	}
}
