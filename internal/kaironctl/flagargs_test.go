// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
)

func testFlagSet() (*flag.FlagSet, *bool, *int, *string) {
	fs := flag.NewFlagSet("edit snapshotschedule", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs, fs.Bool("suspend", false, ""), fs.Int("interval-seconds", 0, ""), fs.String("runcmd", "", "")
}

func TestParseAllFlagsAcceptsSpacedBool(t *testing.T) {
	fs, suspend, interval, runcmd := testFlagSet()
	if err := parseAllFlags(fs, []string{"--suspend", "false", "--interval-seconds", "60", "--runcmd", "--suspend"}); err != nil {
		t.Fatal(err)
	}
	if *suspend || *interval != 60 || *runcmd != "--suspend" {
		t.Fatalf("suspend=%t interval=%d runcmd=%q", *suspend, *interval, *runcmd)
	}
}

func TestParseAllFlagsRejectsStrayArgument(t *testing.T) {
	fs, _, _, _ := testFlagSet()
	err := parseAllFlags(fs, []string{"stray", "--suspend"})
	if err == nil || !strings.Contains(err.Error(), `unexpected argument "stray"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestEditScheduleSuspendFalseResumes(t *testing.T) {
	var patch map[string]map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			_ = json.NewDecoder(r.Body).Decode(&patch)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	t.Setenv("KAIRON_KUBE_URL", srv.URL)
	kc, err := kube.FromEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	captureStdout(t, func() {
		cmdEdit(context.Background(), kc, []string{"snapshotschedule", "nightly", "--suspend", "false", "--interval-seconds", "43200"})
	})
	if patch["spec"]["suspend"] != false || patch["spec"]["intervalSeconds"] != float64(43200) {
		t.Fatalf("patch = %v", patch)
	}
}

func TestCreateAcceptsMachineKind(t *testing.T) {
	for args, want := range map[string]string{
		"machine web --image /a --dry-run": "name: web",
		"machine --image /a --dry-run":     "name: machine",
	} {
		out := captureStdout(t, func() { cmdCreate(context.Background(), nil, strings.Fields(args)) })
		if !strings.Contains(out, want) {
			t.Errorf("create %s = %q, want %q", args, out, want)
		}
	}
}
