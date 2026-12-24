// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Command manager is Kairon's Cluster API infrastructure provider. It runs in
// the cluster that has Kairon installed, which is also the Cluster API
// management cluster.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/klog/v2"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	infrav1 "github.com/zyvorai/kairon/cluster-api/api/v1alpha1"
	"github.com/zyvorai/kairon/cluster-api/internal/controller"
)

var version = "dev"

func main() {
	var namespace, watchFilter, metricsAddr, healthAddr string
	var nodeSA string
	var leaderElect, showVersion bool
	flag.StringVar(&namespace, "namespace", "", "watch only this namespace (default: all)")
	flag.StringVar(&watchFilter, "watch-filter", "", "reconcile only objects labelled cluster.x-k8s.io/watch-filter with this value")
	flag.StringVar(&metricsAddr, "metrics-bind-address", "0", "metrics listen address; 0 disables")
	flag.StringVar(&healthAddr, "health-addr", ":9440", "health probe listen address")
	flag.StringVar(&nodeSA, "kairon-node-service-account", "kairon-system/kairon-node", "namespace/name of kairon-node's ServiceAccount, granted get on each cloud-init Secret")
	flag.BoolVar(&leaderElect, "leader-elect", false, "enable leader election")
	flag.BoolVar(&showVersion, "version", false, "print the version and exit")
	klog.InitFlags(nil)
	flag.Parse()
	if showVersion {
		fmt.Println(version)
		return
	}
	ctrl.SetLogger(klog.Background())
	saNamespace, saName, ok := strings.Cut(nodeSA, "/")
	if !ok || saNamespace == "" || saName == "" {
		ctrl.Log.Error(nil, "--kairon-node-service-account must be namespace/name")
		os.Exit(1)
	}
	node := types.NamespacedName{Namespace: saNamespace, Name: saName}
	if err := run(namespace, watchFilter, metricsAddr, healthAddr, node, leaderElect); err != nil {
		ctrl.Log.Error(err, "manager failed")
		os.Exit(1)
	}
}

// NewScheme holds every type the manager uses.
func newScheme() (*runtime.Scheme, error) {
	s := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, clusterv1.AddToScheme, infrav1.AddToScheme} {
		if err := add(s); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func run(namespace, watchFilter, metricsAddr, healthAddr string, node types.NamespacedName, leaderElect bool) error {
	scheme, err := newScheme()
	if err != nil {
		return err
	}
	opts := ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: metricsAddr},
		HealthProbeBindAddress: healthAddr,
		LeaderElection:         leaderElect,
		LeaderElectionID:       "capi-kairon.infrastructure.cluster.x-k8s.io",
		// Read one at a time, never listed or cached.
		Client: client.Options{Cache: &client.CacheOptions{DisableFor: []client.Object{&corev1.Secret{}, &rbacv1.Role{}, &rbacv1.RoleBinding{}}}},
	}
	if namespace != "" {
		opts.Cache.DefaultNamespaces = map[string]cache.Config{namespace: {}}
	}
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), opts)
	if err != nil {
		return err
	}
	ctx := ctrl.SetupSignalHandler()
	if err := (&controller.ClusterReconciler{Client: mgr.GetClient(), WatchFilter: watchFilter}).SetupWithManager(ctx, mgr); err != nil {
		return err
	}
	if err := (&controller.MachineReconciler{Client: mgr.GetClient(), Scheme: scheme, WatchFilter: watchFilter, Node: node}).SetupWithManager(ctx, mgr); err != nil {
		return err
	}
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return err
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		return err
	}
	return mgr.Start(ctx)
}
