// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func TestCreateMachineTelecomFields(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantCode int
		wantErr  string
		check    func(t *testing.T, m model.Machine)
	}{
		{
			name:     "default unchanged",
			body:     `{"name":"a","image":"/i.qcow2"}`,
			wantCode: http.StatusCreated,
			check: func(t *testing.T, m model.Machine) {
				if m.Spec.Topology != nil || len(m.Spec.Devices) != 0 || m.Spec.Resources.Hugepages || m.Spec.Resources.CPUPinning {
					t.Fatalf("advanced fields leaked into default spec: %+v", m.Spec)
				}
			},
		},
		{
			name:     "valid topology and devices",
			body:     `{"name":"b","image":"/i.qcow2","topology":{"policy":"single-numa-node","hugepageSize":"1Gi"},"hugepages":true,"cpuPinning":true,"devices":[{"name":"nic","class":"nic","count":2,"vendor":"mellanox","virtualFunction":true,"alignment":["sameNuma"]},{"name":"nic-2","class":"nic"}]}`,
			wantCode: http.StatusCreated,
			check: func(t *testing.T, m model.Machine) {
				sp := m.Spec
				if sp.Topology == nil || sp.Topology.Policy != "single-numa-node" || sp.Topology.HugepageSize != "1Gi" {
					t.Fatalf("topology not mapped: %+v", sp.Topology)
				}
				if !sp.Resources.Hugepages || !sp.Resources.CPUPinning {
					t.Fatalf("resources not mapped: %+v", sp.Resources)
				}
				if len(sp.Devices) != 2 || sp.Devices[0].Count != 2 || !sp.Devices[0].VirtualFunction || !sp.Devices[0].Aligned(model.AlignSameNUMA) {
					t.Fatalf("devices not mapped: %+v", sp.Devices)
				}
			},
		},
		{name: "policy needs pinning", body: `{"name":"c","image":"/i","topology":{"policy":"restricted"}}`, wantCode: 400, wantErr: "cpuPinning"},
		{name: "hugepage size needs hugepages", body: `{"name":"c","image":"/i","topology":{"hugepageSize":"2Mi"}}`, wantCode: 400, wantErr: "hugepages"},
		{name: "bad policy", body: `{"name":"c","image":"/i","topology":{"policy":"bogus"}}`, wantCode: 400, wantErr: "policy"},
		{name: "bad device class", body: `{"name":"c","image":"/i","devices":[{"name":"x","class":"fpga"}]}`, wantCode: 400, wantErr: "class"},
		{name: "duplicate device name", body: `{"name":"c","image":"/i","devices":[{"name":"x","class":"nic"},{"name":"x","class":"nic"}]}`, wantCode: 400, wantErr: "used twice"},
		{name: "devices need qemu", body: `{"name":"c","image":"/i","backend":"firecracker","devices":[{"name":"x","class":"nic"}]}`, wantCode: 400, wantErr: "qemu"},
		{name: "unreadable cpu", body: `{"name":"c","image":"/i","cpu":"abc"}`, wantCode: 400, wantErr: "invalid cpu quantity"},
		{name: "negative memory", body: `{"name":"c","image":"/i","memory":"-1Gi"}`, wantCode: 400, wantErr: "invalid memory quantity"},
		{name: "unknown field rejected", body: `{"name":"c","image":"/i","bogus":true}`, wantCode: 400, wantErr: "invalid request body"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t, newFakeKube(), "")
			req := httptest.NewRequest(http.MethodPost, "/api/v1/machines", strings.NewReader(tc.body))
			rr := httptest.NewRecorder()
			s.Handler().ServeHTTP(rr, req)
			if rr.Code != tc.wantCode {
				t.Fatalf("want %d, got %d: %s", tc.wantCode, rr.Code, rr.Body.String())
			}
			if tc.wantErr != "" && !strings.Contains(rr.Body.String(), tc.wantErr) {
				t.Fatalf("want error containing %q, got %s", tc.wantErr, rr.Body.String())
			}
			if tc.check != nil {
				var m model.Machine
				if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil {
					t.Fatal(err)
				}
				tc.check(t, m)
			}
		})
	}
}
