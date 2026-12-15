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
	"sync"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

type recordedCall struct{ method, path, query string }

// recordingAPI answers GETs of a Machine and of anything else with fixed
// bodies and records every request, so a test can assert what was sent.
func recordingAPI(t *testing.T, machine string) (*kube.Client, func() []recordedCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []recordedCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, recordedCall{r.Method, r.URL.Path, r.URL.RawQuery})
		mu.Unlock()
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/machines/web-1") {
			_, _ = w.Write([]byte(machine))
			return
		}
		_, _ = w.Write([]byte(`{"metadata":{"name":"x"}}`))
	}))
	t.Cleanup(srv.Close)
	return &kube.Client{BaseURL: srv.URL, HTTP: srv.Client()}, func() []recordedCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedCall(nil), calls...)
	}
}

const testMachineJSON = `{"metadata":{"name":"web-1","namespace":"default","uid":"u-1"},
 "spec":{"volumes":[{"name":"root","claimName":"root-pvc"}],"disks":[{"name":"data","claimName":"data-pvc"}],
 "network":{"mode":"tap","extraInterfaces":[{"name":"eth1","bridge":"br1"}]}},
 "status":{"phase":"Running","attachedDisks":["data"]}}`

// mutations returns the non-GET calls.
func mutations(calls []recordedCall) []recordedCall {
	var out []recordedCall
	for _, c := range calls {
		if c.method != http.MethodGet {
			out = append(out, c)
		}
	}
	return out
}

func wantOneDryRun(t *testing.T, calls []recordedCall, method string) {
	t.Helper()
	m := mutations(calls)
	if len(m) != 1 || m[0].method != method || m[0].query != "dryRun=All" {
		t.Fatalf("want exactly one %s with dryRun=All, got %+v", method, calls)
	}
}

func TestKubeWithDryRun(t *testing.T) {
	kc, calls := recordingAPI(t, testMachineJSON)
	ctx := kube.WithDryRun(context.Background())
	if _, err := kc.GetMachine(ctx, "default", "web-1"); err != nil {
		t.Fatal(err)
	}
	if err := kc.PatchMachine(ctx, "default", "web-1", map[string]any{"spec": map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if err := kc.PatchMachine(context.Background(), "default", "web-1", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if got[0].query != "" || got[1].query != "dryRun=All" || got[2].query != "" {
		t.Fatalf("GET and a plain patch must not carry dryRun, the dry patch must: %+v", got)
	}
}

func TestSnapshotDryRunStoresNothing(t *testing.T) {
	kc, calls := recordingAPI(t, testMachineJSON)
	cmdSnapshot(context.Background(), kc, []string{"web-1", "--dry-run"})
	wantOneDryRun(t, calls(), http.MethodPost)
}

func TestBackupCreateDryRunStoresNothing(t *testing.T) {
	kc, calls := recordingAPI(t, testMachineJSON)
	cmdBackup(context.Background(), kc, []string{"create", "web-1", "--dry-run"})
	wantOneDryRun(t, calls(), http.MethodPost)
}

func TestDiskAndNICDryRunStoreNothing(t *testing.T) {
	ctx := context.Background()
	for name, run := range map[string]func(kc *kube.Client){
		"disk attach": func(kc *kube.Client) {
			cmdDisk(ctx, kc, []string{"attach", "web-1", "extra", "--claim", "c", "--dry-run"})
		},
		"disk detach": func(kc *kube.Client) { cmdDisk(ctx, kc, []string{"detach", "web-1", "data", "--dry-run"}) },
		"nic add": func(kc *kube.Client) {
			cmdNIC(ctx, kc, []string{"add", "web-1", "eth2", "--bridge", "br2", "--dry-run"})
		},
		"nic remove": func(kc *kube.Client) { cmdNIC(ctx, kc, []string{"remove", "web-1", "eth1", "--dry-run"}) },
	} {
		t.Run(name, func(t *testing.T) {
			kc, calls := recordingAPI(t, testMachineJSON)
			run(kc)
			wantOneDryRun(t, calls(), http.MethodPatch)
		})
	}
}

func TestEditDryRunStoresNothing(t *testing.T) {
	kc, calls := recordingAPI(t, testMachineJSON)
	cmdEdit(context.Background(), kc, []string{"machine", "web-1", "--priority", "5", "--dry-run"})
	wantOneDryRun(t, calls(), http.MethodPatch)

	kc, calls = recordingAPI(t, testMachineJSON)
	cmdEdit(context.Background(), kc, []string{"quota", "q1", "--max-machines", "3", "--dry-run=server"})
	wantOneDryRun(t, calls(), http.MethodPatch)

	kc, calls = recordingAPI(t, testMachineJSON)
	cmdEdit(context.Background(), kc, []string{"machine", "web-1", "--priority", "5"})
	if m := mutations(calls()); len(m) != 1 || m[0].query != "" {
		t.Fatalf("without --dry-run the patch must be real: %+v", calls())
	}
}

func TestStripDryRun(t *testing.T) {
	on, rest, err := stripDryRun([]string{"machine", "a", "--dry-run", "--priority", "1"})
	if err != nil || !on || strings.Join(rest, " ") != "machine a --priority 1" {
		t.Fatalf("%v %v %v", on, rest, err)
	}
	if on, _, _ = stripDryRun([]string{"--dry-run=false"}); on {
		t.Fatal("--dry-run=false must be off")
	}
	if _, _, err = stripDryRun([]string{"--dry-run=maybe"}); err == nil {
		t.Fatal("bad value must fail")
	}
}

func testMachine(t *testing.T) model.Machine {
	t.Helper()
	var m model.Machine
	if err := json.Unmarshal([]byte(testMachineJSON), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDiskListOutput(t *testing.T) {
	m := testMachine(t)
	var b bytes.Buffer
	if err := writeDiskList(&b, m, ""); err != nil {
		t.Fatal(err)
	}
	if want := "NAME  CLAIM     ATTACHED\ndata  data-pvc  true\n"; b.String() != want {
		t.Fatalf("table changed:\n%q\nwant\n%q", b.String(), want)
	}
	b.Reset()
	if err := writeDiskList(&b, m, "json"); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(b.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0]["name"] != "data" || rows[0]["claimName"] != "data-pvc" || rows[0]["attached"] != true {
		t.Fatalf("json shape: %s %v", b.String(), err)
	}
	b.Reset()
	if err := writeDiskList(&b, model.Machine{}, "json"); err != nil || strings.TrimSpace(b.String()) != "[]" {
		t.Fatalf("empty list must be [], got %q %v", b.String(), err)
	}
	b.Reset()
	if err := writeDiskList(&b, m, "yaml"); err != nil || !strings.Contains(b.String(), "claimName: data-pvc") {
		t.Fatalf("yaml: %q %v", b.String(), err)
	}
}

func TestNICListOutput(t *testing.T) {
	m := testMachine(t)
	var b bytes.Buffer
	if err := writeNICList(&b, m, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.String(), "NAME  BRIDGE  MAC") || !strings.Contains(b.String(), "eth1  br1") {
		t.Fatalf("table: %q", b.String())
	}
	b.Reset()
	if err := writeNICList(&b, m, "json"); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(b.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0]["name"] != "eth1" || rows[0]["bridge"] != "br1" || rows[0]["mac"] == "" {
		t.Fatalf("json shape: %s %v", b.String(), err)
	}
}

func TestBackupListOutput(t *testing.T) {
	items := []model.MachineBackup{{Metadata: model.ObjectMeta{Name: "b1"}, Spec: model.MachineBackupSpec{MachineName: "web-1"}, Status: model.MachineBackupStatus{Phase: "Succeeded"}}}
	var b bytes.Buffer
	if err := writeBackups(&b, items, ""); err != nil {
		t.Fatal(err)
	}
	want := "NAME  MACHINE  NODE  PHASE      KIND   SIZE  CHANGED  QUIESCED  MESSAGE\nb1    web-1    -     Succeeded  local  -     -        -         -\n"
	if b.String() != want {
		t.Fatalf("table changed:\n%q\nwant\n%q", b.String(), want)
	}
	b.Reset()
	if err := writeBackups(&b, items, "json"); err != nil {
		t.Fatal(err)
	}
	var list struct {
		Kind  string `json:"kind"`
		Items []struct {
			Metadata struct{ Name string } `json:"metadata"`
		} `json:"items"`
	}
	if err := json.Unmarshal(b.Bytes(), &list); err != nil || list.Kind != "List" || len(list.Items) != 1 || list.Items[0].Metadata.Name != "b1" {
		t.Fatalf("json shape: %s %v", b.String(), err)
	}
	b.Reset()
	if err := writeBackups(&b, nil, "json"); err != nil || !strings.Contains(b.String(), `"items": []`) {
		t.Fatalf("empty items must be []: %q %v", b.String(), err)
	}
}

func TestVolumesYAML(t *testing.T) {
	var b bytes.Buffer
	if err := writeVolumes(&b, machineVolumes(testMachine(t)), "yaml"); err != nil || !strings.Contains(b.String(), "claimName: root-pvc") {
		t.Fatalf("%q %v", b.String(), err)
	}
	if err := writeVolumes(&b, nil, "xml"); err == nil {
		t.Fatal("unknown format must fail")
	}
}
