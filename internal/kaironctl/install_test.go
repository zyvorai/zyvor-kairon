// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"helm.sh/helm/v3/pkg/release"

	"github.com/zyvorai/kairon/internal/model"
)

func TestBuildHelmUpgradeArgsInstall(t *testing.T) {
	h := &helmInstallOpts{
		ReleaseName: "kairon",
		Namespace:   "kairon-system",
		Chart:       "./charts/kairon",
		CreateNS:    true,
		Wait:        true,
		Timeout:     5 * time.Minute,
		Sets:        []string{"ui.enabled=true"},
		ValuesFiles: []string{"extra.yaml"},
		Version:     "0.9.0",
	}
	args := buildHelmUpgradeArgs(h, false)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"upgrade", "--install", "kairon", "./charts/kairon",
		"--namespace", "kairon-system", "--create-namespace",
		"--version", "0.9.0", "--set", "ui.enabled=true",
		"-f", "extra.yaml", "--wait", "--timeout",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("args %v missing %q", args, want)
		}
	}
}

func TestBuildHelmUpgradeArgsUpgradeOnly(t *testing.T) {
	h := &helmInstallOpts{ReleaseName: "kairon", Namespace: "kairon-system", Chart: "./charts/kairon"}
	args := buildHelmUpgradeArgs(h, true)
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "--install") || strings.Contains(joined, "--create-namespace") {
		t.Fatalf("upgrade-only args should omit --install/--create-namespace: %v", args)
	}
	if args[0] != "upgrade" || args[1] != "kairon" {
		t.Fatalf("args = %v", args)
	}
}

func TestBuildHelmUninstallArgs(t *testing.T) {
	h := &helmInstallOpts{ReleaseName: "kairon", Namespace: "kairon-system", Wait: true, Timeout: time.Minute, DryRun: true}
	args := buildHelmUninstallArgs(h)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "uninstall kairon") && (args[0] != "uninstall" || args[1] != "kairon") {
		t.Fatalf("args = %v", args)
	}
	if !strings.Contains(joined, "--dry-run") || !strings.Contains(joined, "--wait") {
		t.Fatalf("args = %v", args)
	}
}

func TestResolveChartEmbedded(t *testing.T) {
	path, tmp, err := resolveChartPath(embeddedChartSentinel)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if tmp == "" {
		t.Fatal("expected temp dir for embedded chart")
	}
	if _, err := os.Stat(filepath.Join(path, "Chart.yaml")); err != nil {
		t.Fatal(err)
	}
}

func TestInstallSDKDryRun(t *testing.T) {
	old := sdkInstallFn
	defer func() { sdkInstallFn = old }()
	called := false
	sdkInstallFn = func(h *helmInstallOpts, upgradeOnly bool) (*release.Release, error) {
		called = true
		if h.Chart != embeddedChartSentinel {
			t.Errorf("chart = %q, want embedded", h.Chart)
		}
		if !h.DryRun {
			t.Error("want DryRun")
		}
		return &release.Release{Manifest: "kind: Namespace\n"}, nil
	}
	h := &helmInstallOpts{
		ReleaseName: "kairon",
		Namespace:   "kairon-system",
		Chart:       embeddedChartSentinel,
		DryRun:      true,
		CreateNS:    true,
	}
	if err := runHelmInstall(context.Background(), h, false); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("expected sdkInstallFn")
	}
}

func TestInstallHelmCLIDryRun(t *testing.T) {
	old := helmRunner
	defer func() { helmRunner = old }()
	called := false
	helmRunner = func(ctx context.Context, args []string) error {
		called = true
		return nil
	}
	h := &helmInstallOpts{
		ReleaseName: "kairon",
		Namespace:   "kairon-system",
		Chart:       embeddedChartSentinel,
		DryRun:      true,
		CreateNS:    true,
		HelmCLI:     true,
	}
	if err := runHelmInstall(context.Background(), h, false); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("dry-run --helm-cli must not invoke helmRunner")
	}
}

func TestRootHelpContainsExamples(t *testing.T) {
	opts := &Options{Name: "kaironctl", Version: "test", Namespace: "default", Color: "never"}
	root := NewRootCmd(opts)
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetArgs([]string{"--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"install", "status", "get machines", "Examples:"} {
		if !strings.Contains(out, want) {
			t.Errorf("help missing %q\n%s", want, out)
		}
	}
}

func TestVersionNoKube(t *testing.T) {
	code := RunAs("kaironctl", []string{"version"}, "v-test")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func TestWithDefaultNamespace(t *testing.T) {
	got := withDefaultNamespace("staging", []string{"machines"})
	if len(got) < 3 || got[0] != "machines" || got[1] != "--namespace" || got[2] != "staging" {
		t.Fatalf("got %v", got)
	}
	got = withDefaultNamespace("staging", []string{"-n", "other", "machines"})
	if want := []string{"--namespace", "other", "machines"}; !slices.Equal(got, want) {
		t.Fatalf("-n must win over the root flag, in its long form: %v", got)
	}
	for _, in := range [][]string{{"web", "-n=other"}, {"web", "--namespace=other"}, {"web", "-namespace", "other"}} {
		if got = withDefaultNamespace("staging", in); !slices.Equal(got, []string{"web", "--namespace", "other"}) {
			t.Fatalf("%v -> %v", in, got)
		}
	}
	got = withDefaultNamespace("staging", []string{"web", "--", "ls", "-n"})
	if want := []string{"web", "--namespace", "staging", "--", "ls", "-n"}; !slices.Equal(got, want) {
		t.Fatalf("passthrough after -- must be untouched: %v", got)
	}
	got = withDefaultNamespace("default", []string{"lab-demo", "--image", "/x"})
	if len(got) != 3 || got[0] != "lab-demo" {
		t.Fatalf("default ns must not inject: %v", got)
	}
}

func TestUninstallRefusesWhenMachinesExist(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines" {
			_ = json.NewEncoder(w).Encode(model.MachineList{
				Items: []model.Machine{{Metadata: model.ObjectMeta{Name: "demo"}}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("KAIRON_KUBE_URL", srv.URL)
	t.Setenv("KAIRON_KUBE_TOKEN", "")
	t.Setenv("KAIRON_KUBE_INSECURE", "true")

	old := sdkUninstallFn
	defer func() { sdkUninstallFn = old }()
	sdkUninstallFn = func(h *helmInstallOpts) error {
		t.Fatal("sdk uninstall must not run when Machines exist without --force")
		return nil
	}
	h := &helmInstallOpts{ReleaseName: "kairon", Namespace: "kairon-system"}
	err := runHelmUninstall(context.Background(), h)
	if err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("want refuse-without-force error, got %v", err)
	}
}

func TestUninstallForceSkipsMachineGate(t *testing.T) {
	old := sdkUninstallFn
	defer func() { sdkUninstallFn = old }()
	called := false
	sdkUninstallFn = func(h *helmInstallOpts) error {
		called = true
		if !h.Force {
			t.Error("want Force")
		}
		return nil
	}
	h := &helmInstallOpts{ReleaseName: "kairon", Namespace: "kairon-system", Force: true, Yes: true}
	if err := runHelmUninstall(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("expected sdkUninstallFn")
	}
}

func TestRemoveCloneHelper(t *testing.T) {
	// cloneHelmOpts kept for callers; smoke that it copies.
	h := &helmInstallOpts{ReleaseName: "x", Chart: "embedded"}
	cp := cloneHelmOpts(h)
	cp.Chart = "other"
	if h.Chart != "embedded" {
		t.Fatal("clone must not mutate original")
	}
}

// -n after the verb reaches flag.FlagSet handlers, which only define
// -namespace.
func TestShortNamespaceFlagAfterVerb(t *testing.T) {
	var path atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path.Store(r.URL.Path)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("KAIRON_KUBE_URL", srv.URL)
	t.Setenv("KUBECONFIG", "/nonexistent")
	root := NewRootCmd(nil)
	root.SetArgs([]string{"scale", "machineset", "web", "-n", "team", "--replicas", "2"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if got, _ := path.Load().(string); got != "/apis/kairon.zyvor.dev/v1/namespaces/team/machinesets/web" {
		t.Fatalf("patched %q", got)
	}
}

func TestMoveLeadingNamespaceLast(t *testing.T) {
	cases := []struct{ in, want []string }{
		{[]string{"--namespace", "prod", "quota", "q", "--max-machines", "3"}, []string{"quota", "q", "--max-machines", "3", "--namespace", "prod"}},
		{[]string{"quota", "q", "--namespace", "prod"}, []string{"quota", "q", "--namespace", "prod"}},
		{[]string{"--namespace", "prod", "--", "x"}, []string{"--namespace", "prod", "--", "x"}},
		{[]string{"--namespace", "prod", "web", "--", "ls"}, []string{"web", "--namespace", "prod", "--", "ls"}},
	}
	for _, c := range cases {
		if got := moveLeadingNamespaceLast(c.in); !slices.Equal(got, c.want) {
			t.Errorf("%v -> %v, want %v", c.in, got, c.want)
		}
	}
}

func TestParseAllFlagsAcceptsNamespaceOnClusterWideVerbs(t *testing.T) {
	fs := flag.NewFlagSet("evacuate", flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "")
	if err := parseAllFlags(fs, []string{"--dry-run", "--namespace", "x"}); err != nil || !*dry {
		t.Fatalf("err=%v dry=%v", err, *dry)
	}
}

func TestDryRunNeedsNoCluster(t *testing.T) {
	if !dryRunNeedsNoCluster("import", []string{"ova", "x.ova", "--url", "u", "--dry-run"}) {
		t.Error("import ova --dry-run must not need a cluster")
	}
	for _, a := range [][]string{{"ova", "x.ova"}, {"kubevirt", "--dry-run"}, {}} {
		if dryRunNeedsNoCluster("import", a) {
			t.Errorf("%v must need a cluster", a)
		}
	}
	if dryRunNeedsNoCluster("create", []string{"ova", "--dry-run"}) {
		t.Error("only import is offline")
	}
}
