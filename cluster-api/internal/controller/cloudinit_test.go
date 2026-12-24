// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const caKey = "SENTINEL-CA-PRIVATE-KEY"

func (f *fixture) bootstrapData(value string) {
	f.t.Helper()
	s := &corev1.Secret{}
	must(f.t, k8s.Get(context.Background(), types.NamespacedName{Namespace: f.ns, Name: "boot"}, s))
	s.Data["value"] = []byte(value)
	must(f.t, k8s.Update(context.Background(), s))
}

const keyedData = `## template: jinja
#cloud-config
write_files:
  - path: /etc/kubernetes/pki/ca.key
    permissions: "0600"
    content: ` + caKey + `
runcmd:
  - kubeadm join --token abcdef.0123456789abcdef
`

func TestNoKeyMaterialInTheMachine(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.bootstrapData(keyedData)
	f.infrastructureReady()
	km := f.reconcile()
	vm, err := f.vm()
	if err != nil {
		t.Fatalf("no VM: %v %+v", err, km.Status.Conditions)
	}
	for name, obj := range map[string]any{"Machine": vm.Object, "KaironMachine": km} {
		raw, err := json.Marshal(obj)
		must(t, err)
		for _, secret := range []string{caKey, base64.StdEncoding.EncodeToString([]byte(caKey)), "abcdef.0123456789abcdef"} {
			if strings.Contains(string(raw), secret) {
				t.Errorf("%s holds %q: %s", name, secret, raw)
			}
		}
	}
	cloudInit, _, _ := unstructured.NestedMap(vm.Object, "spec", "cloudInit")
	want := map[string]any{"secretRef": map[string]any{"name": "c1-cp-0-cloudinit"}}
	if !reflect.DeepEqual(cloudInit, want) {
		t.Errorf("spec.cloudInit %v", cloudInit)
	}

	secret := &corev1.Secret{}
	must(t, k8s.Get(ctx, types.NamespacedName{Namespace: f.ns, Name: "c1-cp-0-cloudinit"}, secret))
	owner := []metav1.OwnerReference{{APIVersion: "kairon.zyvor.dev/v1", Kind: "Machine", Name: "c1-cp-0", UID: vm.GetUID()}}
	if secret.Type != CloudInitSecretType || !reflect.DeepEqual(secret.OwnerReferences, owner) {
		t.Errorf("secret type %q owners %v", secret.Type, secret.OwnerReferences)
	}
	// What kairon-node's own tests decode.
	golden, err := os.ReadFile("../../../internal/agent/testdata/cloudinit-from-capi.json")
	must(t, err)
	if got := string(secret.Data[CloudInitSecretKey]); got != strings.TrimSpace(string(golden)) {
		t.Errorf("secret data differs from kairon-node's fixture:\n%s", got)
	}

	// kairon-node may read this Secret and no other.
	must(t, node.Get(ctx, client.ObjectKeyFromObject(secret), &corev1.Secret{}))
	if err := node.Get(ctx, types.NamespacedName{Namespace: f.ns, Name: "boot"}, &corev1.Secret{}); !apierrors.IsForbidden(err) {
		t.Errorf("kairon-node reads the bootstrap secret: %v", err)
	}
	if err := node.List(ctx, &corev1.SecretList{}, client.InNamespace(f.ns)); !apierrors.IsForbidden(err) {
		t.Errorf("kairon-node lists secrets: %v", err)
	}
	role := &rbacv1.Role{}
	must(t, k8s.Get(ctx, types.NamespacedName{Namespace: f.ns, Name: "kairon-cloudinit-c1-cp-0"}, role))
	if !reflect.DeepEqual(role.OwnerReferences, owner) {
		t.Errorf("role owners %v", role.OwnerReferences)
	}

	// A deleted Secret comes back, so Kairon can recreate the runtime.
	must(t, k8s.Delete(ctx, secret))
	f.reconcile()
	must(t, k8s.Get(ctx, client.ObjectKeyFromObject(secret), &corev1.Secret{}))
}

// A Secret left from an earlier Machine of the name is replaced; anyone
// else's Secret of that name is left alone.
func TestCloudInitSecretNameTaken(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.infrastructureReady()
	foreign := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: f.ns, Name: "c1-cp-0-cloudinit"}, StringData: map[string]string{"a": "b"}}
	must(t, k8s.Create(ctx, foreign))
	km := f.reconcile()
	if reason(km.Status.Conditions) != ReasonNameConflict {
		t.Fatalf("%+v", km.Status)
	}
	got := &corev1.Secret{}
	must(t, k8s.Get(ctx, client.ObjectKeyFromObject(foreign), got))
	if got.UID != foreign.UID || string(got.Data["a"]) != "b" {
		t.Fatalf("foreign secret changed: %+v", got)
	}

	must(t, k8s.Delete(ctx, got))
	stale := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: f.ns, Name: "c1-cp-0-cloudinit",
		Labels:          map[string]string{managedLabel: "true"},
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "kairon.zyvor.dev/v1", Kind: "Machine", Name: "c1-cp-0", UID: "earlier"}}},
		Type: CloudInitSecretType}
	must(t, k8s.Create(ctx, stale))
	f.reconcile()
	vm, err := f.vm()
	must(t, err)
	must(t, k8s.Get(ctx, client.ObjectKeyFromObject(stale), got))
	if !ownedBy(got, vm) || len(got.Data[CloudInitSecretKey]) == 0 {
		t.Fatalf("stale secret kept: %+v", got)
	}
}

// The API server holds the reference in place even with no admission webhook.
func TestMachineCRDRulesForSecretRef(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	machine := func(name string, cloudInit map[string]any) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
			"image": map[string]any{"path": "/d"}, "resources": map[string]any{"cpu": "1", "memory": "1Gi"}, "cloudInit": cloudInit}}}
		u.SetGroupVersionKind(KaironMachineGVK)
		u.SetNamespace(f.ns)
		u.SetName(name)
		return u
	}
	ref := map[string]any{"name": "s"}
	if err := k8s.Create(ctx, machine("both", map[string]any{"secretRef": ref, "runCmd": []any{"x"}})); !apierrors.IsInvalid(err) {
		t.Errorf("secretRef with runCmd: %v", err)
	}
	plain := machine("plain", map[string]any{"hostname": "h"})
	must(t, k8s.Create(ctx, plain))
	plain.Object["spec"].(map[string]any)["cloudInit"] = map[string]any{"secretRef": ref}
	if err := k8s.Update(ctx, plain); !apierrors.IsInvalid(err) {
		t.Errorf("secretRef added later: %v", err)
	}
	with := machine("with", map[string]any{"secretRef": ref})
	must(t, k8s.Create(ctx, with))
	with.Object["spec"].(map[string]any)["cloudInit"] = map[string]any{"secretRef": map[string]any{"name": "other"}}
	if err := k8s.Update(ctx, with); !apierrors.IsInvalid(err) {
		t.Errorf("secretRef changed: %v", err)
	}
}
