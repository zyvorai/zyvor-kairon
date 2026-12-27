// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
)

func TestNamespaceBeforeAction(t *testing.T) {
	for _, use := range []string{"backup", "backuppolicy", "dr", "mac", "describe", "claim", "fork", "top"} {
		var got []string
		cmd := legacyCmd(&Options{Namespace: "prod"}, use, "", "", func(_ context.Context, _ *kube.Client, args []string) { got = args })
		t.Setenv("KAIRON_KUBE_URL", "http://127.0.0.1:1")
		// Cobra hands a DisableFlagParsing command the root's -n first.
		cmd.SetArgs([]string{"-n", "prod", "create", "web"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%s: %v", use, err)
		}
		if want := []string{"create", "web", "--namespace", "prod"}; !slices.Equal(got, want) {
			t.Errorf("%s: args = %q, want %q", use, got, want)
		}
	}
}

func TestSplitAttachedSelector(t *testing.T) {
	got := splitAttachedSelector([]string{"-lapp=web", "-l", "a=b", "-l=c=d", "name", "--", "-lx=y"})
	want := []string{"-l", "app=web", "-l", "a=b", "-l=c=d", "name", "--", "-lx=y"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
}

func TestAllNamespacesColumnsAlign(t *testing.T) {
	kc := routeAPI(t, map[string]string{
		"/apis/kairon.zyvor.dev/v1/machinequotas": `{"items":[{"metadata":{"namespace":"a"}},{"metadata":{"namespace":"a-much-longer-namespace"}}]}`,
	})
	for name, table := range map[string]func(io.Writer, string){
		"tabs": func(w io.Writer, ns string) {
			_, _ = io.WriteString(w, "NAME\tNODE\tPHASE\n"+ns+"-vm\t-\t\x1b[32mRunning\x1b[0m\n")
		},
		"spaces": func(w io.Writer, ns string) {
			width := strings.Repeat(" ", len(ns)+1)
			_, _ = io.WriteString(w, "NAME"+width+"NODE  PHASE\n"+ns+"-vm  -     Running\n")
		},
	} {
		var out bytes.Buffer
		if err := getAllNamespaces(context.Background(), kc, &out, "quota", nil, table); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(ansiEscape.ReplaceAllString(out.String(), "")), "\n")
		if len(lines) != 3 || strings.Contains(out.String(), "\t") {
			t.Fatalf("%s:\n%s", name, out.String())
		}
		for _, line := range lines[1:] {
			if strings.Index(line, " -  ")+1 != strings.Index(lines[0], "NODE") || strings.Index(line, "Running") != strings.Index(lines[0], "PHASE") {
				t.Errorf("%s: misaligned:\n%s", name, out.String())
			}
		}
	}
}

func TestColorFlagIsConsumed(t *testing.T) {
	got := extractConnFlags([]string{"--color", "auto", "list", "--color=auto"})
	if !slices.Equal(got, []string{"list"}) {
		t.Fatalf("got %q", got)
	}
}
