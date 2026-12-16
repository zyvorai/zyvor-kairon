// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/zyvorai/kairon/internal/fleet"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// withTTY fakes stdin: a terminal (or not) that answers with input.
func withTTY(t *testing.T, tty bool, input string) *bytes.Buffer {
	t.Helper()
	oldIn, oldOut, oldTTY := confirmIn, confirmOut, confirmIsTTY
	out := &bytes.Buffer{}
	confirmIn, confirmOut, confirmIsTTY = strings.NewReader(input), out, func() bool { return tty }
	t.Cleanup(func() { confirmIn, confirmOut, confirmIsTTY = oldIn, oldOut, oldTTY })
	return out
}

func TestConfirmAction(t *testing.T) {
	withTTY(t, false, "")
	if err := confirmAction(true, "delete x"); err != nil {
		t.Fatalf("--yes must pass: %v", err)
	}
	err := confirmAction(false, "delete x")
	if err == nil || !strings.Contains(err.Error(), "--yes") || !strings.Contains(err.Error(), "delete x") {
		t.Fatalf("non-TTY without --yes must refuse naming --yes, got %v", err)
	}
	out := withTTY(t, true, "y\n")
	if err := confirmAction(false, "delete x"); err != nil {
		t.Fatalf("answer y: %v", err)
	}
	if !strings.Contains(out.String(), "delete x? [y/N]") {
		t.Fatalf("prompt = %q", out.String())
	}
	for _, in := range []string{"n\n", "\n", "", "maybe\n"} {
		withTTY(t, true, in)
		if err := confirmAction(false, "delete x"); err == nil || !strings.Contains(err.Error(), "aborted") {
			t.Fatalf("answer %q must abort, got %v", in, err)
		}
	}
}

func TestStripBoolFlag(t *testing.T) {
	v, rest := stripBoolFlag([]string{"machine", "-y", "a", "--yes=false", "--dry-run"}, "--yes", "-y")
	if v || strings.Join(rest, " ") != "machine a --dry-run" {
		t.Fatalf("v=%v rest=%v", v, rest)
	}
	v, rest = stripBoolFlag([]string{"a", "--yes"}, "--yes", "-y")
	if !v || len(rest) != 1 {
		t.Fatalf("v=%v rest=%v", v, rest)
	}
}

func TestSingleDeleteDryRunIsServerSideAndNeedsNoSelector(t *testing.T) {
	kc, calls := recordingAPI(t, testMachineJSON)
	out := captureStdout(t, func() {
		cmdDelete(context.Background(), kc, []string{"machine", "web-1", "--dry-run"})
	})
	m := mutations(calls())
	if len(m) != 1 || m[0].method != http.MethodDelete || !strings.Contains(m[0].query, "dryRun=All") {
		t.Fatalf("want one DELETE with dryRun=All, got %+v", m)
	}
	if !strings.Contains(out, "would be deleted") {
		t.Fatalf("output must say it would be deleted: %q", out)
	}
}

func TestBulkDeleteContinuesPastErrorsAndSummarizes(t *testing.T) {
	var mu sync.Mutex
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/web-2") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"kind":"Status","message":"forbidden"}`))
			return
		}
		mu.Lock()
		deleted = append(deleted, r.URL.Path)
		mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	kc := &kube.Client{BaseURL: srv.URL, HTTP: srv.Client()}
	var out bytes.Buffer
	err := bulkDelete(context.Background(), kc, &out, "default", "machine", "machine", []string{"web-1", "web-2", "web-3"}, false)
	if err == nil || !strings.Contains(err.Error(), "1 of 3") {
		t.Fatalf("want a failure count error, got %v", err)
	}
	if len(deleted) != 2 {
		t.Fatalf("web-3 must still be deleted after web-2 failed: %v", deleted)
	}
	for _, want := range []string{"machine/web-1 deleted", "FAILED machine/web-2", "machine/web-3 deleted", "2 deleted, 1 failed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	deleted = nil
	if err := bulkDelete(context.Background(), kc, &out, "default", "machine", "machine", []string{"a", "b"}, true); err != nil || len(deleted) != 0 {
		t.Fatalf("dry-run deleted %v err %v", deleted, err)
	}
	if !strings.Contains(out.String(), "2 machine object(s) would be deleted") {
		t.Fatalf("dry-run summary: %s", out.String())
	}
}

func TestBackupDeleteAndPolicyDryRun(t *testing.T) {
	kc, calls := recordingAPI(t, testMachineJSON)
	captureStdout(t, func() {
		cmdBackup(context.Background(), kc, []string{"delete", "b1", "--dry-run"})
		cmdBackupPolicy(context.Background(), kc, []string{"delete", "p1", "--dry-run"})
		cmdBackupPolicy(context.Background(), kc, []string{"suspend", "p1", "--dry-run"})
	})
	m := mutations(calls())
	if len(m) != 3 {
		t.Fatalf("want 3 mutations, got %+v", m)
	}
	for _, c := range m {
		if !strings.Contains(c.query, "dryRun=All") {
			t.Errorf("%s %s sent without dryRun=All", c.method, c.path)
		}
	}
}

func TestScaleDryRunIsServerSide(t *testing.T) {
	kc, calls := recordingAPI(t, testMachineJSON)
	out := captureStdout(t, func() {
		cmdScale(context.Background(), kc, []string{"machineset", "web", "--replicas", "0", "--dry-run"})
		cmdScale(context.Background(), kc, []string{"machinepool", "warm", "--replicas", "2", "--dry-run"})
	})
	m := mutations(calls())
	if len(m) != 2 || !strings.Contains(m[0].query, "dryRun=All") || !strings.Contains(m[1].query, "dryRun=All") {
		t.Fatalf("want two dry-run PATCHes, got %+v", m)
	}
	if strings.Contains(out, "scaled to 0 replicas\n") && !strings.Contains(out, "would be") {
		t.Fatalf("dry run must not claim a real scale: %q", out)
	}
}

func TestSnapshotRestoreDryRun(t *testing.T) {
	kc, calls := recordingAPI(t, testMachineJSON)
	out := captureStdout(t, func() {
		cmdRestore(context.Background(), kc, []string{"snap-1", "--target-claim", "pvc-new", "--dry-run"})
	})
	m := mutations(calls())
	if len(m) != 1 || m[0].method != http.MethodPost || !strings.Contains(m[0].query, "dryRun=All") {
		t.Fatalf("got %+v", m)
	}
	if !strings.Contains(out, "would be created") || strings.Contains(out, "point a new Machine") {
		t.Fatalf("output %q", out)
	}
}

type fakeSessions struct {
	fail map[string]bool
	did  []string
}

func (f *fakeSessions) DeleteAgentSession(_ context.Context, _, name string) error {
	if f.fail[name] {
		return fmt.Errorf("session %s is busy", name)
	}
	f.did = append(f.did, name)
	return nil
}

func TestSessionRmContinuesAndReportsPerName(t *testing.T) {
	f := &fakeSessions{fail: map[string]bool{"b": true}}
	var out bytes.Buffer
	err := removeSessions(context.Background(), &out, f, "default", []string{"a", "b", "c"})
	if err == nil || !strings.Contains(err.Error(), "1 of 3") || !strings.Contains(err.Error(), "b") {
		t.Fatalf("err = %v", err)
	}
	if strings.Join(f.did, ",") != "a,c" {
		t.Fatalf("c must be deleted after b failed: %v", f.did)
	}
	for _, want := range []string{"agentsession/a deleted", "FAILED agentsession/b: session b is busy", "agentsession/c deleted"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := removeSessions(kube.WithDryRun(context.Background()), &out, &fakeSessions{}, "default", []string{"a"}); err != nil || !strings.Contains(out.String(), "would be deleted") {
		t.Fatalf("dry run: %v %q", err, out.String())
	}
}

func TestContainerRunRejectsRmWithDetach(t *testing.T) {
	root := NewRootCmd(&Options{Namespace: "default"})
	root.SetArgs([]string{"container", "run", "--rm", "--detach", "alpine:3.22"})
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "--rm cannot be combined with --detach") {
		t.Fatalf("err = %v", err)
	}
}

// uiRecorder is a kairon-ui stand-in that records every request.
func uiRecorder(t *testing.T, images string) (*[]string, func()) {
	t.Helper()
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/images" {
			_, _ = w.Write([]byte(images))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Setenv("KAIRON_UI_URL", srv.URL)
	t.Setenv("KAIRON_UI_TOKEN", "tok")
	t.Setenv("KUBECONFIG", t.TempDir()+"/none")
	t.Setenv("KAIRON_KUBE_URL", "")
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	return &got, srv.Close
}

func mutatingUI(calls []string) []string {
	var out []string
	for _, c := range calls {
		if !strings.HasPrefix(c, "GET ") {
			out = append(out, c)
		}
	}
	return out
}

func runRootNS(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := NewRootCmd(&Options{Namespace: "prod"})
	root.SetArgs(append([]string{"-n", "prod"}, args...))
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	err := root.Execute()
	return buf.String(), err
}

func TestGuardedUIVerbsRefuseWithoutYesAndHonourDryRun(t *testing.T) {
	cases := [][]string{
		{"guest", "vm-restore", "web", "before"},
		{"guest", "vm-snapshot-delete", "web", "before"},
		{"guest", "freeze", "web"},
		{"runtime", "pools", "delete", "n1", "p"},
		{"runtime", "catalog", "delete", "n1", "a"},
	}
	for _, c := range cases {
		withTTY(t, false, "")
		got, done := uiRecorder(t, `[]`)
		_, err := runRootNS(t, c...)
		if err == nil || !strings.Contains(err.Error(), "--yes") {
			t.Errorf("%v: want refusal naming --yes, got %v", c, err)
		}
		if len(*got) != 0 {
			t.Errorf("%v: refused but sent %v", c, *got)
		}
		out, err := runRootNS(t, append(append([]string{}, c...), "--dry-run")...)
		if err != nil || !strings.Contains(out, "dry run: would") || len(*got) != 0 {
			t.Errorf("%v --dry-run: err=%v out=%q sent=%v", c, err, out, *got)
		}
		if _, err := runRootNS(t, append(append([]string{}, c...), "--yes")...); err != nil || len(*got) != 1 {
			t.Errorf("%v --yes: err=%v sent=%v", c, err, *got)
		}
		done()
	}
}

func TestGuardedVerbPromptsOnTTY(t *testing.T) {
	out := withTTY(t, true, "n\n")
	got, done := uiRecorder(t, `[]`)
	defer done()
	if _, err := runRootNS(t, "guest", "vm-restore", "web", "before"); err == nil || !strings.Contains(err.Error(), "aborted") {
		t.Fatalf("declined: %v", err)
	}
	if len(*got) != 0 || !strings.Contains(out.String(), "restore prod/web to VM snapshot before") {
		t.Fatalf("sent %v prompt %q", *got, out.String())
	}
}

func TestFleetDeleteAndReleaseRefuseWithoutYes(t *testing.T) {
	withTTY(t, false, "")
	for _, c := range [][]string{
		{"fleet", "delete", fleet.SortedResources()[0], "q"},
		{"fleet", "release-address", "net", "uid-1"},
	} {
		_, err := runRootNS(t, c...)
		if err == nil || !strings.Contains(err.Error(), "--yes") {
			t.Errorf("%v: err = %v", c, err)
		}
	}
}

func TestImageDeleteConfirmsAndWarnsOnReferrers(t *testing.T) {
	withTTY(t, false, "")
	got, done := uiRecorder(t, `[{"name":"ubuntu","digest":"sha256:abc"}]`)
	defer done()
	if _, err := runRootNS(t, "image", "delete", "ubuntu"); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("want refusal, got %v", err)
	}
	if len(mutatingUI(*got)) != 0 {
		t.Fatalf("refused but sent %v", *got)
	}
	if out, err := runRootNS(t, "image", "delete", "ubuntu", "--dry-run"); err != nil || !strings.Contains(out, "would be deleted") || len(mutatingUI(*got)) != 0 {
		t.Fatalf("dry-run: %v %q %v", err, out, *got)
	}
	if _, err := runRootNS(t, "image", "delete", "ubuntu", "--yes"); err != nil {
		t.Fatal(err)
	}
	if m := mutatingUI(*got); len(m) != 1 || m[0] != "DELETE /api/v1/images/ubuntu" {
		t.Fatalf("calls %v", *got)
	}
}

func TestMachinesUsingImage(t *testing.T) {
	mk := func(ns, name, digest string) model.Machine {
		m := model.Machine{Metadata: model.ObjectMeta{Name: name, Namespace: ns}}
		m.Spec.Image.Digest = digest
		return m
	}
	ms := []model.Machine{mk("b", "z", "sha256:abc"), mk("a", "y", "sha256:abc"), mk("a", "x", "sha256:other")}
	if got := strings.Join(machinesUsingImage(ms, "sha256:abc"), ","); got != "a/y,b/z" {
		t.Fatalf("got %q", got)
	}
	if got := machinesUsingImage(ms, ""); len(got) != 0 {
		t.Fatalf("unknown digest must match nothing: %v", got)
	}
}

func TestRemoveSSHKeyScriptRefusesLastKeyUnlessAllowed(t *testing.T) {
	plain := removeKeysScript(false, false)
	if plain != removeKeysSh || !strings.Contains(plain, "last SSH key") || !strings.Contains(plain, "exit 4") {
		t.Fatal("the default script must refuse to remove the last key")
	}
	if s := removeKeysScript(true, true); !strings.HasPrefix(s, "allow_empty=1\ndry=1\n") {
		t.Fatalf("flags not prefixed: %q", s[:40])
	}
}

func TestSetPasswordDryRunReadsNoPassword(t *testing.T) {
	old := readSecret
	readSecret = func(string) (string, error) { t.Fatal("dry run must not prompt"); return "", nil }
	defer func() { readSecret = old }()
	got, done := uiRecorder(t, `[]`)
	defer done()
	if _, err := runRootNS(t, "credentials", "set-password", "web", "--user", "ubuntu", "--dry-run"); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 0 {
		t.Fatalf("sent %v", *got)
	}
}

// /dev/null is a character device but not a terminal: a script run with
// </dev/null must be refused (naming --yes), not shown a prompt.
func TestStdinIsTTYFalseForDevNull(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Skip(err)
	}
	defer func() { _ = f.Close() }()
	old := os.Stdin
	os.Stdin = f
	defer func() { os.Stdin = old }()
	if stdinIsTTY() {
		t.Fatal("/dev/null must not count as an interactive terminal")
	}
	err = confirmDestructive(io.Discard, strings.NewReader(""), stdinIsTTY(), false, "Failing over plan x")
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("want a refusal naming --yes, got %v", err)
	}
}
