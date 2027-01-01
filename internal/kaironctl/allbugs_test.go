// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

func TestRequireMigratableMachine(t *testing.T) {
	kc := routeAPI(t, map[string]string{
		"/apis/kairon.zyvor.dev/v1/namespaces/default/machines/kept": `{"metadata":{"name":"kept","namespace":"default"},"spec":{"nodeName":"n1","image":{"path":"/img"}},"status":{"phase":"Running","runtimeID":"rt"}}`,
		"/apis/kairon.zyvor.dev/v1/namespaces/default/machines/pvc":  `{"metadata":{"name":"pvc","namespace":"default"},"spec":{"nodeName":"n1","volumes":[{"name":"root","claimName":"root"}]},"status":{"phase":"Running","runtimeID":"rt"}}`,
	})
	ctx := context.Background()
	if err := requireMigratableMachine(ctx, kc, "default", "missing", "live"); err == nil || !strings.Contains(err.Error(), "machine/missing") {
		t.Fatalf("missing Machine: %v", err)
	}
	for _, strategy := range []string{"", "auto", "cold"} {
		if err := requireMigratableMachine(ctx, kc, "default", "kept", strategy); err == nil || !strings.Contains(err.Error(), "cannot be moved cold") {
			t.Errorf("kept disk, %q: %v", strategy, err)
		}
		if err := requireMigratableMachine(ctx, kc, "default", "pvc", strategy); err != nil {
			t.Errorf("PVC disk, %q: %v", strategy, err)
		}
	}
	for _, strategy := range []string{"live", "adaptive"} {
		if err := requireMigratableMachine(ctx, kc, "default", "kept", strategy); err != nil {
			t.Errorf("kept disk, %q: %v", strategy, err)
		}
	}
}

func TestUnknownSubcommandFails(t *testing.T) {
	for _, args := range [][]string{{"fleet", "typo"}, {"config", "typo"}, {"network", "typo"}} {
		root := NewRootCmd(nil)
		root.SetArgs(args)
		root.SetOut(io.Discard)
		if err := root.Execute(); err == nil || !strings.Contains(err.Error(), `unknown command "typo"`) {
			t.Errorf("%v: err = %v", args, err)
		}
	}
}

func TestNodeNotFoundHint(t *testing.T) {
	if got := apiErrorHint(404, `nodes "x" not found`); !strings.Contains(got, "kaironctl get nodes`") || strings.Contains(got, "namespace") {
		t.Fatalf("hint %q", got)
	}
}

func TestGetAllNamespaces(t *testing.T) {
	kc := routeAPI(t, map[string]string{
		"/apis/kairon.zyvor.dev/v1/machinequotas":              `{"items":[{"metadata":{"name":"q","namespace":"b"}},{"metadata":{"name":"q","namespace":"a"}}]}`,
		"/apis/kairon.zyvor.dev/v1/namespaces/a/machinequotas": `{"items":[{"metadata":{"name":"qa","namespace":"a"},"spec":{"maxTotalCpu":"x"},"status":{"conditions":[{"type":"Valid","status":"False","message":"invalid maxTotalCpu"}]}}]}`,
		"/apis/kairon.zyvor.dev/v1/namespaces/b/machinequotas": `{"items":[{"metadata":{"name":"qb","namespace":"b"},"status":{"conditions":[{"type":"Valid","status":"True"}]}}]}`,
	})
	ctx := context.Background()
	var out bytes.Buffer
	if err := getAllNamespaces(ctx, kc, &out, "quota", nil, func(w io.Writer, ns string) {
		printGetTable(ctx, kc, w, "quota", ns, nil, nil, false)
	}); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	cells := func(i int) []string { return strings.Fields(lines[i]) }
	if len(lines) != 3 || cells(0)[0] != "NAMESPACE" || cells(0)[1] != "NAME" || !strings.HasSuffix(lines[0], "ENFORCED") ||
		cells(1)[0] != "a" || cells(1)[1] != "qa" || !strings.HasSuffix(lines[1], "no") ||
		cells(2)[0] != "b" || cells(2)[1] != "qb" || !strings.HasSuffix(lines[2], "yes") {
		t.Fatalf("output:\n%s", out.String())
	}
	if rest, all := stripAllNamespaces([]string{"-A", "quotas"}); !all || len(rest) != 1 {
		t.Fatalf("rest=%v all=%v", rest, all)
	}
}

func TestCRDDriftDoesNotClaimAbsentCRDsAreCurrent(t *testing.T) {
	rep := doctorReport{}
	checkCRDDrift(context.Background(), routeAPI(t, nil), &rep, "v0.11.1")
	if len(rep.Checks) != 1 || rep.Checks[0].Status != checkSkip {
		t.Fatalf("want skipped, got %+v", rep.Checks)
	}
}
