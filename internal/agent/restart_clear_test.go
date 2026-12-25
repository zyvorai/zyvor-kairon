// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// A merge patch keeps what it does not mention, so powering off has to send
// restart as an explicit null or the old admission survives to the next start.
func TestPoweringOffWithdrawsAdmissionOnTheAPIServer(t *testing.T) {
	for _, power := range []string{"Stopped", "Halted"} {
		m := pausedMachine(power)
		m.Status.Phase, m.Status.Restart = "Running", &model.RestartStatus{Admitted: true}
		var gotStatus model.MachineStatus
		base := fakeKubeForMachine(t, &m, &gotStatus)
		withdrawn := false
		ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/status") {
				body, _ := io.ReadAll(r.Body)
				withdrawn = withdrawn || strings.Contains(string(body), `"restart":null`)
				r.Body = io.NopCloser(strings.NewReader(string(body)))
			}
			base.Config.Handler.ServeHTTP(w, r)
		}))
		fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"uuid":"vm-1","status":"Running"}`)
		}))
		kc, _ := kube.New(ks.URL, "", "", false)
		kc.HTTP = ks.Client()
		fc := fluxvm.New(fs.URL, "")
		fc.HTTP = fs.Client()
		a := &Agent{NodeName: "worker-1", Kube: kc, Flux: fc, DefaultBackend: "qemu", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		if err := a.reconcileMachine(context.Background(), m); err != nil {
			t.Errorf("%s: %v", power, err)
		}
		if !withdrawn {
			t.Errorf("%s: status.restart was never cleared", power)
		}
		ks.Close()
		base.Close()
		fs.Close()
	}
}
