// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package controller reconciles the Kairon infrastructure objects.
package controller

import (
	"context"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util"
	"sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/cluster-api/util/patch"
	"sigs.k8s.io/cluster-api/util/paused"
	"sigs.k8s.io/cluster-api/util/predicates"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	infrav1 "github.com/zyvorai/kairon/cluster-api/api/v1alpha1"
)

// ClusterReconciler reconciles KaironClusters. It creates nothing: the control
// plane endpoint is the user's, so it only reports that it is there.
type ClusterReconciler struct {
	Client      client.Client
	WatchFilter string
}

// SetupWithManager registers the reconciler.
func (r *ClusterReconciler) SetupWithManager(ctx context.Context, mgr ctrl.Manager) error {
	log := ctrl.LoggerFrom(ctx)
	return ctrl.NewControllerManagedBy(mgr).
		For(&infrav1.KaironCluster{}).
		WithEventFilter(predicates.ResourceHasFilterLabel(mgr.GetScheme(), log, r.WatchFilter)).
		Watches(&clusterv1.Cluster{}, handler.EnqueueRequestsFromMapFunc(util.ClusterToInfrastructureMapFunc(ctx,
			infrav1.GroupVersion.WithKind("KaironCluster"), mgr.GetClient(), &infrav1.KaironCluster{}))).
		Complete(r)
}

// Reconcile reports a KaironCluster provisioned once it has an endpoint.
func (r *ClusterReconciler) Reconcile(ctx context.Context, req ctrl.Request) (_ ctrl.Result, reterr error) {
	kc := &infrav1.KaironCluster{}
	if err := r.Client.Get(ctx, req.NamespacedName, kc); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !kc.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	cluster, err := util.GetOwnerCluster(ctx, r.Client, kc.ObjectMeta)
	if apierrors.IsNotFound(err) || (err == nil && cluster == nil) {
		return ctrl.Result{}, nil // not adopted yet; the Cluster watch brings us back
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	if isPaused, requeue, err := paused.EnsurePausedCondition(ctx, r.Client, cluster, kc); err != nil || isPaused || requeue {
		return ctrl.Result{}, err
	}
	helper, err := patch.NewHelper(kc, r.Client)
	if err != nil {
		return ctrl.Result{}, err
	}
	defer func() {
		if err := helper.Patch(ctx, kc, patch.WithOwnedConditions{Conditions: []string{clusterv1.ReadyCondition, clusterv1.PausedCondition}}); err != nil && reterr == nil {
			reterr = err
		}
	}()

	kc.Status.FailureDomains = kc.Spec.FailureDomains
	ready := metav1.Condition{Type: clusterv1.ReadyCondition, Status: metav1.ConditionFalse, Reason: "WaitingForControlPlaneEndpoint",
		Message: "set spec.controlPlaneEndpoint to a load balancer or virtual IP you manage"}
	if kc.Spec.ControlPlaneEndpoint.Host != "" && kc.Spec.ControlPlaneEndpoint.Port > 0 {
		kc.Status.Initialization.Provisioned = ptr.To(true)
		ready = metav1.Condition{Type: clusterv1.ReadyCondition, Status: metav1.ConditionTrue, Reason: clusterv1.ReadyReason}
	}
	conditions.Set(kc, ready)
	return ctrl.Result{}, nil
}
