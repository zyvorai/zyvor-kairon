// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func TestCreateMachineImageChoices(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	store := t.TempDir()
	if err := os.MkdirAll(filepath.Join(store, "names"), 0o750); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		body     string
		wantCode int
		want     model.ImageSpec
	}{
		{"path", `{"name":"a","image":"/i.qcow2"}`, http.StatusCreated, model.ImageSpec{Path: "/i.qcow2"}},
		{"machine image", `{"name":"b","imageRef":"ubuntu-24-04"}`, http.StatusCreated, model.ImageSpec{ImageRef: "ubuntu-24-04"}},
		{"catalog", `{"name":"c","catalogName":"alpine-3.20"}`, http.StatusCreated, model.ImageSpec{CatalogName: "alpine-3.20"}},
		{"uploaded", `{"name":"d","uploadedImage":"debian-12"}`, http.StatusCreated,
			model.ImageSpec{Digest: digest, Source: &model.ImageSource{HTTPURL: "https://ui/images/sha256/aa", Format: "qcow2", InsecureSkipTLSVerify: true}}},
		{"digest without oci", `{"name":"k","image":"/i.qcow2","digest":"` + digest + `"}`, http.StatusBadRequest, model.ImageSpec{}},
		{"oci without an administrator", `{"name":"l","ociImage":"quay.io/a/b:1","digest":"` + digest + `"}`, http.StatusForbidden, model.ImageSpec{}},
		{"none", `{"name":"e"}`, http.StatusBadRequest, model.ImageSpec{}},
		{"two", `{"name":"f","image":"/i.qcow2","catalogName":"alpine"}`, http.StatusBadRequest, model.ImageSpec{}},
		{"catalog name that is a path", `{"name":"g","catalogName":"/etc/shadow"}`, http.StatusBadRequest, model.ImageSpec{}},
		{"catalog name that climbs", `{"name":"h","catalogName":"../x"}`, http.StatusBadRequest, model.ImageSpec{}},
		{"unknown upload", `{"name":"i","uploadedImage":"nope"}`, http.StatusNotFound, model.ImageSpec{}},
		{"upload name that climbs", `{"name":"j","uploadedImage":"../names/debian-12"}`, http.StatusBadRequest, model.ImageSpec{}},
	}
	entry, err := json.Marshal(UploadedImage{Name: "debian-12", Digest: digest, Format: "qcow2", URL: "https://ui/images/sha256/aa", InsecureSkipTLSVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "names", "debian-12.json"), entry, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fk := newFakeKube()
			s := newTestServer(t, fk, "tok")
			s.ImageStoreDir = store
			rr := doJSON(t, s.Handler(), http.MethodPost, "/api/v1/machines", "tok", json.RawMessage(tc.body))
			if rr.Code != tc.wantCode {
				t.Fatalf("code = %d, want %d: %s", rr.Code, tc.wantCode, rr.Body.String())
			}
			if tc.wantCode != http.StatusCreated {
				if len(fk.machines) != 0 {
					t.Fatalf("a refused request created a Machine: %+v", fk.machines)
				}
				return
			}
			var m model.Machine
			if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil {
				t.Fatal(err)
			}
			got, _ := json.Marshal(m.Spec.Image)
			want, _ := json.Marshal(tc.want)
			if string(got) != string(want) {
				t.Fatalf("spec.image = %s, want %s", got, want)
			}
		})
	}
}

func TestListMachineImagesLeavesOutTheSource(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/kairon.zyvor.dev/v1/machineimages" {
			http.Error(w, "unexpected", http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(model.MachineImageList{Items: []model.MachineImage{{
			Metadata: model.ObjectMeta{Name: "ubuntu-24-04"},
			Spec: model.MachineImageSpec{DisplayName: "Ubuntu", Source: model.ImageSource{HTTPURL: "https://images.example/x?token=secret"},
				Defaults: model.MachineImageDefaults{CPU: "4"}},
		}}})
	}))
	defer api.Close()
	s := newTestServerFor(t, api.URL, "tok")
	rr := doJSON(t, s.Handler(), http.MethodGet, "/api/v1/machine-images", "tok", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d: %s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if strings.Contains(body, "secret") || !strings.Contains(body, `"name":"ubuntu-24-04"`) || !strings.Contains(body, `"kind":"disk"`) || !strings.Contains(body, `"cpu":"4"`) {
		t.Fatalf("unexpected body: %s", body)
	}
	if rr := doJSON(t, s.Handler(), http.MethodGet, "/api/v1/machine-images", "", nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated code = %d", rr.Code)
	}
}

func TestCreateImageSpecFromOCI(t *testing.T) {
	s := &Server{}
	digest := "sha256:" + strings.Repeat("a", 64)
	got, _, err := s.createImageSpec(createMachineRequest{OCIImage: "quay.io/a/b:1", Digest: digest})
	if err != nil || got.Digest != digest || got.Source == nil || got.Source.OCI != "quay.io/a/b:1" || got.Path != "" {
		t.Fatalf("spec = %+v, err = %v", got, err)
	}
	for _, bad := range []createMachineRequest{
		{OCIImage: "quay.io/a/b:1"},
		{OCIImage: "quay.io/a/b@sha256:" + strings.Repeat("b", 64), Digest: digest},
		{OCIImage: "quay.io/a/b:1", Digest: digest, Image: "/i.qcow2"},
	} {
		if _, code, err := s.createImageSpec(bad); err == nil || code != http.StatusBadRequest {
			t.Fatalf("%+v: code = %d, err = %v", bad, code, err)
		}
	}
}
