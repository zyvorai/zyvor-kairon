// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

const vm1Path = "/apis/kairon.zyvor.dev/v1/namespaces/default/machines/vm1"

func freezeMachine(agent bool) model.Machine {
	return model.Machine{
		Metadata: model.ObjectMeta{Name: "vm1", Namespace: "default", ResourceVersion: "3"},
		Spec:     model.MachineSpec{GuestAgent: model.GuestAgentSpec{Enabled: agent}},
		Status:   model.MachineStatus{Phase: "Running", RuntimeID: "rt-1", NodeName: "worker-1"},
	}
}

func TestFsFreezeRequestsAGuestFreezeNotAProcessSuspend(t *testing.T) {
	fk := newFakeKube()
	fk.machines["vm1"] = freezeMachine(true)
	s, token := newAdminServer(t, fk)
	if rr := doJSON(t, s.Handler(), http.MethodPost, "/api/v1/machines/default/vm1/fsfreeze", token, map[string]any{}); rr.Code != http.StatusNoContent {
		t.Fatalf("freeze: %d %s", rr.Code, rr.Body.String())
	}
	if rr := doJSON(t, s.Handler(), http.MethodPost, "/api/v1/machines/default/vm1/fsthaw", token, map[string]any{}); rr.Code != http.StatusNoContent {
		t.Fatalf("thaw: %d %s", rr.Code, rr.Body.String())
	}
	p := fk.patches[vm1Path]
	if len(p) != 2 || !strings.Contains(p[0], `"`+model.AnnotationFsFreezeUntil+`":"2`) || !strings.Contains(p[1], `"`+model.AnnotationFsFreezeUntil+`":null`) {
		t.Fatalf("patches %v", p)
	}
}

func TestFsFreezeRefusals(t *testing.T) {
	fk := newFakeKube()
	fk.machines["vm1"] = freezeMachine(false)
	s, token := newAdminServer(t, fk)
	rr := doJSON(t, s.Handler(), http.MethodPost, "/api/v1/machines/default/vm1/fsfreeze", token, map[string]any{})
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "guest agent") {
		t.Fatalf("no agent: %d %s", rr.Code, rr.Body.String())
	}
	if rr := doJSON(t, s.Handler(), http.MethodPost, "/api/v1/machines/default/vm1/fsfreeze", token, map[string]any{"timeoutSeconds": 90000}); rr.Code != http.StatusBadRequest {
		t.Fatalf("long timeout: %d", rr.Code)
	}
	// Not an admin identity (no session user).
	h := newTestServer(t, fk, "").Handler()
	for _, route := range []string{"fsfreeze", "fsthaw"} {
		if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/vm1/"+route, "", map[string]any{}); rr.Code != http.StatusForbidden {
			t.Fatalf("%s without admin: %d", route, rr.Code)
		}
	}
	if len(fk.patches[vm1Path]) != 0 {
		t.Fatalf("patches %v", fk.patches[vm1Path])
	}
}

func TestMachineForwardsAddAndRemove(t *testing.T) {
	fk := newFakeKube()
	m := freezeMachine(false)
	m.Spec.Network.Forwards = []model.PortForward{{HostPort: 2222, GuestPort: 22}}
	m.Status.AppliedForwardsRecorded = true
	fk.machines["vm1"] = m
	s := newTestServer(t, fk, "")
	post := func(body map[string]any) (int, string) {
		rr := doJSON(t, s.Handler(), http.MethodPost, "/api/v1/machines/default/vm1/forwards", "", body)
		return rr.Code, rr.Body.String()
	}
	for name, tc := range map[string]struct {
		body map[string]any
		code int
	}{
		"privileged port": {map[string]any{"action": "add", "hostPort": 80, "guestPort": 80}, http.StatusBadRequest},
		"taken host port": {map[string]any{"action": "add", "hostPort": 2222, "guestPort": 80}, http.StatusConflict},
		"bad protocol":    {map[string]any{"action": "add", "hostPort": 8080, "guestPort": 80, "protocol": "sctp"}, http.StatusBadRequest},
		"no such forward": {map[string]any{"action": "remove", "hostPort": 9999, "guestPort": 22}, http.StatusConflict},
	} {
		if code, body := post(tc.body); code != tc.code {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if len(fk.patches[vm1Path]) != 0 {
		t.Fatalf("refused requests patched: %v", fk.patches[vm1Path])
	}
	if code, body := post(map[string]any{"action": "add", "hostPort": 8080, "guestPort": 80}); code != http.StatusNoContent {
		t.Fatalf("add: %d %s", code, body)
	}
	if p := fk.patches[vm1Path]; len(p) != 1 || !strings.Contains(p[0], "8080") || !strings.Contains(p[0], "2222") || !strings.Contains(p[0], `"resourceVersion":"3"`) {
		t.Fatalf("patches %v", p)
	}
}

func TestMachineForwardsRefusesTapAndUnrecordedRemove(t *testing.T) {
	fk := newFakeKube()
	m := freezeMachine(false)
	m.Spec.Network.Mode = "tap"
	fk.machines["vm1"] = m
	h := newTestServer(t, fk, "").Handler()
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/vm1/forwards", "", map[string]any{"action": "add", "hostPort": 8080, "guestPort": 80}); rr.Code != http.StatusConflict {
		t.Fatalf("tap: %d %s", rr.Code, rr.Body.String())
	}
	m.Spec.Network = model.NetworkSpec{Forwards: []model.PortForward{{HostPort: 2222, GuestPort: 22}}}
	fk.machines["vm1"] = m
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/vm1/forwards", "", map[string]any{"action": "remove", "hostPort": 2222, "guestPort": 22}); rr.Code != http.StatusConflict {
		t.Fatalf("unrecorded remove: %d %s", rr.Code, rr.Body.String())
	}
}

func TestHibernateRefusedUpFrontForHotPluggedMachines(t *testing.T) {
	fk := newFakeKube()
	m := freezeMachine(false)
	m.Status.Conditions = []model.Condition{{Type: model.ConditionHibernationSupported, Status: "False", Reason: model.ReasonHotPlugged, Message: "CPUs were hot-added"}}
	fk.machines["vm1"] = m
	h := newTestServer(t, fk, "").Handler()
	rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/vm1/hibernate", "", map[string]any{})
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "hot-added") || len(fk.patches[vm1Path]) != 0 {
		t.Fatalf("%d %s %v", rr.Code, rr.Body.String(), fk.patches[vm1Path])
	}
	m.Status.Conditions = nil
	fk.machines["vm1"] = m
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/machines/default/vm1/hibernate", "", map[string]any{}); rr.Code != http.StatusNoContent {
		t.Fatalf("supported: %d %s", rr.Code, rr.Body.String())
	}
}
