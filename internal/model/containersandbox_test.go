// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"strings"
	"testing"
)

func ociSpec(mut func(*MachineSpec)) MachineSpec {
	s := MachineSpec{Sandbox: &SandboxSpec{OCI: &OCISpec{Image: "alpine:3.22"}}}
	if mut != nil {
		mut(&s)
	}
	return s
}

func TestValidateSandboxOCI(t *testing.T) {
	for _, tc := range []struct {
		name string
		spec MachineSpec
		ok   bool
	}{
		{"not a container sandbox", MachineSpec{}, true},
		{"minimal", ociSpec(nil), true},
		{"full", ociSpec(func(s *MachineSpec) {
			o := s.Sandbox.OCI
			o.Platform, o.Restart, o.ExitPolicy = "linux/amd64", "on-failure", "poweroff"
			o.Env = []string{"A=1", "B="}
			o.Ports = []string{"8080:80", "9000", "8443:443/tcp"}
			o.HealthCheck = &ContainerHealthCheck{Command: []string{"wget", "-q", "http://127.0.0.1"}}
			s.Resources.Memory = "1Gi"
		}), true},
		{"missing image", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.Image = " " }), false},
		{"image with space", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.Image = "alpine 3" }), false},
		{"with template", ociSpec(func(s *MachineSpec) { s.Sandbox.TemplateName = "t" }), false},
		{"with image path", ociSpec(func(s *MachineSpec) { s.Image.Path = "/images/x.qcow2" }), false},
		{"with volumes", ociSpec(func(s *MachineSpec) { s.Volumes = []MachineVolume{{ClaimName: "c"}} }), false},
		{"bad platform", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.Platform = "windows/amd64" }), false},
		{"bad restart", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.Restart = "sometimes" }), false},
		{"bad exit policy", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.ExitPolicy = "explode" }), false},
		{"bad env", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.Env = []string{"NOEQUALS"} }), false},
		{"privileged host port", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.Ports = []string{"80:80"} }), false},
		{"udp port", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.Ports = []string{"5000:53/udp"} }), false},
		{"non numeric port", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.Ports = []string{"http"} }), false},
		{"ports with offline", ociSpec(func(s *MachineSpec) {
			s.Sandbox.OCI.Ports, s.Sandbox.OCI.Offline = []string{"8080:80"}, true
		}), false},
		{"ports with allowHosts", ociSpec(func(s *MachineSpec) {
			s.Sandbox.OCI.Ports, s.Sandbox.OCI.AllowHosts = []string{"8080:80"}, []string{"example.com"}
		}), false},
		{"empty health command", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.HealthCheck = &ContainerHealthCheck{} }), false},
		{"memory below 512Mi", ociSpec(func(s *MachineSpec) { s.Resources.Memory = "256Mi" }), false},
	} {
		if err := ValidateSandboxOCI(tc.spec); (err == nil) != tc.ok {
			t.Errorf("%s: err=%v want ok=%v", tc.name, err, tc.ok)
		}
	}
}

func TestValidateSandboxOCIUpdateIsImmutable(t *testing.T) {
	old := ociSpec(nil)
	same := ociSpec(nil)
	if err := ValidateSandboxOCIUpdate(old, same); err != nil {
		t.Fatalf("unchanged spec rejected: %v", err)
	}
	changed := ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.Image = "alpine:3.21" })
	if err := ValidateSandboxOCIUpdate(old, changed); err == nil {
		t.Fatal("changing the image must be rejected")
	}
	if err := ValidateSandboxOCIUpdate(MachineSpec{}, old); err == nil {
		t.Fatal("adding spec.sandbox.oci to an existing Machine must be rejected")
	}
	if err := ValidateSandboxOCIUpdate(old, MachineSpec{}); err == nil {
		t.Fatal("removing spec.sandbox.oci must be rejected")
	}
}

func TestValidateSandboxOCIRuntime(t *testing.T) {
	container := func(mut func(*OCISpec)) MachineSpec {
		return ociSpec(func(s *MachineSpec) {
			o := s.Sandbox.OCI
			o.Runtime, o.Trust = "container", "dev"
			if mut != nil {
				mut(o)
			}
		})
	}
	retries := int32(2)
	for _, tc := range []struct {
		name string
		spec MachineSpec
		want string // "" = valid, else a substring of the error
	}{
		{"a Linux container", container(nil), ""},
		{"trusted host network", container(func(o *OCISpec) { o.Trust, o.HostNetwork = "trusted", true }), ""},
		{"restart policy is allowed", container(func(o *OCISpec) { o.Restart = "always" }), ""},
		{"offline is allowed", container(func(o *OCISpec) { o.Offline = true }), ""},
		{"vm runtime keeps its macOS features", ociSpec(func(s *MachineSpec) {
			o := s.Sandbox.OCI
			o.Runtime, o.Ports, o.HealthCheck = "vm", []string{"8080:80"}, &ContainerHealthCheck{Command: []string{"true"}}
		}), ""},
		{"runtime left empty keeps today's behaviour", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.Ports = []string{"8080:80"} }), ""},
		{"bad runtime", container(func(o *OCISpec) { o.Runtime = "docker" }), "must be auto, container or vm"},
		{"bad trust", container(func(o *OCISpec) { o.Trust = "yolo" }), "must be dev, trusted, untrusted or agent"},
		{"container needs a trust", container(func(o *OCISpec) { o.Trust = "" }), "trust is required"},
		{"hostNetwork needs the container runtime", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.HostNetwork = true }), "needs runtime container"},
		{"hostNetwork is not for untrusted code", container(func(o *OCISpec) { o.Trust, o.HostNetwork = "untrusted", true }), "dev or trusted only"},
		{"hostNetwork is not for agents", container(func(o *OCISpec) { o.Trust, o.HostNetwork = "agent", true }), "dev or trusted only"},
		{"hostNetwork with offline", container(func(o *OCISpec) { o.HostNetwork, o.Offline = true, true }), "cannot be combined with offline"},
		{"ports", container(func(o *OCISpec) { o.Ports = []string{"8080:80"} }), "no published ports"},
		{"health check", container(func(o *OCISpec) { o.HealthCheck = &ContainerHealthCheck{Command: []string{"true"}} }), "healthCheck is not supported"},
		{"max restarts", container(func(o *OCISpec) { o.MaxRestarts = &retries }), "maxRestarts is not supported"},
		{"allow hosts", container(func(o *OCISpec) { o.AllowHosts = []string{"example.com"} }), "allowHosts is not supported"},
	} {
		err := ValidateSandboxOCI(tc.spec)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.name, err)
		case tc.want != "" && err == nil:
			t.Errorf("%s: want an error containing %q, got none", tc.name, tc.want)
		case tc.want != "" && !strings.Contains(err.Error(), tc.want):
			t.Errorf("%s: error %q does not contain %q", tc.name, err, tc.want)
		}
	}
}
