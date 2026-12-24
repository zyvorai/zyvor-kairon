// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/source"

	infrav1 "github.com/zyvorai/kairon/cluster-api/api/v1alpha1"
)

// ownedSource watches Kairon Machines and enqueues the owning KaironMachine.
func ownedSource(mgr ctrl.Manager, vm *unstructured.Unstructured) source.Source {
	return source.Kind[client.Object](mgr.GetCache(), vm,
		handler.EnqueueRequestForOwner(mgr.GetScheme(), mgr.GetRESTMapper(), &infrav1.KaironMachine{}, handler.OnlyControllerOwner()))
}
