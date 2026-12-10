// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func TestLooksLikeWaitCondition(t *testing.T) {
	for _, s := range []string{"phase=Running", "ip", "ssh", "agent", "delete", "port=22", "ssh=2222"} {
		if !looksLikeWaitCondition(s) {
			t.Errorf("%q should read as a --for value", s)
		}
	}
	for _, s := range []string{"web-2", "default", ""} {
		if looksLikeWaitCondition(s) {
			t.Errorf("%q should not read as a --for value", s)
		}
	}
}

func TestNoIPHint(t *testing.T) {
	user := model.Machine{Status: model.MachineStatus{Phase: "Running"}}
	if h := noIPHint(user); !strings.Contains(h, "--guest-agent") {
		t.Errorf("a running NAT machine without the agent should be told to use it: %q", h)
	}
	withAgent := user
	withAgent.Spec.GuestAgent.Enabled = true
	if h := noIPHint(withAgent); strings.Contains(h, "--guest-agent") {
		t.Errorf("with the agent enabled the hint would be wrong: %q", h)
	}
	tap := user
	tap.Spec.Network.Mode = "tap"
	if h := noIPHint(tap); strings.Contains(h, "--guest-agent") {
		t.Errorf("a tap network gets its IP elsewhere: %q", h)
	}
	booting := model.Machine{}
	if h := noIPHint(booting); h != ", no guest IP yet" {
		t.Errorf("a machine with no phase is just not up yet: %q", h)
	}
}
