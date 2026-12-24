// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"fmt"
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
		{"ports", container(func(o *OCISpec) { o.Ports = []string{"8080:80"} }), ""},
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

func TestValidateSandboxOCINativePortsAndMounts(t *testing.T) {
	container := func(mut func(*OCISpec)) MachineSpec {
		return ociSpec(func(s *MachineSpec) {
			o := s.Sandbox.OCI
			o.Runtime, o.Trust = "container", "dev"
			mut(o)
		})
	}
	ports := func(p ...string) MachineSpec { return container(func(o *OCISpec) { o.Ports = p }) }
	mounts := func(m ...ContainerMount) MachineSpec { return container(func(o *OCISpec) { o.Mounts = m }) }
	data := ContainerMount{Source: "/srv/data", Target: "/data"}
	many := make([]string, 0, 33)
	manyMounts := make([]ContainerMount, 0, 33)
	for i := range 33 {
		many = append(many, fmt.Sprint(8000+i))
		manyMounts = append(manyMounts, ContainerMount{Source: "/srv/data", Target: fmt.Sprint("/m", i)})
	}
	for _, tc := range []struct {
		name string
		spec MachineSpec
		want string
	}{
		{"every port form", ports("8080:80", "80", "443:8443/TCP", "0.0.0.0:53:53/udp", "127.0.0.2:8080:80", "[::1]:8080:80", "53:53/udp", "53:53"), ""},
		{"32 ports", ports(many[:32]...), ""},
		{"ports while offline", container(func(o *OCISpec) { o.Offline, o.Ports = true, []string{"8080:80"} }), ""},
		{"33 ports", ports(many...), "at most 32"},
		{"sctp", ports("80:80/sctp"), "only tcp and udp"},
		{"port zero", ports("0:80"), "is not [HOSTIP:]"},
		{"port too large", ports("65536:80"), "is not [HOSTIP:]"},
		{"host name", ports("localhost:80:80"), "is not [HOSTIP:]"},
		{"address without a container port", ports("127.0.0.1:80"), "is not [HOSTIP:]"},
		{"unbracketed IPv6", ports("::1:80:80"), "is not [HOSTIP:]"},
		{"IPv6 zone", ports("[fe80::1%eth0]:80:80"), "is not [HOSTIP:]"},
		{"same listener twice", ports("8080:80", "127.0.0.1:8080:81"), "twice"},
		{"ports with host network", container(func(o *OCISpec) { o.HostNetwork, o.Ports = true, []string{"8080:80"} }), "cannot be combined with ports"},
		{"vm keeps no host address", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.Ports = []string{"0.0.0.0:8080:80"} }), "is not PORT or HOST:CONTAINER"},

		{"mounts", mounts(data, ContainerMount{Source: "/etc/app.conf", Target: "/etc/app.conf", ReadOnly: true}), ""},
		{"16 mounts", mounts(manyMounts[:16]...), ""},
		{"17 mounts", mounts(manyMounts[:17]...), "at most 16"},
		{"mounts need the container runtime", ociSpec(func(s *MachineSpec) { s.Sandbox.OCI.Mounts = []ContainerMount{data} }), "needs runtime container"},
		{"mounts not for untrusted", container(func(o *OCISpec) { o.Trust, o.Mounts = "untrusted", []ContainerMount{data} }), "dev or trusted only"},
		{"mounts not for agents", container(func(o *OCISpec) { o.Trust, o.Mounts = "agent", []ContainerMount{data} }), "dev or trusted only"},
		{"relative source", mounts(ContainerMount{Source: "srv", Target: "/d"}), "source"},
		{"root source", mounts(ContainerMount{Source: "/", Target: "/d"}), "source"},
		{"dot-dot source", mounts(ContainerMount{Source: "/srv/../etc", Target: "/d"}), "source"},
		{"trailing slash source", mounts(ContainerMount{Source: "/srv/", Target: "/d"}), "source"},
		{"relative target", mounts(ContainerMount{Source: "/srv", Target: "d"}), "target"},
		{"root target", mounts(ContainerMount{Source: "/srv", Target: "//"}), "container's root"},
		{"dot-dot target", mounts(ContainerMount{Source: "/srv", Target: "/a/../b"}), "must not contain"},
		{"target under proc", mounts(ContainerMount{Source: "/srv", Target: "/proc/x"}), "under /proc"},
		{"same target twice", mounts(data, ContainerMount{Source: "/srv/b", Target: "//data/"}), "two mounts"},
	} {
		err := ValidateSandboxOCI(tc.spec)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: err=%v want %q", tc.name, err, tc.want)
		}
	}
}
