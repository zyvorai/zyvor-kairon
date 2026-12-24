// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func TestParseContainerMountAllowlist(t *testing.T) {
	got, err := ParseContainerMountAllowlist(" team-a=/srv/a, team-b=/srv/b ,*=/srv/shared,team-b=/srv/a,")
	if err != nil {
		t.Fatal(err)
	}
	if len(got["team-a"]) != 1 || len(got["team-b"]) != 2 || len(got["*"]) != 1 {
		t.Fatalf("unexpected list %+v", got)
	}
	for _, bad := range []string{"/srv/a", "=/srv/a", "a=srv", "a=/", "a=/srv/", "a=/srv/../x", "a=/srv,b=/srv/b", "a=/srv/a/x,a=/srv/a"} {
		if _, err := ParseContainerMountAllowlist(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
	if got, err := ParseContainerMountAllowlist(""); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
}

func TestCheckContainerMounts(t *testing.T) {
	allow := ContainerMountAllowlist{"team-a": {"/srv/a"}, "*": {"/srv/shared"}}
	machine := func(ns, trust string, sources ...string) model.Machine {
		o := &model.OCISpec{Image: "alpine:3.22", Runtime: "container", Trust: trust}
		for i, s := range sources {
			o.Mounts = append(o.Mounts, model.ContainerMount{Source: s, Target: "/m" + string(rune('a'+i))})
		}
		return model.Machine{Metadata: model.ObjectMeta{Name: "m", Namespace: ns}, Spec: model.MachineSpec{Sandbox: &model.SandboxSpec{OCI: o}}}
	}
	for _, tc := range []struct {
		name  string
		allow ContainerMountAllowlist
		m     model.Machine
		want  string
	}{
		{"no mounts need no list", nil, machine("team-a", "dev"), ""},
		{"own and shared", allow, machine("team-a", "dev", "/srv/a", "/srv/shared"), ""},
		{"nothing listed", nil, machine("team-a", "dev", "/srv/a"), "does not allow"},
		{"another namespace's path", allow, machine("team-b", "dev", "/srv/a"), "does not allow"},
		{"a sub-path", allow, machine("team-a", "dev", "/srv/a/sub"), "does not allow"},
		{"one of two refused", allow, machine("team-a", "dev", "/srv/a", "/etc"), "does not allow"},
		{"untrusted, webhook off", allow, machine("team-a", "untrusted", "/srv/a"), "dev or trusted only"},
	} {
		a := &Agent{NodeName: "n1", ContainerMounts: tc.allow}
		err := a.checkContainerMounts(tc.m)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: err=%v want %q", tc.name, err, tc.want)
		}
	}
}
