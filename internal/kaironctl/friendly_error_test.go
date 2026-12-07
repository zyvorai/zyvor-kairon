// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"errors"
	"fmt"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
)

func TestFriendlyError(t *testing.T) {
	ae := &kube.APIError{Method: "GET", Path: "/apis/x", StatusCode: 404,
		Body: `{"kind":"Status","message":"machines.kairon.zyvor.dev \"nomachine\" not found","code":404}`}
	got := friendlyError(fmt.Errorf("machine/nomachine: %w", ae))
	want := `machine/nomachine: machines.kairon.zyvor.dev "nomachine" not found (HTTP 404)`
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	raw := &kube.APIError{Method: "GET", Path: "/p", StatusCode: 502, Body: "bad gateway"}
	if got := friendlyError(raw); got != raw.Error() {
		t.Fatalf("non-JSON body must be untouched, got %q", got)
	}
	if got := friendlyError(errors.New("plain")); got != "plain" {
		t.Fatalf("got %q", got)
	}
}
