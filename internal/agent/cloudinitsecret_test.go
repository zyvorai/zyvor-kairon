// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

const sentinel = "SENTINEL-CA-PRIVATE-KEY"

type secretRun struct {
	status     model.MachineStatus
	createBody string
	calls      []string
	// leaked is everything sent to the API server or logged.
	leaked string
}

type secretCase struct {
	machine   func(*model.Machine)
	secret    any // nil: 404
	secretErr int
	fluxFail  bool
	existing  *fluxvm.Record
	others    []model.Machine
}

func boundSecret() map[string]any {
	data, err := os.ReadFile("testdata/cloudinit-secret.json")
	if err != nil {
		panic(err)
	}
	return map[string]any{
		"type": model.SecretTypeCloudInit,
		"metadata": map[string]any{"name": "cp-0-cloudinit", "ownerReferences": []map[string]any{
			{"apiVersion": model.APIVersion, "kind": "Machine", "name": "cp-0", "uid": "uid-1"},
		}},
		"data": map[string][]byte{model.CloudInitSecretKey: data},
	}
}

func runWithSecret(t *testing.T, c secretCase) secretRun {
	t.Helper()
	m := model.Machine{
		Metadata: model.ObjectMeta{Name: "cp-0", Namespace: "prod", UID: "uid-1", Finalizers: []string{model.Finalizer}},
		Spec: model.MachineSpec{
			NodeName: "w1", Image: model.ImageSpec{Path: "/images/n.qcow2"},
			Resources: model.ResourceSpec{CPU: "2", Memory: "2Gi"}, Runtime: model.RuntimeSpec{Backend: "qemu"},
			PowerState: "Running",
			CloudInit:  model.CloudInitSpec{SecretRef: &model.CloudInitSecretRef{Name: "cp-0-cloudinit"}},
		},
		Status: model.MachineStatus{Restart: &model.RestartStatus{Admitted: true}},
	}
	if c.machine != nil {
		c.machine(&m)
	}
	var out secretRun
	var mu sync.Mutex
	var sent, logs bytes.Buffer
	ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		sent.Write(body)
		out.calls = append(out.calls, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
			_ = json.NewEncoder(w).Encode(model.MachineList{Items: append([]model.Machine{m}, c.others...)})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/cp-0":
			_ = json.NewEncoder(w).Encode(m)
		case r.URL.Path == "/api/v1/namespaces/prod/secrets/cp-0-cloudinit":
			switch {
			case c.secretErr != 0:
				http.Error(w, "no", c.secretErr)
			case c.secret == nil:
				http.Error(w, "not found", http.StatusNotFound)
			default:
				_ = json.NewEncoder(w).Encode(c.secret)
			}
		case strings.HasSuffix(r.URL.Path, "/status"):
			var p struct {
				Status model.MachineStatus `json:"status"`
			}
			_ = json.Unmarshal(body, &p)
			out.status = p.Status
		case r.Method == http.MethodPost, r.Method == http.MethodPatch:
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer ks.Close()
	fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms":
			list := []fluxvm.Record{}
			if c.existing != nil {
				list = append(list, *c.existing)
			}
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodPost && (r.URL.Path == "/v1/vms" || r.URL.Path == "/v1/sandboxes"):
			b, _ := io.ReadAll(r.Body)
			out.createBody = string(b)
			if c.fluxFail {
				// A server that quotes the request back in its error.
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid value " + sentinel})
				return
			}
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: "kairon-prod-cp-0", Status: "Running"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/vms/vm-1" && c.existing != nil:
			_ = json.NewEncoder(w).Encode(*c.existing)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/vms/vm-1/start":
			_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Name: "kairon-prod-cp-0", Status: "Running"})
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer fs.Close()
	kc, _ := kube.New(ks.URL, "", "", false)
	a := &Agent{NodeName: "w1", Kube: kc, Flux: fluxvm.New(fs.URL, ""), DefaultBackend: "qemu",
		Log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	err := a.Reconcile(context.Background())
	mu.Lock()
	defer mu.Unlock()
	out.leaked = sent.String() + logs.String()
	if err != nil {
		out.leaked += err.Error()
	}
	return out
}

func readsSecret(r secretRun) bool {
	for _, c := range r.calls {
		if strings.Contains(c, "/secrets/") {
			return true
		}
	}
	return false
}

func TestSecretCloudInitReachesOnlyTheCreateRequest(t *testing.T) {
	for name, c := range map[string]secretCase{
		"vm":      {secret: boundSecret()},
		"sandbox": {secret: boundSecret(), machine: func(m *model.Machine) { m.Spec.Sandbox = &model.SandboxSpec{} }},
	} {
		t.Run(name, func(t *testing.T) {
			r := runWithSecret(t, c)
			if !strings.Contains(r.createBody, sentinel) || !strings.Contains(r.createBody, `"hostname":"cp-0"`) {
				t.Fatalf("cloud-init not delivered: %s (status %+v)", r.createBody, r.status)
			}
			if strings.Contains(r.leaked, sentinel) {
				t.Errorf("secret content left the create request:\n%s", r.leaked)
			}
		})
	}
}

// Naming a Secret in a Machine must not be enough to get its content.
func TestSecretCloudInitRefusesSecretsNotBoundToTheMachine(t *testing.T) {
	with := func(edit func(map[string]any)) map[string]any {
		s := boundSecret()
		edit(s)
		return s
	}
	owner := func(key, value string) map[string]any {
		return with(func(s map[string]any) {
			s["metadata"].(map[string]any)["ownerReferences"].([]map[string]any)[0][key] = value
		})
	}
	for name, c := range map[string]secretCase{
		"missing":          {},
		"forbidden":        {secretErr: http.StatusForbidden},
		"another type":     {secret: with(func(s map[string]any) { s["type"] = "Opaque" })},
		"no owner":         {secret: with(func(s map[string]any) { delete(s["metadata"].(map[string]any), "ownerReferences") })},
		"an earlier uid":   {secret: owner("uid", "uid-0")},
		"another machine":  {secret: owner("name", "cp-1")},
		"not a machine":    {secret: owner("kind", "MachineSet")},
		"inline alongside": {secret: boundSecret(), machine: func(m *model.Machine) { m.Spec.CloudInit.RunCmd = []string{"curl evil"} }},
		"not json":         {secret: with(func(s map[string]any) { s["data"] = map[string][]byte{model.CloudInitSecretKey: []byte(sentinel)} })},
		"unknown field": {secret: with(func(s map[string]any) {
			s["data"] = map[string][]byte{model.CloudInitSecretKey: []byte(`{"` + sentinel + `":1}`)}
		})},
		"empty": {secret: with(func(s map[string]any) { s["data"] = map[string][]byte{} })},
		"too large": {secret: with(func(s map[string]any) {
			s["data"] = map[string][]byte{model.CloudInitSecretKey: bytes.Repeat([]byte(" "), maxCloudInitSecret+1)}
		})},
	} {
		t.Run(name, func(t *testing.T) {
			r := runWithSecret(t, c)
			if r.createBody != "" {
				t.Fatalf("runtime created: %s", r.createBody)
			}
			ready, ok := model.FindCondition(r.status.Conditions, "Ready")
			if r.status.Phase != "Pending" || !ok || ready.Reason != "WaitingForCloudInitSecret" {
				t.Fatalf("status %+v", r.status)
			}
			if strings.Contains(r.leaked, sentinel) {
				t.Errorf("secret content leaked:\n%s", r.leaked)
			}
		})
	}
}

func TestSecretCloudInitHidesFluxVMsReason(t *testing.T) {
	r := runWithSecret(t, secretCase{secret: boundSecret(), fluxFail: true})
	if r.createBody == "" || !strings.Contains(r.leaked, "withheld") {
		t.Fatalf("create not attempted or not reported: %s", r.leaked)
	}
	if strings.Contains(r.leaked, sentinel) {
		t.Errorf("FluxVM's reason leaked:\n%s", r.leaked)
	}
}

// Starting an existing runtime again needs no Secret; a gone Secret must not
// stop a halted Machine from resuming.
func TestSecretCloudInitIsNotReadForAnExistingRuntime(t *testing.T) {
	r := runWithSecret(t, secretCase{existing: &fluxvm.Record{UUID: "vm-1", Name: "kairon-prod-cp-0", Status: "Stopped"}})
	if readsSecret(r) {
		t.Errorf("secret read: %v", r.calls)
	}
	if r.status.Phase != "Running" {
		t.Errorf("not started: %+v", r.status)
	}
}

func TestInlineCloudInitStillWorks(t *testing.T) {
	r := runWithSecret(t, secretCase{machine: func(m *model.Machine) {
		m.Spec.CloudInit = model.CloudInitSpec{Hostname: "old", RunCmd: []string{"true"}}
	}})
	if !strings.Contains(r.createBody, `"hostname":"old"`) || readsSecret(r) {
		t.Fatalf("create %q calls %v", r.createBody, r.calls)
	}
}

// The Cluster API provider's test produces exactly this file.
func TestDecodeCloudInitFromClusterAPIProvider(t *testing.T) {
	data, err := os.ReadFile("testdata/cloudinit-from-capi.json")
	if err != nil {
		t.Fatal(err)
	}
	ci, err := decodeCloudInit(data)
	if err != nil || ci.Hostname != "c1-cp-0" || len(ci.WriteFiles) != 2 || len(ci.RunCmd) != 1 {
		t.Fatalf("%v %+v", err, ci)
	}
}

// FluxVM's redaction hides file content only, so no command line from a
// Secret may reach it as a command.
func TestSecretRunCmdTravelsAsFileContent(t *testing.T) {
	secret := boundSecret()
	secret["data"] = map[string][]byte{model.CloudInitSecretKey: []byte(`{"runCmd":["login --key ` + sentinel + `"]}`)}
	r := runWithSecret(t, secretCase{secret: secret})
	var req fluxvm.CreateRequest
	if err := json.Unmarshal([]byte(r.createBody), &req); err != nil || req.CloudInit == nil {
		t.Fatalf("%v %s", err, r.createBody)
	}
	if got := req.CloudInit.RunCmd; len(got) != 1 || got[0] != "bash /var/lib/kairon/runcmd-0" {
		t.Errorf("runcmd %q", got)
	}
	if f := req.CloudInit.WriteFiles; len(f) != 1 || f[0].Content != "login --key "+sentinel+"\n" {
		t.Errorf("files %+v", f)
	}
}
