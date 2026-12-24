// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

func TestRequireMachineAction(t *testing.T) {
	var asked []string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		var sar model.SubjectAccessReview
		_ = json.NewDecoder(r.Body).Decode(&sar)
		asked = append(asked, sar.Spec.ResourceAttributes.Subresource)
		sar.Status.Allowed = sar.Spec.ResourceAttributes.Subresource == "resume"
		_ = json.NewEncoder(w).Encode(sar)
	}))
	defer srv.Close()
	kc, err := kube.New(srv.URL, "", "", false)
	if err != nil {
		t.Fatal(err)
	}

	if err := requireMachineAction(t.Context(), kc, "ns", "web", "stop"); err != nil || len(asked) != 0 {
		t.Fatalf("off by default: %v %v", err, asked)
	}
	t.Setenv("KAIRON_RBAC_ACTIONS", "true")
	if err := requireMachineAction(t.Context(), kc, "ns", "web", powerSubresources("Running")...); err != nil {
		t.Fatalf("resume grant should allow Running: %v", err)
	}
	if err := requireMachineAction(t.Context(), kc, "ns", "web", "stop"); err == nil || !strings.Contains(err.Error(), "machines/stop") {
		t.Fatalf("stop: %v", err)
	}
	status = http.StatusInternalServerError
	if err := requireMachineAction(t.Context(), kc, "ns", "web", "stop"); err == nil {
		t.Fatal("a failed review must refuse")
	}
}
