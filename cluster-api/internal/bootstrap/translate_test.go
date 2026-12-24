// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package bootstrap

import (
	"strings"
	"testing"

	bootstrapv1 "sigs.k8s.io/cluster-api/api/bootstrap/kubeadm/v1beta2"
	"sigs.k8s.io/cluster-api/bootstrap/kubeadm/pkg/cloudinit"
	"sigs.k8s.io/cluster-api/util/secret"
)

func file(ci CloudInit, path string) (File, bool) {
	for _, f := range ci.WriteFiles {
		if f.Path == path {
			return f, true
		}
	}
	return File{}, false
}

// The input is what the kubeadm bootstrap provider really generates.
func TestTranslateKubeadmOutput(t *testing.T) {
	base := func() cloudinit.BaseUserData {
		return cloudinit.BaseUserData{
			PreKubeadmCommands:  []string{"export A=1", `echo "$A" > /tmp/a`},
			PostKubeadmCommands: []string{"echo done"},
			AdditionalFiles: []bootstrapv1.File{
				{Path: "/etc/x", Content: "a: 1\n  b: '{{ ds.meta_data.local_hostname }}'\n", Permissions: "0600", Owner: "etcd:etcd"},
				{Path: "/etc/y", Content: "aGVsbG8=", Encoding: bootstrapv1.Base64},
			},
		}
	}
	init, err := cloudinit.NewInitControlPlane(&cloudinit.ControlPlaneInput{
		BaseUserData:         base(),
		Certificates:         secret.Certificates{},
		ClusterConfiguration: "kind: ClusterConfiguration",
		InitConfiguration:    "kind: InitConfiguration\nnodeRegistration:\n  kubeletExtraArgs:\n  - name: provider-id\n    value: kairon://ns/{{ ds.meta_data.local_hostname }}",
	})
	if err != nil {
		t.Fatal(err)
	}
	node, err := cloudinit.NewNode(&cloudinit.NodeInput{BaseUserData: base(), JoinConfiguration: "name: '{{ v1.local_hostname }}'"})
	if err != nil {
		t.Fatal(err)
	}
	join, err := cloudinit.NewJoinControlPlane(&cloudinit.ControlPlaneJoinInput{BaseUserData: base(), JoinConfiguration: "kind: JoinConfiguration"})
	if err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		data            []byte
		config, command string
		want            string
	}{
		"init": {init, "/run/kubeadm/kubeadm.yaml", "kubeadm init --config /run/kubeadm/kubeadm.yaml", "value: kairon://ns/cp-0"},
		"join": {join, "/run/kubeadm/kubeadm-join-config.yaml", "kubeadm join --config", "kind: JoinConfiguration"},
		"node": {node, "/run/kubeadm/kubeadm-join-config.yaml", "kubeadm join --config", "name: 'cp-0'"},
	} {
		t.Run(name, func(t *testing.T) {
			ci, err := Translate(tc.data, "cloud-config", "cp-0")
			if err != nil {
				t.Fatalf("%v\n%s", err, tc.data)
			}
			if ci.Hostname != "cp-0" {
				t.Errorf("hostname %q", ci.Hostname)
			}
			if f, ok := file(ci, tc.config); !ok || !strings.Contains(f.Content, tc.want) || f.Permissions != "0640" {
				t.Errorf("%s: %+v", tc.config, f)
			}
			if f, ok := file(ci, "/etc/x"); !ok || f.Content != "a: 1\n  b: 'cp-0'\n" {
				t.Errorf("/etc/x: %q", f.Content)
			}
			if f, ok := file(ci, "/etc/y"); !ok || strings.TrimSpace(f.Content) != "hello" {
				t.Errorf("/etc/y: %q", f.Content)
			}
			if len(ci.RunCmd) != 1 || ci.RunCmd[0] != "/bin/sh "+ScriptPath {
				t.Fatalf("runCmd %q", ci.RunCmd)
			}
			script, _ := file(ci, ScriptPath)
			// One script, in cloud-init's order, so the export carries over.
			last := -1
			for _, part := range []string{"chown etcd:etcd '/etc/x'", "export A=1", `echo "$A" > /tmp/a`, tc.command, "bootstrap-success.complete", "echo done"} {
				i := strings.Index(script.Content, part)
				if i <= last {
					t.Fatalf("%q out of order in:\n%s", part, script.Content)
				}
				last = i
			}
		})
	}
}

func TestTranslateRefusesWhatItCannotCarry(t *testing.T) {
	cases := map[string]struct{ data, format, want string }{
		"ignition":     {"{}", "ignition", "not supported"},
		"script":       {"#!/bin/sh\n", "", "not a #cloud-config"},
		"users":        {"#cloud-config\nusers:\n- name: a\n", "", "users"},
		"ntp and disk": {"#cloud-config\nntp: {enabled: true}\nbootcmd: [a]\n", "", "bootcmd, ntp"},
		"append":       {"#cloud-config\nwrite_files:\n- {path: /a, content: x, append: true}\n", "", "append"},
		"unknown file": {"#cloud-config\nwrite_files:\n- {path: /a, content: x, selinux: y}\n", "", "selinux"},
		"owner":        {"#cloud-config\nwrite_files:\n- {path: /a, content: x, owner: 'a;rm'}\n", "", "invalid owner"},
		"binary":       {"#cloud-config\nwrite_files:\n- {path: /a, content: '/w==', encoding: b64}\n", "", "binary"},
		"jinja":        {"## template: jinja\n#cloud-config\nruncmd: ['echo {{ ds.meta_data.region }}']\n", "", "unsupported template"},
		"jinja block":  {"## template: jinja\n#cloud-config\nruncmd: ['{% if x %}']\n", "", "unsupported template"},
	}
	for name, tc := range cases {
		if _, err := Translate([]byte(tc.data), tc.format, "vm"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
}

func TestTranslateArgvAndNoCommands(t *testing.T) {
	ci, err := Translate([]byte("#cloud-config\nruncmd:\n- [echo, \"it's\"]\n"), "", "vm")
	if err != nil {
		t.Fatal(err)
	}
	if f, _ := file(ci, ScriptPath); f.Content != "#!/bin/sh\n'echo' 'it'\\''s'\n" {
		t.Errorf("%q", f.Content)
	}
	ci, err = Translate([]byte("#cloud-config\n{}\n"), "", "vm")
	if err != nil || ci.RunCmd != nil || ci.WriteFiles != nil {
		t.Errorf("%+v %v", ci, err)
	}
}
