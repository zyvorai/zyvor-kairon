// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// The first status write happens just after boot, when the VM holds little
// memory. Later samples must replace it without any other status change, at
// most once per refresh round.
func TestReconcileRefreshesStaleResourceUsage(t *testing.T) {
	for _, crdDropsSampleTime := range []bool{false, true} {
		machine := pausedMachine("Running")
		var patches []map[string]any
		ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
				_ = json.NewEncoder(w).Encode(model.MachineList{Items: []model.Machine{machine}})
			case r.Method == http.MethodPatch && r.URL.Path == "/apis/kairon.zyvor.dev/v1/namespaces/prod/machines/db/status":
				var p struct {
					Status json.RawMessage `json:"status"`
				}
				_ = json.NewDecoder(r.Body).Decode(&p)
				fields := map[string]any{}
				_ = json.Unmarshal(p.Status, &fields)
				patches = append(patches, fields)
				_ = json.Unmarshal(p.Status, &machine.Status)
				if crdDropsSampleTime && machine.Status.ResourceUsage != nil {
					machine.Status.ResourceUsage.SampleTime = ""
				}
			default:
				http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
			}
		}))
		memory := 7 << 20
		fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/vms/vm-1":
				_ = json.NewEncoder(w).Encode(fluxvm.Record{UUID: "vm-1", Status: "Running"})
			case "/v1/vms/vm-1/stats":
				_ = json.NewEncoder(w).Encode(map[string]any{"memory_usage_bytes": memory})
			default:
				http.Error(w, "not found", http.StatusNotFound)
			}
		}))
		kc, _ := kube.New(ks.URL, "", "", false)
		kc.HTTP = ks.Client()
		fc := fluxvm.New(fs.URL, "")
		fc.HTTP = fs.Client()
		// A round far longer than the test, so no boundary falls inside it.
		a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu", UsageRefreshInterval: 10000 * time.Hour, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		reconcile := func() {
			t.Helper()
			if err := a.Reconcile(context.Background()); err != nil {
				t.Fatal(err)
			}
		}

		reconcile() // first, meaningful write
		reconcile()
		if len(patches) != 1 || machine.Status.ResourceUsage.MemoryBytes != 7<<20 {
			t.Fatalf("dropped=%v: want only the first write within a round, got %d: %v", crdDropsSampleTime, len(patches), patches)
		}

		// A new round: the stored sample is old and so is the agent's record.
		machine.Status.ResourceUsage.SampleTime = "2000-01-01T00:00:00Z"
		a.usage.written = nil
		memory = 701 << 20
		time.Sleep(1100 * time.Millisecond) // sampleTime has one-second precision
		reconcile()
		reconcile()
		if len(patches) != 2 {
			t.Fatalf("dropped=%v: want exactly one refresh, got %d writes: %v", crdDropsSampleTime, len(patches), patches)
		}
		if len(patches[1]) != 1 || patches[1]["resourceUsage"] == nil {
			t.Fatalf("a refresh must write resourceUsage only, got %v", patches[1])
		}
		got := patches[1]["resourceUsage"].(map[string]any)
		if got["memoryBytes"] != float64(701<<20) || got["sampleTime"] == nil {
			t.Fatalf("refresh = %v", got)
		}

		// Disabled: nothing is written for usage alone.
		a.UsageRefreshInterval = 0
		machine.Status.ResourceUsage.SampleTime = "2000-01-01T00:00:00Z"
		reconcile()
		if len(patches) != 2 {
			t.Fatalf("disabled refresh still wrote: %v", patches[2:])
		}
		ks.Close()
		fs.Close()
	}
}

func TestValidateUsageRefreshInterval(t *testing.T) {
	for d, ok := range map[time.Duration]bool{0: true, 10 * time.Second: true, DefaultUsageRefreshInterval: true, 2 * time.Minute: true, -time.Second: false, time.Second: false, 5 * time.Minute: false} {
		if err := ValidateUsageRefreshInterval(d); (err == nil) != ok {
			t.Errorf("%s: err = %v", d, err)
		}
	}
	if 2*time.Minute >= model.UsageMaxAge {
		t.Error("the longest refresh interval must stay below UsageMaxAge")
	}
}
