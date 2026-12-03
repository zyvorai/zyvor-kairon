// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/model"
)

// A physical function is never rebound to vfio-pci under VFs the host is
// using, whatever the allocation says.
func TestWholePFIsNotBoundUnderUsedVFs(t *testing.T) {
	const pf, vf = "0000:3b:00.0", "0000:3b:00.4"
	topo := func(vfAllocated bool) string {
		allocated := "false"
		if vfAllocated {
			allocated = "true"
		}
		return `{"devices":[{"bdf":"` + pf + `"},{"bdf":"` + vf + `","physfn":"` + pf + `","allocated":` + allocated + `}]}`
	}
	const noParents = `{"parents":[],"instances":[]}`
	for _, tc := range []struct {
		name, topology, mdev string
		failTopology         bool
		want                 string // in the error; "" binds
	}{
		{name: "idle VFs", topology: topo(false), mdev: noParents},
		{name: "no VFs", topology: `{"devices":[{"bdf":"` + pf + `"}]}`},
		{name: "VF in a VM", topology: topo(true), mdev: noParents, want: "virtual function " + vf + " is in use"},
		{name: "VF is a vGPU parent", topology: topo(false), mdev: `{"parents":[{"parent":"` + vf + `","pci":true}]}`, want: "vGPU parent"},
		{name: "topology unreadable", failTopology: true, want: "host topology"},
		{name: "mdev unreadable", topology: topo(false), mdev: "not JSON", want: "mdev"},
	} {
		var calls []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls = append(calls, r.Method+" "+r.URL.Path)
			switch r.URL.Path {
			case "/v1/host/topology":
				if tc.failTopology {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				_, _ = io.WriteString(w, tc.topology)
			case "/v1/runtime/capabilities":
				_, _ = io.WriteString(w, `{"host":{"mdev":true}}`)
			case "/v1/host/mdev":
				_, _ = io.WriteString(w, tc.mdev)
			default:
				_, _ = io.WriteString(w, `{}`)
			}
		}))
		a := &Agent{Flux: fluxvm.New(srv.URL, ""), VFIOAllowlist: map[string]struct{}{pf: {}}}
		m := model.Machine{Spec: model.MachineSpec{TopologyAllocation: &model.TopologyAllocation{
			Devices: []model.AllocatedDevice{{Name: "gpu", BDF: pf}},
		}}}
		_, err := a.topologyVFIODevices(context.Background(), m)
		srv.Close()
		bound := slices.Contains(calls, "POST /v1/host/pci/bind")
		if tc.want == "" {
			if err != nil || !bound {
				t.Errorf("%s: %v, calls %v", tc.name, err, calls)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) || bound {
			t.Errorf("%s: error %v, calls %v", tc.name, err, calls)
		}
	}
}
