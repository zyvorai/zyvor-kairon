// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package fluxvm

import (
	"strings"
	"testing"
)

func TestStatusErrorShowsFluxVMsReasonNotItsJSON(t *testing.T) {
	e := &StatusError{Method: "POST", Path: "/v1/vms?unique_name=true", StatusCode: 400,
		Body: `{"error":"backend firecracker needs a guest kernel and none is configured: set firecracker_kernel","code":"BAD_REQUEST"}`}
	got := e.Error()
	want := "fluxvm POST /v1/vms?unique_name=true: HTTP 400: backend firecracker needs a guest kernel and none is configured: set firecracker_kernel"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if strings.Contains(got, "BAD_REQUEST") || strings.Contains(got, `{"error"`) {
		t.Fatalf("the JSON envelope leaked: %q", got)
	}
}

func TestStatusErrorKeepsABodyThatIsNotJSONAndHandlesAnEmptyOne(t *testing.T) {
	plain := &StatusError{Method: "GET", Path: "/v1/vms/x", StatusCode: 502, Body: "bad gateway\n"}
	if got := plain.Error(); got != "fluxvm GET /v1/vms/x: HTTP 502: bad gateway" {
		t.Fatalf("got %q", got)
	}
	empty := &StatusError{Method: "GET", Path: "/v1/vms/x", StatusCode: 504}
	if got := empty.Error(); got != "fluxvm GET /v1/vms/x: HTTP 504" {
		t.Fatalf("got %q", got)
	}
	if got := empty.Reason(); got != "HTTP 504" {
		t.Fatalf("got %q", got)
	}
}

func TestBodyReason(t *testing.T) {
	for in, want := range map[string]string{
		`{"error":"no such VM","code":"NOT_FOUND"}`: "no such VM",
		`{"code":"X"}`:    `{"code":"X"}`,
		"  plain text \n": "plain text",
		"":                "",
	} {
		if got := bodyReason(in); got != want {
			t.Errorf("bodyReason(%q) = %q, want %q", in, got, want)
		}
	}
}
