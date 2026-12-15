// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// fixfReq is one request the fake API server saw.
type fixfReq struct {
	Method, Path, Query, Body string
}

// fixfServer serves h and records every request.
func fixfServer(t *testing.T, h func(w http.ResponseWriter, r *http.Request, body string)) (*kube.Client, func() []fixfReq) {
	t.Helper()
	var mu sync.Mutex
	var reqs []fixfReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		reqs = append(reqs, fixfReq{r.Method, r.URL.Path, r.URL.RawQuery, string(b)})
		mu.Unlock()
		h(w, r, string(b))
	}))
	t.Cleanup(srv.Close)
	kc := &kube.Client{BaseURL: srv.URL, HTTP: srv.Client()}
	return kc, func() []fixfReq {
		mu.Lock()
		defer mu.Unlock()
		return append([]fixfReq(nil), reqs...)
	}
}

func fixfJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// ---- cmdFork ----

func forkServer(t *testing.T, parent model.Machine, childPhase string) (*kube.Client, func() []fixfReq) {
	return fixfServer(t, func(w http.ResponseWriter, r *http.Request, body string) {
		switch {
		case r.Method == http.MethodPost:
			var m model.Machine
			_ = json.Unmarshal([]byte(body), &m)
			fixfJSON(w, m)
		case strings.HasSuffix(r.URL.Path, "/machines/"+parent.Metadata.Name):
			fixfJSON(w, parent)
		default:
			var m model.Machine
			m.Metadata.Name = r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			m.Status.Phase = childPhase
			fixfJSON(w, m)
		}
	})
}

func runningParent() model.Machine {
	var m model.Machine
	m.Metadata.Name = "web"
	m.Metadata.Namespace = "default"
	m.Spec.NodeName = "node-a"
	m.Status.Phase = "Running"
	return m
}

func TestCmdForkFlagsAndNoWait(t *testing.T) {
	kc, reqs := forkServer(t, runningParent(), "Pending")
	out := captureStdout(t, func() {
		cmdFork(context.Background(), kc, []string{"web", "--count", "2", "--prefix", "kid", "--identity", "best-effort", "--no-wait"})
	})
	if !strings.Contains(out, "created kid-1, kid-2") {
		t.Fatalf("output %q", out)
	}
	var posts []model.Machine
	for _, r := range reqs() {
		if r.Method == http.MethodPost {
			var m model.Machine
			if err := json.Unmarshal([]byte(r.Body), &m); err != nil {
				t.Fatal(err)
			}
			posts = append(posts, m)
		}
	}
	if len(posts) != 2 || posts[0].Metadata.Name != "kid-1" || posts[1].Metadata.Name != "kid-2" {
		t.Fatalf("created %+v", posts)
	}
	for _, m := range posts {
		if m.Metadata.Annotations[model.AnnotationForkFrom] != "web" || m.Metadata.Annotations[model.AnnotationForkIdentity] != "best-effort" {
			t.Errorf("%s annotations %v", m.Metadata.Name, m.Metadata.Annotations)
		}
		if m.Spec.NodeName != "node-a" || m.Metadata.Labels[model.LabelForkedFrom] != "web" {
			t.Errorf("%s not pinned to the parent's node: %+v", m.Metadata.Name, m)
		}
	}
	// --no-wait must not poll the children.
	for _, r := range reqs() {
		if r.Method == http.MethodGet && strings.Contains(r.Path, "kid-") {
			t.Errorf("--no-wait polled %s", r.Path)
		}
	}
}

func TestCmdForkWaitsForChildrenRunning(t *testing.T) {
	kc, _ := forkServer(t, runningParent(), "Running")
	out := captureStdout(t, func() {
		cmdFork(context.Background(), kc, []string{"web", "--prefix", "kid", "--wait", "5s"})
	})
	if !strings.Contains(out, "forked machine/web into kid-1") {
		t.Fatalf("output %q", out)
	}
}

func TestWaitForRunningTimesOut(t *testing.T) {
	kc, _ := forkServer(t, runningParent(), "Pending")
	err := waitForRunning(context.Background(), kc, "default", []string{"kid-1", "kid-2"}, 0)
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for kid-1, kid-2 to run") {
		t.Fatalf("err = %v", err)
	}
}

func TestForkMachineRefusals(t *testing.T) {
	parent := runningParent()
	kc, reqs := forkServer(t, parent, "Running")
	ctx := context.Background()
	for _, tc := range []struct {
		count    int
		identity string
		want     string
	}{
		{0, "", "count must be 1-32"},
		{33, "", "count must be 1-32"},
		{1, "bogus", "identity"},
	} {
		if _, err := forkMachine(ctx, kc, "default", "web", tc.count, "", tc.identity); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("count %d identity %q: err = %v, want %q", tc.count, tc.identity, err, tc.want)
		}
	}
	long := strings.Repeat("x", 60)
	if _, err := forkMachine(ctx, kc, "default", "web", 1, long, ""); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("long prefix: %v", err)
	}
	for _, r := range reqs() {
		if r.Method == http.MethodPost {
			t.Fatalf("a refused fork created %s", r.Path)
		}
	}
	parent.Status.Phase = "Stopped"
	kc2, _ := forkServer(t, parent, "Running")
	if _, err := forkMachine(ctx, kc2, "default", "web", 1, "", ""); err == nil || !strings.Contains(err.Error(), "only a Running Machine can be forked") {
		t.Errorf("stopped parent: %v", err)
	}
}

// ---- status ----

func TestStatusReady(t *testing.T) {
	ok := clusterStatus{CRDsOK: true, Controller: workloadStatus{Desired: 1, Ready: 1}, Node: workloadStatus{Desired: 3, Ready: 3}}
	if !statusReady(ok) {
		t.Fatal("a fully ready control plane must be ready")
	}
	for name, mut := range map[string]func(*clusterStatus){
		"crds missing":        func(s *clusterStatus) { s.CRDsOK = false },
		"controller error":    func(s *clusterStatus) { s.Controller.Err = "boom" },
		"node error":          func(s *clusterStatus) { s.Node.Err = "boom" },
		"controller down":     func(s *clusterStatus) { s.Controller.Ready = 0 },
		"controller none":     func(s *clusterStatus) { s.Controller.Desired = 0; s.Controller.Ready = 0 },
		"node partly ready":   func(s *clusterStatus) { s.Node.Ready = 2 },
		"node none scheduled": func(s *clusterStatus) { s.Node.Desired = 0; s.Node.Ready = 0 },
	} {
		st := ok
		mut(&st)
		if statusReady(st) {
			t.Errorf("%s: must not be ready", name)
		}
	}
}

func statusCluster(t *testing.T, ctrlReady int) *kube.Client {
	kc, _ := fixfServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/deployments/kairon-controller"):
			fixfJSON(w, map[string]any{"status": map[string]any{"replicas": 1, "readyReplicas": ctrlReady, "availableReplicas": ctrlReady, "updatedReplicas": 1}})
		case strings.HasSuffix(r.URL.Path, "/daemonsets/kairon-node"):
			fixfJSON(w, map[string]any{"status": map[string]any{"desiredNumberScheduled": 2, "numberReady": 2, "numberAvailable": 2}})
		case strings.HasSuffix(r.URL.Path, "/machines"):
			var m model.Machine
			m.Metadata.Name = "a"
			m.Status.Phase = "Running"
			fixfJSON(w, model.MachineList{Items: []model.Machine{m}})
		default:
			http.NotFound(w, r)
		}
	})
	return kc
}

func TestRunStatusJSONAndExitCode(t *testing.T) {
	s := &statusOpts{Namespace: "kairon-system", Output: "json", Timeout: time.Second}
	var err error
	out := captureStdout(t, func() { err = runStatus(context.Background(), statusCluster(t, 1), s) })
	if err != nil {
		t.Fatalf("a ready control plane exits 0, got %v", err)
	}
	var st clusterStatus
	if e := json.Unmarshal([]byte(out), &st); e != nil || !st.Ready || st.MachineN != 1 || st.Phases["Running"] != 1 {
		t.Fatalf("json %q: %+v %v", out, st, e)
	}
	out = captureStdout(t, func() { err = runStatus(context.Background(), statusCluster(t, 0), s) })
	if err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("a control plane that is not ready must fail, got %v", err)
	}
	if e := json.Unmarshal([]byte(out), &st); e != nil || st.Ready {
		t.Fatalf("not-ready json must still print, with ready=false: %q", out)
	}
	// --wait gives up after --timeout with its own message.
	w := &statusOpts{Namespace: "kairon-system", Output: "yaml", Wait: true, Timeout: time.Nanosecond}
	captureStdout(t, func() { err = runStatus(context.Background(), statusCluster(t, 0), w) })
	if err == nil || !strings.Contains(err.Error(), "timed out waiting") {
		t.Fatalf("wait timeout: %v", err)
	}
}

// ---- claim ----

func TestCmdClaimNoWaitBuildsClaim(t *testing.T) {
	kc, reqs := fixfServer(t, func(w http.ResponseWriter, r *http.Request, body string) {
		if r.Method == http.MethodPost {
			var c model.MachineClaim
			_ = json.Unmarshal([]byte(body), &c)
			fixfJSON(w, c)
			return
		}
		fixfJSON(w, map[string]any{"metadata": map[string]any{"name": "pool"}})
	})
	out := captureStdout(t, func() {
		cmdClaim(context.Background(), kc, []string{"pool", "mine", "--label", "team=a", "--retain", "--ttl", "90s", "--allow-fqdn", "example.com", "--allow-port", "udp/53", "--allow-icmp", "--no-wait"})
	})
	if !strings.Contains(out, "machineclaim/mine created") {
		t.Fatalf("output %q", out)
	}
	var claim model.MachineClaim
	for _, r := range reqs() {
		if r.Method == http.MethodPost {
			if err := json.Unmarshal([]byte(r.Body), &claim); err != nil {
				t.Fatal(err)
			}
		}
	}
	sp := claim.Spec
	if claim.Metadata.Name != "mine" || sp.PoolName != "pool" || sp.Labels["team"] != "a" || sp.ReclaimPolicy != model.ReclaimRetain || sp.TTLSeconds != 90 {
		t.Fatalf("claim %+v", claim)
	}
	if sp.Egress == nil || len(sp.Egress.AllowFqdns) != 1 || len(sp.Egress.AllowPorts) != 1 || !sp.Egress.AllowIcmp {
		t.Fatalf("egress %+v", sp.Egress)
	}
}

func TestNewMachineClaimReclaimPolicy(t *testing.T) {
	if c := newMachineClaim("ns", "c", "p", nil, false); c.Spec.ReclaimPolicy != "" {
		t.Errorf("default reclaim = %q, want the API default (delete)", c.Spec.ReclaimPolicy)
	}
	if c := newMachineClaim("ns", "c", "p", nil, true); c.Spec.ReclaimPolicy != model.ReclaimRetain {
		t.Errorf("--retain reclaim = %q", c.Spec.ReclaimPolicy)
	}
}

func TestWaitForClaimBoundAndTimeout(t *testing.T) {
	bound := model.MachineClaim{}
	bound.Status.Phase = model.ClaimBound
	bound.Status.MachineName = "m-1"
	kc, _ := fixfServer(t, func(w http.ResponseWriter, _ *http.Request, _ string) { fixfJSON(w, bound) })
	got, err := waitForClaim(context.Background(), kc, "default", "c", time.Second)
	if err != nil || got.Status.MachineName != "m-1" {
		t.Fatalf("bound: %+v %v", got, err)
	}
	pending := model.MachineClaim{}
	pending.Status.Phase = "Lost"
	pending.Status.Message = "no warm machine"
	kc2, _ := fixfServer(t, func(w http.ResponseWriter, _ *http.Request, _ string) { fixfJSON(w, pending) })
	_, err = waitForClaim(context.Background(), kc2, "default", "c", 0)
	if err == nil || !strings.Contains(err.Error(), "is Lost: no warm machine") {
		t.Fatalf("timeout: %v", err)
	}
}

// ---- container ----

func TestContainerRunDetachLeavesMachineAndRmDeletes(t *testing.T) {
	api := &fakeContainerAPI{exitAfter: 1, exitCode: 0}
	f := &containerFlags{name: "c1", detach: true}
	m, err := f.machine("alpine", []string{"true"}, false)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runContainer(context.Background(), &out, api, "default", m, f); err != nil {
		t.Fatal(err)
	}
	if len(api.created) != 1 || len(api.deleted) != 0 || strings.Contains(out.String(), "exited") {
		t.Fatalf("detach: created %d deleted %v out %q", len(api.created), api.deleted, out.String())
	}
	old := containerPollInterval
	containerPollInterval = time.Millisecond
	defer func() { containerPollInterval = old }()
	api2 := &fakeContainerAPI{exitAfter: 1, exitCode: 3}
	f2 := &containerFlags{name: "c2", rm: true}
	m2, _ := f2.machine("alpine", []string{"false"}, false)
	out.Reset()
	err = runContainer(context.Background(), &out, api2, "default", m2, f2)
	var ec *ExitCodeError
	if !errors.As(err, &ec) || ec.Code != 3 || len(api2.deleted) != 1 {
		t.Fatalf("--rm: err %v deleted %v", err, api2.deleted)
	}
}

func TestContainerPsOutput(t *testing.T) {
	code := int32(0)
	running := model.Machine{Metadata: model.ObjectMeta{Name: "web"}, Spec: model.MachineSpec{Sandbox: &model.SandboxSpec{OCI: &model.OCISpec{Image: "nginx"}}}}
	exited := model.Machine{Metadata: model.ObjectMeta{Name: "job"}, Spec: running.Spec, Status: model.MachineStatus{Container: &model.ContainerStatus{ExitCode: &code}}}
	ms := []model.Machine{exited, running}

	var table bytes.Buffer
	if err := writeContainerList(&table, ms, false, ""); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(table.String(), "job") || !strings.Contains(table.String(), "web") {
		t.Fatalf("ps without -a hides exited containers:\n%s", table.String())
	}
	var all bytes.Buffer
	_ = writeContainerList(&all, ms, true, "")
	if !strings.Contains(all.String(), "job") {
		t.Fatalf("ps -a lists exited containers:\n%s", all.String())
	}
	var js bytes.Buffer
	if err := writeContainerList(&js, ms, false, "json"); err != nil {
		t.Fatal(err)
	}
	var list struct {
		Kind  string          `json:"kind"`
		Items []model.Machine `json:"items"`
	}
	if err := json.Unmarshal(js.Bytes(), &list); err != nil || list.Kind != "List" || len(list.Items) != 1 || list.Items[0].Metadata.Name != "web" {
		t.Fatalf("json %s %v", js.String(), err)
	}
	if err := writeContainerList(io.Discard, ms, false, "xml"); err == nil {
		t.Fatal("unknown format must fail")
	}
}

// ---- backuppolicy ----

func TestBackupPolicyListTableAndOutput(t *testing.T) {
	p := model.MachineBackupPolicy{Metadata: model.ObjectMeta{Name: "nightly"}}
	p.Spec.IncrementalEvery = "1h"
	p.Spec.Retention = model.BackupRetention{Hourly: 24, Daily: 7, Monthly: 3}
	p2 := model.MachineBackupPolicy{Metadata: model.ObjectMeta{Name: "a-much-longer-policy-name"}}
	var b bytes.Buffer
	printBackupPolicies(&b, []model.MachineBackupPolicy{p, p2})
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	if len(lines) != 3 || strings.Contains(b.String(), "\t") {
		t.Fatalf("table must be tab-aligned, not bare tabs:\n%q", b.String())
	}
	col := strings.Index(lines[0], "MODE")
	for _, l := range lines[1:] {
		if l[col:col+11] != "incremental" {
			t.Fatalf("columns misaligned:\n%s", b.String())
		}
	}

	kc, _ := fixfServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		fixfJSON(w, model.MachineBackupPolicyList{Items: []model.MachineBackupPolicy{p}})
	})
	out := captureStdout(t, func() { cmdBackupPolicy(context.Background(), kc, []string{"list", "-o", "json"}) })
	var list struct {
		Kind  string `json:"kind"`
		Items []any  `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil || list.Kind != "List" || len(list.Items) != 1 {
		t.Fatalf("list -o json: %q %v", out, err)
	}
}

func TestBackupPolicyDeleteDryRunSendsNoBody(t *testing.T) {
	kc, reqs := fixfServer(t, func(w http.ResponseWriter, r *http.Request, _ string) { fixfJSON(w, map[string]any{}) })
	captureStdout(t, func() {
		cmdBackupPolicy(context.Background(), kc, []string{"delete", "nightly", "--dry-run"})
	})
	var del *fixfReq
	for _, r := range reqs() {
		if r.Method == http.MethodDelete {
			r := r
			del = &r
		}
	}
	if del == nil || del.Query != "dryRun=All" || del.Body != "" {
		t.Fatalf("dry-run DELETE %+v: must carry dryRun=All and no body", del)
	}
}

func TestBackupPolicySuspendDryRun(t *testing.T) {
	kc, reqs := fixfServer(t, func(w http.ResponseWriter, r *http.Request, _ string) { fixfJSON(w, map[string]any{}) })
	out := captureStdout(t, func() {
		cmdBackupPolicy(context.Background(), kc, []string{"suspend", "nightly", "--dry-run"})
	})
	if !strings.Contains(out, "would be suspended") {
		t.Fatalf("output %q", out)
	}
	rs := reqs()
	if len(rs) != 1 || rs[0].Method != http.MethodPatch || rs[0].Query != "dryRun=All" || !strings.Contains(rs[0].Body, `"suspend":true`) {
		t.Fatalf("requests %+v", rs)
	}
}

// ---- mac ----

func TestPrintMacTablesAreAligned(t *testing.T) {
	vz := func(name, chip string) model.Node {
		n := model.Node{Metadata: model.ObjectMeta{Name: name, Labels: map[string]string{model.LabelBackendVZ: "true", model.LabelAppleChip: chip}}}
		n.Status.Conditions = []model.NodeCondition{{Type: "Ready", Status: "True"}}
		return n
	}
	linux := model.Node{Metadata: model.ObjectMeta{Name: "linux-1"}}
	m := model.Machine{}
	m.Spec.NodeName = "mac-b"
	var b bytes.Buffer
	printMacNodes(&b, []model.Node{vz("mac-b", "M4 Pro"), linux, vz("mac-a-long-name", "M2")}, []model.Machine{m, m})
	if strings.Contains(b.String(), "\t") || strings.Contains(b.String(), "linux-1") {
		t.Fatalf("mac nodes: bare tabs or a non-Mac node:\n%q", b.String())
	}
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[1], "mac-a-long-name") {
		t.Fatalf("rows must be sorted by name:\n%s", b.String())
	}
	col := strings.Index(lines[0], "READY")
	for _, l := range lines[1:] {
		if l[col:col+4] != "True" {
			t.Fatalf("READY column misaligned:\n%s", b.String())
		}
	}
	if got := macNodes([]model.Node{vz("b", "x"), linux, vz("a", "y")}); len(got) != 2 || got[0].Metadata.Name != "a" {
		t.Fatalf("macNodes = %+v", got)
	}

	net := model.MacNetwork{Metadata: model.ObjectMeta{Name: "shard-net", Namespace: "ai"}}
	net.Status.Phase = "Ready"
	net.Status.Subnet = "10.9.0.0/24"
	net.Status.Members = []model.MacNetworkMember{{Node: "mac-a", Hosts: [2]int{1, 9}, Address: "10.0.0.1", Underlay: "bridge0"}}
	b.Reset()
	printMacNetworks(&b, []model.MacNetwork{net})
	if strings.Contains(b.String(), "\t") || !strings.Contains(b.String(), "shard-net  -") {
		t.Fatalf("mac networks:\n%q", b.String())
	}
	b.Reset()
	printMacNetwork(&b, net)
	if strings.Contains(b.String(), "\t") || !strings.Contains(b.String(), ".1-.9") || !strings.Contains(b.String(), "Members:") {
		t.Fatalf("mac network:\n%q", b.String())
	}
}

// ---- session rm ----

func TestSessionRmDryRunSendsNoBody(t *testing.T) {
	kc, reqs := fixfServer(t, func(w http.ResponseWriter, r *http.Request, _ string) { fixfJSON(w, map[string]any{}) })
	var out bytes.Buffer
	if err := removeSessions(kube.WithDryRun(context.Background()), &out, kc, "default", []string{"s1"}); err != nil {
		t.Fatal(err)
	}
	rs := reqs()
	if len(rs) != 1 || rs[0].Method != http.MethodDelete || rs[0].Query != "dryRun=All" || rs[0].Body != "" {
		t.Fatalf("requests %+v", rs)
	}
	if !strings.Contains(out.String(), "would be deleted") {
		t.Fatalf("output %q", out.String())
	}
}

// ---- runLogs ----

func logsServer(t *testing.T, pods ...string) (*kube.Client, func() []fixfReq) {
	return fixfServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		if strings.HasSuffix(r.URL.Path, "/log") {
			pod := strings.Split(r.URL.Path, "/")[6]
			_, _ = fmt.Fprintf(w, "line one from %s\nline two\n", pod)
			return
		}
		var items []map[string]any
		for i, p := range pods {
			items = append(items, map[string]any{
				"metadata": map[string]any{"name": p},
				"spec":     map[string]any{"nodeName": fmt.Sprintf("node-%d", i), "containers": []map[string]any{{"name": "main"}}},
				"status":   map[string]any{"phase": "Running"},
			})
		}
		fixfJSON(w, map[string]any{"items": items})
	})
}

func logQueries(reqs []fixfReq) []string {
	var q []string
	for _, r := range reqs {
		if strings.HasSuffix(r.Path, "/log") {
			q = append(q, r.Query)
		}
	}
	return q
}

func TestRunLogsOptionsInQuery(t *testing.T) {
	kc, reqs := logsServer(t, "node-x")
	var out bytes.Buffer
	if err := runLogs(context.Background(), kc, &out, "kairon-node", &logsOpts{Namespace: "kairon-system", Tail: 0, Previous: true}); err != nil {
		t.Fatal(err)
	}
	q := logQueries(reqs())
	if len(q) != 1 || !strings.Contains(q[0], "previous=true") || strings.Contains(q[0], "tailLines") {
		t.Fatalf("--previous --tail 0 must ask for the previous log and no tail limit, got %v", q)
	}
	out.Reset()
	kc, reqs = logsServer(t, "node-x")
	_ = runLogs(context.Background(), kc, &out, "kairon-node", &logsOpts{Namespace: "kairon-system", Tail: 50, Container: "main", Since: 90 * time.Second})
	q = logQueries(reqs())
	if len(q) != 1 || !strings.Contains(q[0], "tailLines=50") || !strings.Contains(q[0], "container=main") || !strings.Contains(q[0], "sinceSeconds=90") || strings.Contains(q[0], "previous") {
		t.Fatalf("query %v", q)
	}
}

func TestRunLogsPrefixAndPodSelection(t *testing.T) {
	kc, _ := logsServer(t, "pod-a", "pod-b")
	var out bytes.Buffer
	if err := runLogs(context.Background(), kc, &out, "kairon-node", &logsOpts{Namespace: "kairon-system", Tail: 10}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "[pod-a] line one from pod-a") || !strings.Contains(out.String(), "[pod-b] line two") {
		t.Fatalf("several pods: every line carries the pod name:\n%s", out.String())
	}
	out.Reset()
	if err := runLogs(context.Background(), kc, &out, "kairon-node", &logsOpts{Namespace: "kairon-system", Pod: "pod-b"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "[") || !strings.Contains(out.String(), "line one from pod-b") {
		t.Fatalf("one pod: no prefix:\n%s", out.String())
	}
	out.Reset()
	if err := runLogs(context.Background(), kc, &out, "kairon-node", &logsOpts{Namespace: "kairon-system", Node: "node-1"}); err != nil || !strings.Contains(out.String(), "pod-b") || strings.Contains(out.String(), "pod-a") {
		t.Fatalf("--node selects pods by node: %v\n%s", err, out.String())
	}
	err := runLogs(context.Background(), kc, &out, "kairon-node", &logsOpts{Namespace: "kairon-system", Pod: "nope"})
	if err == nil || !strings.Contains(err.Error(), "no kairon-node pods found") {
		t.Fatalf("no match: %v", err)
	}
}

// ---- flags: file alias, unknown flags, -o ----

func TestFileFlagAndDeprecatedOutputAlias(t *testing.T) {
	var file string
	cmd := &cobra.Command{Use: "x", RunE: func(*cobra.Command, []string) error { return nil }}
	addFileFlag(cmd, &file, "the file")
	var errBuf bytes.Buffer
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--file", "a.tgz"})
	if err := cmd.Execute(); err != nil || file != "a.tgz" || errBuf.Len() != 0 {
		t.Fatalf("--file: %q %v stderr %q", file, err, errBuf.String())
	}
	for _, arg := range []string{"-o", "--output"} {
		file = ""
		errBuf.Reset()
		cmd.SetArgs([]string{arg, "b.tgz"})
		if err := cmd.Execute(); err != nil || file != "b.tgz" {
			t.Fatalf("%s: %q %v", arg, file, err)
		}
		if w := errBuf.String(); strings.Count(w, "\n") != 1 || !strings.Contains(w, "deprecated") || !strings.Contains(w, "--file") {
			t.Fatalf("%s must print a one-line deprecation warning on stderr, got %q", arg, w)
		}
	}
	if f := cmd.Flags().Lookup("output"); f == nil || !f.Hidden {
		t.Fatal("the alias must be hidden from help")
	}
}

func TestCreateNewFileRefusesExisting(t *testing.T) {
	p := filepath.Join(t.TempDir(), "dump.tgz")
	f, err := createNewFile(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	_, err = createNewFile(p)
	if err == nil || !strings.Contains(err.Error(), "file exists; choose another path or remove it") || !errors.Is(err, os.ErrExist) {
		t.Fatalf("err = %v", err)
	}
}

func TestUnknownFlagMessages(t *testing.T) {
	fs := flag.NewFlagSet("volumes", flag.ExitOnError) // must not exit or print usage
	fs.String("namespace", "default", "")
	fs.String("n", "default", "")
	err := parseAllFlags(fs, []string{"--bogus"})
	if err == nil || err.Error() != `unknown flag "--bogus" for volumes` {
		t.Fatalf("err = %v", err)
	}
	if err := parseAllFlags(fs, []string{"--bogus=3"}); err == nil || err.Error() != `unknown flag "--bogus" for volumes` {
		t.Fatalf("err = %v", err)
	}
	if err := parseAllFlags(fs, []string{"-x"}); err == nil || err.Error() != `unknown flag "-x" for volumes` {
		t.Fatalf("err = %v", err)
	}
	if err := parseAllFlags(fs, []string{"-n", "prod"}); err != nil {
		t.Fatalf("known flag: %v", err)
	}
	// cobra's own wording is rewritten the same way.
	if got := unknownFlagError("stop", errors.New("unknown flag: --bogus")); got.Error() != `unknown flag "--bogus" for stop` {
		t.Fatalf("cobra: %v", got)
	}
	if got := unknownFlagError("stop", errors.New("invalid argument")); got.Error() != "invalid argument" {
		t.Fatalf("other errors pass through: %v", got)
	}
}

func TestRejectUnknownFlags(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"web-1"}, ""},
		{[]string{"web-1", "--dry-run", "--paused", "-n", "prod"}, ""},
		{[]string{"web-1", "--namespace=prod"}, ""},
		{[]string{"web-1", "--dry-run=server"}, ""},
		{[]string{"web-1", "--bogus"}, `unknown flag "--bogus" for start`},
		{[]string{"--typo", "web-1"}, `unknown flag "--typo" for start`},
		{[]string{"web-1", "-q"}, `unknown flag "-q" for start`},
		{[]string{"web-1", "--", "--anything"}, ""},
	}
	for _, c := range cases {
		err := rejectUnknownFlags("start", c.args, "dry-run", "paused")
		if (c.want == "") != (err == nil) || (err != nil && err.Error() != c.want) {
			t.Errorf("%v: err = %v, want %q", c.args, err, c.want)
		}
	}
	// -n's value is not a flag, even when it looks like one.
	if err := rejectUnknownFlags("start", []string{"-n", "--odd"}); err != nil {
		t.Errorf("-n value: %v", err)
	}
}

func TestMachineSetHistoryAndStatusOutput(t *testing.T) {
	ms := model.MachineSet{Metadata: model.ObjectMeta{Name: "web", Namespace: "default"}}
	ms.Spec.Replicas = 2
	kc, _ := fixfServer(t, func(w http.ResponseWriter, _ *http.Request, _ string) { fixfJSON(w, ms) })
	var b bytes.Buffer
	if err := machineSetHistoryOut(context.Background(), kc, "default", "web", &b, "json"); err != nil {
		t.Fatal(err)
	}
	var h map[string]string
	if err := json.Unmarshal(b.Bytes(), &h); err != nil || h["name"] != "web" || h["namespace"] != "default" {
		t.Fatalf("history json %s %v", b.String(), err)
	}
	b.Reset()
	if err := machineSetStatusOut(context.Background(), kc, "default", "web", &b, time.Now(), "yaml"); err != nil || !strings.Contains(b.String(), "desired: 2") {
		t.Fatalf("status yaml %q %v", b.String(), err)
	}
	b.Reset()
	if err := machineSetHistoryOut(context.Background(), kc, "default", "web", &b, "xml"); err == nil {
		t.Fatal("unknown format must fail")
	}
	// The default stays the table.
	b.Reset()
	if err := machineSetHistory(context.Background(), kc, "default", "web", &b); err != nil || !strings.HasPrefix(squashCols(b.String()), "NAME\tNAMESPACE\tCURRENT") {
		t.Fatalf("default output changed: %q %v", b.String(), err)
	}
}

func TestFleetGetOutput(t *testing.T) {
	items := []map[string]string{{"name": "a"}}
	var b bytes.Buffer
	if done, err := writeList(&b, items, ""); done || err != nil || b.Len() != 0 {
		t.Fatalf("default must be left to the caller: %v %v", done, err)
	}
	if done, err := writeList(&b, items, "yaml"); !done || err != nil || !strings.Contains(b.String(), "- name: a") {
		t.Fatalf("yaml: %q", b.String())
	}
}

func TestCobraUnknownFlagIsRephrased(t *testing.T) {
	root := NewRootCmd(&Options{Namespace: "default"})
	root.SetArgs([]string{"stop", "web-1", "--bogus"})
	var errBuf bytes.Buffer
	root.SetErr(&errBuf)
	root.SetOut(io.Discard)
	err := root.Execute()
	if err == nil || err.Error() != `unknown flag "--bogus" for stop` {
		t.Fatalf("err = %v", err)
	}
}
