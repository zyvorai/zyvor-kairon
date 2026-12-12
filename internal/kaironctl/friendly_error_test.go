// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/kube"
)

func TestFriendlyError(t *testing.T) {
	ae := &kube.APIError{Method: "GET", Path: "/apis/x", StatusCode: 404,
		Body: `{"kind":"Status","message":"machines.kairon.zyvor.dev \"nomachine\" not found","code":404}`}
	got := friendlyError(fmt.Errorf("machine/nomachine: %w", ae))
	want := `machine/nomachine: machines.kairon.zyvor.dev "nomachine" not found (HTTP 404)`
	if !strings.HasPrefix(got, want+"\n  ") || !strings.Contains(got, "kaironctl get machines") {
		t.Fatalf("got %q, want %q followed by a next step", got, want)
	}
	raw := &kube.APIError{Method: "GET", Path: "/p", StatusCode: 502, Body: "bad gateway"}
	if got := friendlyError(raw); got != raw.Error() {
		t.Fatalf("non-JSON body must be untouched, got %q", got)
	}
	if got := friendlyError(errors.New("plain")); got != "plain" {
		t.Fatalf("got %q", got)
	}
}

func TestAPIErrorHint(t *testing.T) {
	for _, c := range []struct {
		code int
		msg  string
		want string
	}{
		{401, "Unauthorized", "kubeconfig"},
		{403, "forbidden", "not allowed"},
		{404, "not found", "kaironctl get machines"},
		{409, `machines "a" already exists`, "Pick another name"},
	} {
		if got := apiErrorHint(c.code, c.msg); !strings.Contains(got, c.want) {
			t.Errorf("%d %q: hint %q should mention %q", c.code, c.msg, got, c.want)
		}
	}
	if got := apiErrorHint(409, "the object has been modified"); got != "" {
		t.Errorf("a conflict that is not a duplicate has no canned hint, got %q", got)
	}
	if got := apiErrorHint(500, "boom"); got != "" {
		t.Errorf("got %q", got)
	}
}
