// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/zyvorai/kairon/cluster-api/internal/bootstrap"
)

// The contract with kairon-node, which refuses anything else.
const (
	CloudInitSecretType = "kairon.zyvor.dev/cloud-init"
	CloudInitSecretKey  = "cloudInit.json"
)

const managedLabel = "kairon.zyvor.dev/cluster-api-cloud-init"

// errSecretTaken is a Secret of our name that this provider did not make.
var errSecretTaken = errors.New("a Secret with the cloud-init Secret's name exists and was not created by this provider")

func cloudInitSecretName(machine string) string { return machine + "-cloudinit" }

// machineOwner binds an object to one Kairon Machine: kairon-node checks it,
// and garbage collection removes the object with the Machine.
func machineOwner(vm *unstructured.Unstructured) []metav1.OwnerReference {
	return []metav1.OwnerReference{{APIVersion: vm.GetAPIVersion(), Kind: vm.GetKind(), Name: vm.GetName(), UID: vm.GetUID()}}
}

func ownedBy(o metav1.Object, vm *unstructured.Unstructured) bool {
	for _, ref := range o.GetOwnerReferences() {
		if ref.UID == vm.GetUID() {
			return true
		}
	}
	return false
}

// ensureCloudInit makes sure vm's cloud-init Secret exists and that
// kairon-node may read it, and nothing else. translate is only called when
// the Secret has to be written.
func (r *MachineReconciler) ensureCloudInit(ctx context.Context, vm *unstructured.Unstructured, translate func() (bootstrap.CloudInit, error)) error {
	ns, name := vm.GetNamespace(), cloudInitSecretName(vm.GetName())
	secret := &corev1.Secret{}
	err := r.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, secret)
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return fmt.Errorf("get cloud-init secret: %w", err)
	case secret.Type != CloudInitSecretType || secret.Labels[managedLabel] != "true":
		return errSecretTaken
	case !ownedBy(secret, vm):
		// Left over from an earlier Machine of this name.
		if err := r.Client.Delete(ctx, secret, client.Preconditions{UID: &secret.UID}); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete stale cloud-init secret: %w", err)
		}
	default:
		return r.allowNode(ctx, vm, name)
	}
	ci, err := translate()
	if err != nil {
		return err
	}
	data, err := json.Marshal(ci)
	if err != nil {
		return err
	}
	secret = &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, OwnerReferences: machineOwner(vm),
			Labels: map[string]string{managedLabel: "true", clusterv1.ClusterNameLabel: vm.GetLabels()[clusterv1.ClusterNameLabel]}},
		Type:      CloudInitSecretType,
		Immutable: ptr.To(true),
		Data:      map[string][]byte{CloudInitSecretKey: data},
	}
	if err := r.Client.Create(ctx, secret); err != nil {
		return fmt.Errorf("create cloud-init secret: %w", err)
	}
	return r.allowNode(ctx, vm, name)
}

// allowNode grants kairon-node get on exactly this Secret. RBAC cannot tell
// one node's kairon-node from another's, so every node holds the grant for as
// long as the Machine exists.
func (r *MachineReconciler) allowNode(ctx context.Context, vm *unstructured.Unstructured, secretName string) error {
	meta := metav1.ObjectMeta{Namespace: vm.GetNamespace(), Name: "kairon-cloudinit-" + vm.GetName(), OwnerReferences: machineOwner(vm),
		Labels: map[string]string{managedLabel: "true"}}
	role := &rbacv1.Role{ObjectMeta: meta, Rules: []rbacv1.PolicyRule{{
		APIGroups: []string{""}, Resources: []string{"secrets"}, ResourceNames: []string{secretName}, Verbs: []string{"get"}}}}
	binding := &rbacv1.RoleBinding{ObjectMeta: *meta.DeepCopy(),
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: meta.Name},
		Subjects: []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Namespace: r.Node.Namespace, Name: r.Node.Name}}}
	for _, obj := range []client.Object{role, binding} {
		existing := obj.DeepCopyObject().(client.Object)
		err := r.Client.Get(ctx, client.ObjectKeyFromObject(obj), existing)
		switch {
		case apierrors.IsNotFound(err):
			err = r.Client.Create(ctx, obj)
		case err == nil && !ownedBy(existing, vm):
			obj.SetResourceVersion(existing.GetResourceVersion())
			err = r.Client.Update(ctx, obj)
		}
		if err != nil {
			return fmt.Errorf("allow kairon-node to read the cloud-init secret: %w", err)
		}
	}
	return nil
}
