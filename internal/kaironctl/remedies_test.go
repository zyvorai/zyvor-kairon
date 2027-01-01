// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

// newRemedyServer serves one Machine and records every patch, with its query.
func newRemedyServer(t *testing.T, machine string) func() []string {
	t.Helper()
	var mu sync.Mutex
	var patches []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			patches = append(patches, r.URL.RawQuery+" "+string(body))
			mu.Unlock()
		}
		_, _ = io.WriteString(w, machine)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("KAIRON_KUBE_URL", srv.URL)
	t.Setenv("KAIRON_KUBE_TOKEN", "")
	t.Setenv("KAIRON_KUBE_CA", "")
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("KAIRON_RBAC_ACTIONS", "")
	return func() []string { mu.Lock(); defer mu.Unlock(); return patches }
}

const (
	hibernatedMachine = `{"metadata":{"name":"web"},"spec":{"powerState":"Hibernated"},"status":{"hibernation":{"node":"n1"}}}`
	gaveUpMachine     = `{"metadata":{"name":"web","annotations":{"kairon.zyvor.dev/health-restarts":"3","kairon.zyvor.dev/health-restarts-exhausted":"true"}},"spec":{}}`
	plainMachine      = `{"metadata":{"name":"web"},"spec":{"powerState":"Running"}}`
)

func TestRemediesRefuseWhenThereIsNothingToFix(t *testing.T) {
	for verb, want := range map[string]string{
		"discard-hibernation":   "no saved hibernation state",
		"rearm-health-restarts": "nothing to re-arm",
	} {
		t.Run(verb, func(t *testing.T) {
			patches := newRemedyServer(t, plainMachine)
			_, err := runRootNS(t, verb, "web")
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("want %q, got %v", want, err)
			}
			if len(patches()) != 0 {
				t.Fatalf("patched anyway: %v", patches())
			}
		})
	}
}

func TestDiscardHibernationAsksFirst(t *testing.T) {
	patches := newRemedyServer(t, hibernatedMachine)
	oldTTY := confirmIsTTY
	t.Cleanup(func() { confirmIsTTY = oldTTY })
	confirmIsTTY = func() bool { return false }

	_, err := runRootNS(t, "discard-hibernation", "web")
	if err == nil || !strings.Contains(err.Error(), "--yes") || len(patches()) != 0 {
		t.Fatalf("err=%v patches=%v", err, patches())
	}

	out := captureStdout(t, func() {
		if _, err := runRootNS(t, "discard-hibernation", "web", "--yes"); err != nil {
			t.Error(err)
		}
	})
	got := patches()
	if len(got) != 1 || !strings.Contains(got[0], `"`+model.AnnotationDiscardHibernation+`":"true"`) {
		t.Fatalf("patches %v", got)
	}
	if !strings.Contains(out, "kaironctl start web -n prod") {
		t.Fatalf("no start hint: %q", out)
	}
}

func TestRemediesDryRun(t *testing.T) {
	for verb, machine := range map[string]string{
		"discard-hibernation":   hibernatedMachine,
		"rearm-health-restarts": gaveUpMachine,
	} {
		t.Run(verb, func(t *testing.T) {
			patches := newRemedyServer(t, machine)
			out := captureStdout(t, func() {
				if _, err := runRootNS(t, verb, "web", "--dry-run"); err != nil {
					t.Error(err)
				}
			})
			got := patches()
			if len(got) != 1 || !strings.HasPrefix(got[0], "dryRun=All ") || !strings.Contains(out, "would be") {
				t.Fatalf("patches=%v out=%q", got, out)
			}
		})
	}
}

func TestRearmHealthRestartsClearsBothAnnotations(t *testing.T) {
	patches := newRemedyServer(t, gaveUpMachine)
	if _, err := runRootNS(t, "rearm-health-restarts", "web"); err != nil {
		t.Fatal(err)
	}
	got := patches()
	if len(got) != 1 {
		t.Fatalf("patches %v", got)
	}
	for _, a := range []string{model.AnnotationHealthRestarts, model.AnnotationHealthExhausted} {
		if !strings.Contains(got[0], `"`+a+`":null`) {
			t.Errorf("%s not cleared: %s", a, got[0])
		}
	}
}
