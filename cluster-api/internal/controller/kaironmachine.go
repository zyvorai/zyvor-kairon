// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util"
	"sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/cluster-api/util/patch"
	"sigs.k8s.io/cluster-api/util/paused"
	"sigs.k8s.io/cluster-api/util/predicates"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	infrav1 "github.com/zyvorai/kairon/cluster-api/api/v1alpha1"
	"github.com/zyvorai/kairon/cluster-api/internal/bootstrap"
)

// KaironMachineGVK is Kairon's own Machine. It is handled unstructured so this
// module does not depend on Kairon's Go code.
var KaironMachineGVK = schema.GroupVersionKind{Group: "kairon.zyvor.dev", Version: "v1", Kind: "Machine"}

// Reasons of the Ready condition.
const (
	ReasonWaitingForCluster   = "WaitingForClusterInfrastructure"
	ReasonWaitingForBootstrap = "WaitingForBootstrapData"
	ReasonBootstrapInvalid    = "BootstrapDataUnsupported"
	ReasonCreateRejected      = "MachineRejected"
	ReasonNameConflict        = "MachineNameConflict"
	ReasonProvisioning        = "MachineProvisioning"
	ReasonMachineFailed       = "MachineFailed"
	ReasonMachineMissing      = "MachineMissing"
	ReasonNotRunning          = "MachineNotRunning"
	ReasonDeleting            = "Deleting"
)

// ProviderID is the Node identity of the VM behind namespace/name.
func ProviderID(namespace, name string) string { return "kairon://" + namespace + "/" + name }

// MachineReconciler turns KaironMachines into Kairon Machines.
type MachineReconciler struct {
	Client      client.Client
	Scheme      *runtime.Scheme
	WatchFilter string
	// Node is kairon-node's ServiceAccount.
	Node types.NamespacedName
}

// SetupWithManager registers the reconciler.
func (r *MachineReconciler) SetupWithManager(ctx context.Context, mgr ctrl.Manager) error {
	log := ctrl.LoggerFrom(ctx)
	toKaironMachines, err := util.ClusterToTypedObjectsMapper(mgr.GetClient(), &infrav1.KaironMachineList{}, mgr.GetScheme())
	if err != nil {
		return err
	}
	vm := &unstructured.Unstructured{}
	vm.SetGroupVersionKind(KaironMachineGVK)
	return ctrl.NewControllerManagedBy(mgr).
		For(&infrav1.KaironMachine{}).
		WithEventFilter(predicates.ResourceHasFilterLabel(mgr.GetScheme(), log, r.WatchFilter)).
		Watches(&clusterv1.Machine{}, handler.EnqueueRequestsFromMapFunc(util.MachineToInfrastructureMapFunc(infrav1.GroupVersion.WithKind("KaironMachine")))).
		Watches(&clusterv1.Cluster{}, handler.EnqueueRequestsFromMapFunc(toKaironMachines)).
		// The VM carries no filter label, so it bypasses the event filter.
		WatchesRawSource(ownedSource(mgr, vm)).
		Complete(r)
}

// Reconcile drives one KaironMachine.
func (r *MachineReconciler) Reconcile(ctx context.Context, req ctrl.Request) (res ctrl.Result, reterr error) {
	km := &infrav1.KaironMachine{}
	if err := r.Client.Get(ctx, req.NamespacedName, km); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	machine, err := util.GetOwnerMachine(ctx, r.Client, km.ObjectMeta)
	if err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, err
	}
	var cluster *clusterv1.Cluster
	if machine != nil {
		if cluster, err = util.GetClusterFromMetadata(ctx, r.Client, machine.ObjectMeta); err != nil && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
	}
	deleting := !km.DeletionTimestamp.IsZero()
	// Deletion must finish even if the Machine or Cluster is already gone.
	if !deleting && (machine == nil || cluster == nil) {
		return ctrl.Result{}, nil
	}
	if cluster != nil {
		if isPaused, requeue, err := paused.EnsurePausedCondition(ctx, r.Client, cluster, km); err != nil || isPaused || requeue {
			return ctrl.Result{}, err
		}
	}
	helper, err := patch.NewHelper(km, r.Client)
	if err != nil {
		return ctrl.Result{}, err
	}
	defer func() {
		err := helper.Patch(ctx, km, patch.WithOwnedConditions{Conditions: []string{clusterv1.ReadyCondition, clusterv1.PausedCondition}})
		// Removing the last finalizer can delete the object before the status write.
		if err != nil && reterr == nil && (!deleting || len(km.Finalizers) != 0) {
			reterr = err
		}
	}()

	if deleting {
		return r.delete(ctx, km)
	}
	if controllerutil.AddFinalizer(km, infrav1.MachineFinalizer) {
		// Persisted by the patch before anything is created.
		return ctrl.Result{RequeueAfter: time.Millisecond}, nil
	}
	return r.reconcile(ctx, cluster, machine, km)
}

func (r *MachineReconciler) reconcile(ctx context.Context, cluster *clusterv1.Cluster, machine *clusterv1.Machine, km *infrav1.KaironMachine) (ctrl.Result, error) {
	provisioned := ptr.Deref(km.Status.Initialization.Provisioned, false)
	vm, err := r.getVM(ctx, km)
	if apierrors.IsNotFound(err) {
		if provisioned {
			// A new VM would rerun stale bootstrap data: leave it to a
			// MachineHealthCheck to replace the Machine.
			km.Status.Addresses = nil
			notReady(km, ReasonMachineMissing, "the Kairon Machine was deleted; replace this Machine")
			return ctrl.Result{}, nil
		}
		return r.create(ctx, cluster, machine, km)
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	if !metav1.IsControlledBy(vm, km) {
		notReady(km, ReasonNameConflict, fmt.Sprintf("a Kairon Machine named %s already exists and is not owned by this KaironMachine", km.Name))
		return ctrl.Result{RequeueAfter: time.Minute}, nil
	}

	// Heals a crash between creating the VM and its Secret, and brings back a
	// deleted one so that Kairon can still recreate the runtime.
	if vm.GetDeletionTimestamp() == nil {
		if name, _, _ := unstructured.NestedString(vm.Object, "spec", "cloudInit", "secretRef", "name"); name == cloudInitSecretName(km.Name) {
			err := r.ensureCloudInit(ctx, vm, func() (bootstrap.CloudInit, error) { return r.cloudInit(ctx, machine, km) })
			if res, handled, err := cloudInitFailed(km, err); handled && !provisioned {
				return res, err
			}
		}
	}

	km.Spec.ProviderID = ProviderID(km.Namespace, km.Name)
	km.Status.Addresses = addresses(vm)
	phase, _, _ := unstructured.NestedString(vm.Object, "status", "phase")
	message, _, _ := unstructured.NestedString(vm.Object, "status", "message")
	switch {
	case phase == "Running":
		km.Status.Initialization.Provisioned = ptr.To(true)
		conditions.Set(km, metav1.Condition{Type: clusterv1.ReadyCondition, Status: metav1.ConditionTrue, Reason: clusterv1.ReadyReason})
	case phase == "Failed" || phase == "Error":
		notReady(km, ReasonMachineFailed, message)
	case provisioned:
		notReady(km, ReasonNotRunning, fmt.Sprintf("Kairon Machine phase is %q %s", phase, message))
	default:
		notReady(km, ReasonProvisioning, fmt.Sprintf("Kairon Machine phase is %q %s", phase, message))
	}
	return ctrl.Result{}, nil
}

func (r *MachineReconciler) create(ctx context.Context, cluster *clusterv1.Cluster, machine *clusterv1.Machine, km *infrav1.KaironMachine) (ctrl.Result, error) {
	if !ptr.Deref(cluster.Status.Initialization.InfrastructureProvisioned, false) {
		notReady(km, ReasonWaitingForCluster, "")
		return ctrl.Result{}, nil
	}
	if ptr.Deref(machine.Spec.Bootstrap.DataSecretName, "") == "" {
		notReady(km, ReasonWaitingForBootstrap, "")
		return ctrl.Result{}, nil
	}
	// The hostname becomes the Node name.
	if len(km.Name) > 63 {
		notReady(km, ReasonCreateRejected, "the name is longer than 63 characters, too long for a hostname")
		return ctrl.Result{}, nil
	}
	// Translate before creating anything, so bad data leaves nothing behind.
	ci, err := r.cloudInit(ctx, machine, km)
	if res, handled, err := cloudInitFailed(km, err); handled {
		return res, err
	}

	vm, err := buildVM(cluster, machine, km)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := controllerutil.SetControllerReference(km, vm, r.Scheme); err != nil {
		return ctrl.Result{}, err
	}
	err = r.Client.Create(ctx, vm, client.FieldValidation(metav1.FieldValidationStrict))
	switch {
	case apierrors.IsAlreadyExists(err):
		return ctrl.Result{RequeueAfter: time.Second}, nil
	case apierrors.IsInvalid(err) || apierrors.IsBadRequest(err):
		notReady(km, ReasonCreateRejected, err.Error())
		return ctrl.Result{RequeueAfter: time.Minute}, nil
	case err != nil:
		return ctrl.Result{}, fmt.Errorf("create Kairon Machine: %w", err)
	}
	// Second, because the Secret is bound to the Machine's UID. kairon-node
	// waits until it is there.
	err = r.ensureCloudInit(ctx, vm, func() (bootstrap.CloudInit, error) { return ci, nil })
	if res, handled, err := cloudInitFailed(km, err); handled {
		return res, err
	}
	km.Spec.ProviderID = ProviderID(km.Namespace, km.Name)
	notReady(km, ReasonProvisioning, "Kairon Machine created")
	return ctrl.Result{}, nil
}

// errBootstrapData is bootstrap data that cannot be carried.
type errBootstrapData struct{ error }

// cloudInit translates the Machine's bootstrap Secret.
func (r *MachineReconciler) cloudInit(ctx context.Context, machine *clusterv1.Machine, km *infrav1.KaironMachine) (bootstrap.CloudInit, error) {
	name := ptr.Deref(machine.Spec.Bootstrap.DataSecretName, "")
	secret := &corev1.Secret{}
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: km.Namespace, Name: name}, secret); err != nil {
		return bootstrap.CloudInit{}, fmt.Errorf("get bootstrap secret: %w", err)
	}
	ci, err := bootstrap.Translate(secret.Data["value"], string(secret.Data["format"]), km.Name)
	if err != nil {
		return ci, errBootstrapData{err}
	}
	ci.SSHAuthorizedKeys = km.Spec.SSHAuthorizedKeys
	return ci, nil
}

// cloudInitFailed turns a cloud-init error into a condition or a retry.
func cloudInitFailed(km *infrav1.KaironMachine, err error) (ctrl.Result, bool, error) {
	var bad errBootstrapData
	switch {
	case err == nil:
		return ctrl.Result{}, false, nil
	case errors.As(err, &bad):
		notReady(km, ReasonBootstrapInvalid, bad.Error())
		return ctrl.Result{}, true, nil
	case errors.Is(err, errSecretTaken):
		notReady(km, ReasonNameConflict, err.Error())
		return ctrl.Result{RequeueAfter: time.Minute}, true, nil
	case apierrors.IsRequestEntityTooLargeError(err) || apierrors.IsInvalid(err):
		notReady(km, ReasonBootstrapInvalid, "the cloud-init does not fit in a Secret")
		return ctrl.Result{RequeueAfter: time.Minute}, true, nil
	}
	return ctrl.Result{}, true, err
}

func (r *MachineReconciler) delete(ctx context.Context, km *infrav1.KaironMachine) (ctrl.Result, error) {
	vm, err := r.getVM(ctx, km)
	if apierrors.IsNotFound(err) || (err == nil && !metav1.IsControlledBy(vm, km)) {
		controllerutil.RemoveFinalizer(km, infrav1.MachineFinalizer)
		return ctrl.Result{}, nil
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	notReady(km, ReasonDeleting, "waiting for the Kairon Machine to be removed")
	if vm.GetDeletionTimestamp() == nil {
		uid := vm.GetUID()
		if err := r.Client.Delete(ctx, vm, client.Preconditions{UID: &uid}); client.IgnoreNotFound(err) != nil {
			return ctrl.Result{}, fmt.Errorf("delete Kairon Machine: %w", err)
		}
	}
	// The watch reports the removal; this covers a missed event.
	return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
}

func (r *MachineReconciler) getVM(ctx context.Context, km *infrav1.KaironMachine) (*unstructured.Unstructured, error) {
	vm := &unstructured.Unstructured{}
	vm.SetGroupVersionKind(KaironMachineGVK)
	err := r.Client.Get(ctx, types.NamespacedName{Namespace: km.Namespace, Name: km.Name}, vm)
	return vm, err
}

func buildVM(cluster *clusterv1.Cluster, machine *clusterv1.Machine, km *infrav1.KaironMachine) (*unstructured.Unstructured, error) {
	placement := map[string]any{}
	selector := map[string]string{}
	for k, v := range km.Spec.NodeSelector {
		selector[k] = v
	}
	if fd := machine.Spec.FailureDomain; fd != "" {
		selector[corev1.LabelTopologyZone] = fd
	}
	spec := struct {
		Image     infrav1.Image     `json:"image"`
		Resources infrav1.Resources `json:"resources"`
		Network   infrav1.Network   `json:"network"`
	}{km.Spec.Image, km.Spec.Resources, km.Spec.Network}
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&spec)
	if err != nil {
		return nil, err
	}
	content["powerState"] = "Running"
	// The bootstrap data holds cluster CA keys and join tokens: it goes in a
	// Secret, never in the Machine.
	content["cloudInit"] = map[string]any{"secretRef": map[string]any{"name": cloudInitSecretName(km.Name)}}
	if km.Spec.Backend != "" {
		content["runtime"] = map[string]any{"backend": km.Spec.Backend}
	}
	if len(selector) > 0 {
		nodeSelector := map[string]any{}
		for k, v := range selector {
			nodeSelector[k] = v
		}
		placement["nodeSelector"] = nodeSelector
		content["placement"] = placement
	}
	if km.Spec.GuestAgent {
		content["guestAgent"] = map[string]any{"enabled": true}
	}
	vm := &unstructured.Unstructured{Object: map[string]any{"spec": content}}
	vm.SetGroupVersionKind(KaironMachineGVK)
	vm.SetNamespace(km.Namespace)
	vm.SetName(km.Name)
	labels := map[string]string{clusterv1.ClusterNameLabel: cluster.Name}
	if util.IsControlPlaneMachine(machine) {
		labels[clusterv1.MachineControlPlaneLabel] = ""
	}
	vm.SetLabels(labels)
	return vm, nil
}

func addresses(vm *unstructured.Unstructured) []clusterv1.MachineAddress {
	ips, _, _ := unstructured.NestedStringSlice(vm.Object, "status", "guestIPs")
	if len(ips) == 0 {
		if ip, _, _ := unstructured.NestedString(vm.Object, "status", "guestIP"); ip != "" {
			ips = []string{ip}
		}
	}
	var out []clusterv1.MachineAddress
	for _, ip := range ips {
		a, err := netip.ParseAddr(ip)
		if err != nil || a.IsLoopback() || a.IsLinkLocalUnicast() || len(out) == 30 {
			continue
		}
		out = append(out, clusterv1.MachineAddress{Type: clusterv1.MachineInternalIP, Address: ip})
	}
	return append(out, clusterv1.MachineAddress{Type: clusterv1.MachineHostName, Address: vm.GetName()})
}

func notReady(km *infrav1.KaironMachine, reason, message string) {
	conditions.Set(km, metav1.Condition{Type: clusterv1.ReadyCondition, Status: metav1.ConditionFalse, Reason: reason, Message: message})
}
