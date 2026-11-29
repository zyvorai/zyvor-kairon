// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// A Machine that never recorded a runtime ID (its create failed, or the status
// write was lost) must not leave its FluxVM record behind.
func TestDeleteRuntimesFindsTheRecordByName(t *testing.T) {
	for _, tc := range []struct {
		name        string
		annotations map[string]string
		lookup      string
		status      int
		others      []model.Machine
		deleted     []string
		wantErr     bool
	}{
		{name: "found", lookup: `[{"id":"vm-1","name":"kairon-default-web","status":"failed"}]`, deleted: []string{"/v1/vms/vm-1"}},
		{name: "fork child", annotations: map[string]string{model.AnnotationForkFrom: "src"}, lookup: `[{"id":"vm-2","name":"kairon-default-web-1"}]`, deleted: []string{"/v1/vms/vm-2"}},
		// Machine web-1's runtime has the same name as web's fork child.
		{name: "name shared with another Machine", annotations: map[string]string{model.AnnotationForkFrom: "src"}, lookup: `[{"id":"vm-4","name":"kairon-default-web-1"}]`,
			others: []model.Machine{{Metadata: model.ObjectMeta{Name: "web-1", Namespace: "default"}}}},
		{name: "recorded by another Machine", lookup: `[{"id":"vm-5","name":"kairon-default-web"}]`,
			others: []model.Machine{{Metadata: model.ObjectMeta{Name: "x", Namespace: "other"}, Status: model.MachineStatus{RuntimeID: "vm-5"}}}},
		{name: "another name", lookup: `[{"id":"vm-3","name":"kairon-default-website"}]`},
		{name: "no record", lookup: `[]`},
		{name: "FluxVM unavailable", status: http.StatusServiceUnavailable, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deleted []string
			fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodDelete:
					deleted = append(deleted, r.URL.Path)
				case tc.status != 0:
					w.WriteHeader(tc.status)
				default:
					_, _ = w.Write([]byte(tc.lookup))
				}
			}))
			defer fs.Close()
			fc := fluxvm.New(fs.URL, "")
			fc.HTTP = fs.Client()
			self := model.Machine{Metadata: model.ObjectMeta{Name: "web", Namespace: "default", Annotations: tc.annotations}}
			ks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"items": append([]model.Machine{self}, tc.others...)})
			}))
			defer ks.Close()
			kc, _ := kube.New(ks.URL, "", "", false)
			kc.HTTP = ks.Client()
			a := &Agent{Flux: fc, Kube: kc}
			err := a.deleteRuntimes(context.Background(), self)
			if (err != nil) != tc.wantErr || !slices.Equal(deleted, tc.deleted) {
				t.Fatalf("err = %v, deleted = %q, want %q", err, deleted, tc.deleted)
			}
		})
	}
}
