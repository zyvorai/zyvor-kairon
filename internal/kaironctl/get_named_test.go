// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
)

func namedGetServer(t *testing.T) *kube.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		web1 := `{"metadata":{"name":"web-1","namespace":"default"},"spec":{}}`
		db := `{"metadata":{"name":"db","namespace":"default"},"spec":{}}`
		switch r.URL.Path {
		case "/apis/kairon.zyvor.dev/v1/namespaces/default/machines":
			_, _ = w.Write([]byte(`{"items":[` + web1 + `,` + db + `]}`))
		case "/apis/kairon.zyvor.dev/v1/namespaces/default/machines/web-1":
			_, _ = w.Write([]byte(web1))
		case "/apis/kairon.zyvor.dev/v1/namespaces/default/machines/db":
			_, _ = w.Write([]byte(db))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("KAIRON_KUBE_URL", srv.URL)
	kc, err := kube.FromEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	return kc
}

func TestGetByNameShowsOnlyThatObject(t *testing.T) {
	kc := namedGetServer(t)
	out := captureStdout(t, func() { cmdGet(context.Background(), kc, []string{"machine", "web-1"}) })
	if !strings.Contains(out, "web-1") || strings.Contains(out, "\ndb\t") {
		t.Fatalf("get machine web-1 = %q, want only web-1", out)
	}
	out = captureStdout(t, func() { cmdGet(context.Background(), kc, []string{"machine", "web-1", "-o", "json"}) })
	var obj struct {
		Metadata struct{ Name string } `json:"metadata"`
		Items    []any                 `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &obj); err != nil || obj.Metadata.Name != "web-1" || obj.Items != nil {
		t.Fatalf("get machine web-1 -o json = %q (%v), want the object itself", out, err)
	}
	out = captureStdout(t, func() { cmdGet(context.Background(), kc, []string{"machines", "web-1", "db", "-o", "name"}) })
	if want := "machines.kairon.zyvor.dev/web-1\nmachines.kairon.zyvor.dev/db\n"; out != want {
		t.Fatalf("-o name = %q, want %q", out, want)
	}
}

func TestGetByMissingNameFails(t *testing.T) {
	kc := namedGetServer(t)
	if _, err := getNamed(context.Background(), kc, "machine", "default", []string{"nope"}); err == nil {
		t.Fatal("want an error for a machine that does not exist")
	}
	var b bytes.Buffer
	if err := getStructured(context.Background(), kc, &b, "machines", "default", nil, "name"); err != nil {
		t.Fatal(err)
	}
}

func TestAcceleratorProfilesAreClusterScoped(t *testing.T) {
	if got, want := listPath("machineacceleratorprofiles", false, "default"), "/apis/kairon.zyvor.dev/v1/machineacceleratorprofiles"; got != want {
		t.Fatalf("listPath = %q, want %q", got, want)
	}
}

func TestGetWideAddsColumns(t *testing.T) {
	kc := namedGetServer(t)
	out := captureStdout(t, func() { cmdGet(context.Background(), kc, []string{"machines", "-o", "wide"}) })
	if !strings.HasPrefix(out, "NAME\tNODE\tPHASE\tCPU\tMEMORY\tIP\tHIBERNATED\tAGE\tINSTANCETYPE\tIMAGE\n") || !strings.Contains(out, "web-1") {
		t.Fatalf("get machines -o wide = %q, want the wide header and rows", out)
	}
	if args, wide := stripWideOutput([]string{"machines", "--output=wide", "-n", "x"}); !wide || len(args) != 3 {
		t.Fatalf("stripWideOutput = %v %v", args, wide)
	}
}
