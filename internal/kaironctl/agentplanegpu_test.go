// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Synthetic topologies only: no GPU hardware was involved.
func TestAgentPlaneGPUTools(t *testing.T) {
	const topo = `{"items":[
	 {"metadata":{"name":"gpu-1"},"status":{"devices":[
	  {"bdf":"0000:17:00.0","class":"gpu","vendor":"10de","device":"2330","vramGiB":80,"allocatable":true,"health":"Healthy"},
	  {"bdf":"0000:86:00.0","class":"gpu","vendor":"10de","device":"2330","vramGiB":80,"allocatable":true,"health":"Unhealthy","healthReasons":["1 fatal PCIe AER errors"]}]}}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/apis/kairon.zyvor.dev/v1/nodetopologies":
			_, _ = io.WriteString(w, topo)
		case r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/default/machines/mine":
			_, _ = io.WriteString(w, `{"metadata":{"name":"mine","namespace":"default","labels":{"kairon.zyvor.dev/tenant":"acme"}},"spec":{"devices":[{"name":"g","class":"gpu","count":2}]},"status":{"phase":"Pending","message":"0/1 nodes fit"}}`)
		case r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/default/machines/theirs":
			_, _ = io.WriteString(w, `{"metadata":{"name":"theirs","namespace":"default","labels":{"kairon.zyvor.dev/tenant":"other"}},"spec":{"devices":[{"name":"g","class":"gpu"}]}}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	call := func(id int, name, args string) string {
		return `{"jsonrpc":"2.0","id":` + string(rune('0'+id)) + `,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
	}

	t.Setenv("KAIRON_MCP_TENANT", "")
	got := callMCP(t, false, srv.URL,
		call(1, "list_gpus", `{}`),
		call(2, "gpu_health", `{"node":"gpu-1"}`),
		call(3, "explain_gpu_pending", `{"machine":"mine"}`),
		call(4, "list_gpus", `{"node":"nowhere"}`),
	)
	if !strings.Contains(got["1"], `"free": true`) || !strings.Contains(got["1"], `"vramGiB": 80`) || !strings.Contains(got["1"], `"apply": false`) {
		t.Fatalf("list_gpus: %s", got["1"])
	}
	if !strings.Contains(got["2"], `"aer": true`) || !strings.Contains(got["2"], `"unhealthy": 1`) {
		t.Fatalf("gpu_health: %s", got["2"])
	}
	if !strings.Contains(got["3"], `"pending": true`) || !strings.Contains(got["3"], "0/1 nodes fit") || !strings.Contains(got["3"], "unhealthy") {
		t.Fatalf("explain_gpu_pending: %s", got["3"])
	}
	if !strings.Contains(got["4"], `"nodes": []`) {
		t.Fatalf("unknown node: %s", got["4"])
	}

	t.Setenv("KAIRON_MCP_TENANT", "acme")
	got = callMCP(t, false, srv.URL,
		call(1, "list_gpus", `{}`),
		call(2, "gpu_health", `{}`),
		call(3, "explain_gpu_pending", `{"machine":"mine"}`),
		call(4, "explain_gpu_pending", `{"machine":"theirs"}`),
	)
	for _, id := range []string{"1", "2", "4"} {
		if !strings.HasPrefix(got[id], "tool-error:") {
			t.Fatalf("call %s must be refused for a tenant-scoped caller: %s", id, got[id])
		}
	}
	if !strings.Contains(got["3"], `"pending": true`) {
		t.Fatalf("own machine must be explained: %s", got["3"])
	}
}

func TestGPUToolsAreReadOnly(t *testing.T) {
	for _, tool := range agentPlaneGPUTools("default", nil) {
		if tool.Write {
			t.Fatalf("%s must not be a write tool", tool.Name)
		}
	}
}
