// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"
	controlplanev1 "sigs.k8s.io/cluster-api/api/controlplane/kubeadm/v1beta2"
	"sigs.k8s.io/cluster-api/bootstrap/kubeadm/pkg/cloudinit"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/zyvorai/kairon/cluster-api/internal/bootstrap"
)

var variable = regexp.MustCompile(`\$\{([A-Z_]+)(?::=([^}]*))?\}`)

// Every object of every template is accepted by the real CRDs, and the files
// and commands it gives kubeadm translate to a Kairon Machine.
func TestClusterTemplates(t *testing.T) {
	values := map[string]string{
		"CLUSTER_NAME": "c1", "KUBERNETES_VERSION": "v1.36.0", "CONTROL_PLANE_MACHINE_COUNT": "3", "WORKER_MACHINE_COUNT": "2",
		"CONTROL_PLANE_ENDPOINT_HOST": "192.0.2.10", "KAIRON_BRIDGE": "br0", "KAIRON_VIP_INTERFACE": "eth0",
		"KAIRON_NODE_IMAGE_URL": "https://images.example/node.qcow2", "KAIRON_NODE_IMAGE_DIGEST": "sha256:" + strings.Repeat("a", 64),
		"KAIRON_SSH_AUTHORIZED_KEY": "ssh-ed25519 AAAA test",
	}
	paths, err := filepath.Glob("../../templates/cluster-template*.yaml")
	if err != nil || len(paths) != 2 {
		t.Fatalf("templates %v %v", paths, err)
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			if k8s == nil {
				t.Skip("KUBEBUILDER_ASSETS not set")
			}
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "t-"}}
			must(t, k8s.Create(context.Background(), ns))
			values["NAMESPACE"] = ns.Name
			raw, err := os.ReadFile(path)
			must(t, err)
			text := variable.ReplaceAllStringFunc(string(raw), func(v string) string {
				m := variable.FindStringSubmatch(v)
				if s, ok := values[m[1]]; ok {
					return s
				}
				if !strings.Contains(v, ":=") {
					t.Fatalf("variable %s has no value", m[1])
				}
				return m[2]
			})
			dec := yaml.NewYAMLOrJSONDecoder(bytes.NewBufferString(text), 4096)
			count := 0
			for {
				obj := &unstructured.Unstructured{}
				if err := dec.Decode(obj); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				if len(obj.Object) == 0 {
					continue
				}
				count++
				if err := k8s.Create(context.Background(), obj, client.FieldValidation(metav1.FieldValidationStrict)); err != nil {
					t.Fatalf("%s: %v", obj.GetKind(), err)
				}
				if obj.GetKind() == "KubeadmControlPlane" {
					translateControlPlane(t, obj)
				}
			}
			if count != 7 {
				t.Errorf("%d objects", count)
			}
		})
	}
}

func translateControlPlane(t *testing.T, obj *unstructured.Unstructured) {
	t.Helper()
	kcp := &controlplanev1.KubeadmControlPlane{}
	must(t, runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, kcp))
	spec := kcp.Spec.KubeadmConfigSpec
	args := spec.InitConfiguration.NodeRegistration.KubeletExtraArgs
	if len(args) != 1 || args[0].Name != "provider-id" {
		t.Fatalf("kubelet args %+v", args)
	}
	data, err := cloudinit.NewInitControlPlane(&cloudinit.ControlPlaneInput{
		BaseUserData: cloudinit.BaseUserData{
			AdditionalFiles:     spec.Files,
			PreKubeadmCommands:  spec.PreKubeadmCommands,
			PostKubeadmCommands: spec.PostKubeadmCommands,
		},
		InitConfiguration: "value: " + *args[0].Value,
	})
	must(t, err)
	ci, err := bootstrap.Translate(data, "cloud-config", "vm-0")
	must(t, err)
	found := false
	for _, f := range ci.WriteFiles {
		found = found || strings.Contains(f.Content, ProviderID(obj.GetNamespace(), "vm-0"))
	}
	if !found {
		t.Errorf("providerID not rendered: %+v", ci.WriteFiles)
	}
}
