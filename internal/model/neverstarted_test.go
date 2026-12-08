// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import "testing"

func TestDisplayPhaseNeverStarted(t *testing.T) {
	for _, tc := range []struct {
		power, node, runtime, phase, want string
	}{
		{power: "Stopped", want: "Stopped"},
		{power: "Halted", want: "Stopped"},
		{power: PowerStateHibernated, want: "Stopped"},
		{power: "Stopped", phase: "Pending", want: "Stopped"},
		{power: "Halted", phase: "Stopped", want: "Stopped"},
		{power: "Paused", want: ""},
		{power: "Running", want: ""},
		{want: ""},
		{power: "Stopped", node: "n1", want: ""},
		{power: "Halted", node: "n1", phase: "Pending", want: "Pending"},
		{power: "Stopped", runtime: "r1", phase: "Pending", want: "Pending"},
		{power: "Halted", phase: "Halted", want: "Halted"},
	} {
		m := Machine{
			Spec:   MachineSpec{PowerState: tc.power, NodeName: tc.node},
			Status: MachineStatus{Phase: tc.phase, RuntimeID: tc.runtime},
		}
		if got := m.DisplayPhase(); got != tc.want {
			t.Errorf("%+v: DisplayPhase = %q", tc, got)
		}
		never := tc.node == "" && tc.runtime == "" && tc.want == "Stopped"
		if got := m.NeverStarted(); got != never {
			t.Errorf("%+v: NeverStarted = %v", tc, got)
		}
	}
}
