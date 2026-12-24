// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/yaml"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	infrav1 "github.com/zyvorai/kairon/cluster-api/api/v1alpha1"
)

var (
	k8s      client.Client // admin
	provider client.Client // this provider's ServiceAccount
	node     client.Client // kairon-node's ServiceAccount
	scheme   = runtime.NewScheme()

	nodeAccount = types.NamespacedName{Namespace: "kairon-system", Name: "kairon-node"}
)

func as(cfg *rest.Config, namespace, name string) (client.Client, error) {
	c := rest.CopyConfig(cfg)
	c.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:" + namespace + ":" + name,
		Groups: []string{"system:serviceaccounts", "system:authenticated"}}
	return client.New(c, client.Options{Scheme: scheme})
}

func installRBAC(c client.Client) error {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "default", "manager.yaml"))
	if err != nil {
		return err
	}
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(raw), 4096)
	for {
		obj := &unstructured.Unstructured{}
		if err := dec.Decode(obj); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if k := obj.GetKind(); k == "ClusterRole" || k == "ClusterRoleBinding" {
			if err := c.Create(context.Background(), obj); err != nil {
				return err
			}
		}
	}
}

// TestMain starts a real apiserver with this provider's CRDs, Cluster API's
// and Kairon's own, so every write is schema-checked.
func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("REQUIRE_ENVTEST") != "" {
			panic("REQUIRE_ENVTEST is set but KUBEBUILDER_ASSETS is not")
		}
		return m.Run() // the envtest tests skip themselves
	}
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "sigs.k8s.io/cluster-api").Output()
	if err != nil {
		panic(err)
	}
	capi := strings.TrimSpace(string(out))
	env := &envtest.Environment{
		CRDDirectoryPaths: []string{
			filepath.Join("..", "..", "config", "crd"),
			filepath.Join("..", "..", "..", "deploy", "crd.yaml"),
			filepath.Join(capi, "core", "config", "crd", "bases"),
			filepath.Join(capi, "bootstrap", "kubeadm", "config", "crd", "bases"),
			filepath.Join(capi, "controlplane", "kubeadm", "config", "crd", "bases"),
		},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		panic(err)
	}
	defer func() { _ = env.Stop() }()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, clusterv1.AddToScheme, infrav1.AddToScheme} {
		if err := add(scheme); err != nil {
			panic(err)
		}
	}
	if k8s, err = client.New(cfg, client.Options{Scheme: scheme}); err != nil {
		panic(err)
	}
	// The reconciler runs as the shipped ServiceAccount with the shipped
	// ClusterRole, so a missing grant fails here.
	if err := installRBAC(k8s); err != nil {
		panic(err)
	}
	if provider, err = as(cfg, "capi-kairon-system", "capi-kairon-manager"); err != nil {
		panic(err)
	}
	if node, err = as(cfg, nodeAccount.Namespace, nodeAccount.Name); err != nil {
		panic(err)
	}
	return m.Run()
}

type fixture struct {
	t       *testing.T
	ns      string
	cluster *clusterv1.Cluster
	machine *clusterv1.Machine
	km      *infrav1.KaironMachine
	kc      *infrav1.KaironCluster
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	if k8s == nil {
		t.Skip("KUBEBUILDER_ASSETS not set")
	}
	ctx := context.Background()
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "t-"}}
	must(t, k8s.Create(ctx, namespace))
	ns := namespace.Name
	ref := func(kind, name string) clusterv1.ContractVersionedObjectReference {
		return clusterv1.ContractVersionedObjectReference{APIGroup: infrav1.GroupVersion.Group, Kind: kind, Name: name}
	}
	f := &fixture{t: t, ns: ns}
	f.cluster = &clusterv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: ns},
		Spec: clusterv1.ClusterSpec{InfrastructureRef: ref("KaironCluster", "c1")}}
	must(t, k8s.Create(ctx, f.cluster))
	f.machine = &clusterv1.Machine{ObjectMeta: metav1.ObjectMeta{Name: "c1-cp-0", Namespace: ns,
		Labels: map[string]string{clusterv1.ClusterNameLabel: "c1", clusterv1.MachineControlPlaneLabel: ""}},
		Spec: clusterv1.MachineSpec{ClusterName: "c1", FailureDomain: "rack-a",
			Bootstrap:         clusterv1.Bootstrap{DataSecretName: ptr.To("boot")},
			InfrastructureRef: ref("KaironMachine", "c1-cp-0")}}
	must(t, k8s.Create(ctx, f.machine))
	must(t, k8s.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "boot", Namespace: ns},
		Data: map[string][]byte{"format": []byte("cloud-config"), "value": []byte("## template: jinja\n#cloud-config\nruncmd:\n  - echo {{ ds.meta_data.local_hostname }}\n")}}))
	f.kc = &infrav1.KaironCluster{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: ns,
		OwnerReferences: []metav1.OwnerReference{{APIVersion: clusterv1.GroupVersion.String(), Kind: "Cluster", Name: "c1", UID: f.cluster.UID}}},
		Spec: infrav1.KaironClusterSpec{ControlPlaneEndpoint: infrav1.APIEndpoint{Host: "192.0.2.10", Port: 6443},
			FailureDomains: []clusterv1.FailureDomain{{Name: "rack-a", ControlPlane: ptr.To(true)}}}}
	must(t, k8s.Create(ctx, f.kc))
	f.km = &infrav1.KaironMachine{ObjectMeta: metav1.ObjectMeta{Name: "c1-cp-0", Namespace: ns,
		OwnerReferences: []metav1.OwnerReference{{APIVersion: clusterv1.GroupVersion.String(), Kind: "Machine", Name: "c1-cp-0", UID: f.machine.UID}}},
		Spec: infrav1.KaironMachineSpec{
			Image:             infrav1.Image{Source: &infrav1.ImageSource{HTTPURL: "https://images.example/node.qcow2", Format: "qcow2"}, Digest: "sha256:" + strings.Repeat("a", 64), DiskSize: "40Gi"},
			Resources:         infrav1.Resources{CPU: "2", Memory: "4Gi"},
			Network:           infrav1.Network{Mode: "tap", Bridge: "br0"},
			Backend:           "qemu",
			NodeSelector:      map[string]string{"disk": "ssd"},
			GuestAgent:        true,
			SSHAuthorizedKeys: []string{"ssh-ed25519 AAAA test"},
		}}
	must(t, k8s.Create(ctx, f.km))
	return f
}

func (f *fixture) infrastructureReady() {
	f.t.Helper()
	f.cluster.Status.Initialization.InfrastructureProvisioned = ptr.To(true)
	must(f.t, k8s.Status().Update(context.Background(), f.cluster))
}

// reconcile runs the reconciler a few times, as the watches would, and returns
// the resulting object.
func (f *fixture) reconcile() *infrav1.KaironMachine {
	f.t.Helper()
	r := &MachineReconciler{Client: provider, Scheme: scheme, Node: nodeAccount}
	key := types.NamespacedName{Namespace: f.ns, Name: f.km.Name}
	for range 3 {
		_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
		must(f.t, err)
	}
	km := &infrav1.KaironMachine{}
	if err := k8s.Get(context.Background(), key, km); client.IgnoreNotFound(err) != nil {
		f.t.Fatal(err)
	} else if apierrors.IsNotFound(err) {
		return nil
	}
	return km
}

func (f *fixture) vm() (*unstructured.Unstructured, error) {
	vm := &unstructured.Unstructured{}
	vm.SetGroupVersionKind(KaironMachineGVK)
	err := k8s.Get(context.Background(), types.NamespacedName{Namespace: f.ns, Name: f.km.Name}, vm)
	return vm, err
}

func (f *fixture) setVMStatus(phase string, ips ...any) {
	f.t.Helper()
	vm, err := f.vm()
	must(f.t, err)
	vm.Object["status"] = map[string]any{"phase": phase, "guestIPs": ips}
	must(f.t, k8s.Status().Update(context.Background(), vm))
}

func reason(conds []metav1.Condition) string {
	for _, c := range conds {
		if c.Type == clusterv1.ReadyCondition {
			return c.Reason
		}
	}
	return ""
}

func TestClusterProvisionedOnlyWithEndpoint(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r := &ClusterReconciler{Client: k8s}
	key := types.NamespacedName{Namespace: f.ns, Name: "c1"}
	f.kc.Spec.ControlPlaneEndpoint = infrav1.APIEndpoint{}
	must(t, k8s.Update(ctx, f.kc))
	get := func() *infrav1.KaironCluster {
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		must(t, err)
		_, err = r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		must(t, err)
		kc := &infrav1.KaironCluster{}
		must(t, k8s.Get(ctx, key, kc))
		return kc
	}
	kc := get()
	if ptr.Deref(kc.Status.Initialization.Provisioned, false) || reason(kc.Status.Conditions) != "WaitingForControlPlaneEndpoint" {
		t.Fatalf("without endpoint: %+v", kc.Status)
	}
	kc.Spec.ControlPlaneEndpoint = infrav1.APIEndpoint{Host: "192.0.2.10", Port: 6443}
	must(t, k8s.Update(ctx, kc))
	kc = get()
	if !ptr.Deref(kc.Status.Initialization.Provisioned, false) || len(kc.Status.FailureDomains) != 1 {
		t.Fatalf("with endpoint: %+v", kc.Status)
	}
}

func TestMachineLifecycle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	km := f.reconcile()
	if reason(km.Status.Conditions) != ReasonWaitingForCluster || !slices.Contains(km.Finalizers, infrav1.MachineFinalizer) {
		t.Fatalf("before infrastructure: %+v", km)
	}
	if _, err := f.vm(); !apierrors.IsNotFound(err) {
		t.Fatalf("VM created early: %v", err)
	}

	f.infrastructureReady()
	km = f.reconcile()
	vm, err := f.vm()
	if err != nil {
		t.Fatalf("no VM: %v; %+v", err, km.Status.Conditions)
	}
	if km.Spec.ProviderID != "kairon://"+f.ns+"/c1-cp-0" || ptr.Deref(km.Status.Initialization.Provisioned, false) {
		t.Fatalf("after create: %+v", km)
	}
	if !metav1.IsControlledBy(vm, km) || vm.GetLabels()[clusterv1.ClusterNameLabel] != "c1" {
		t.Errorf("metadata: %v %v", vm.GetOwnerReferences(), vm.GetLabels())
	}
	spec := vm.Object["spec"].(map[string]any)
	for path, want := range map[string]string{
		"powerState": "Running", "network.bridge": "br0", "resources.memory": "4Gi",
		"image.diskSize": "40Gi", "image.source.format": "qcow2", "runtime.backend": "qemu",
	} {
		if got, _, _ := unstructured.NestedString(spec, strings.Split(path, ".")...); got != want {
			t.Errorf("spec.%s = %q, want %q", path, got, want)
		}
	}
	selector, _, _ := unstructured.NestedStringMap(spec, "placement", "nodeSelector")
	if selector["disk"] != "ssd" || selector[corev1.LabelTopologyZone] != "rack-a" {
		t.Errorf("nodeSelector %v", selector)
	}

	f.setVMStatus("Running", "192.0.2.20", "fe80::1")
	km = f.reconcile()
	if !ptr.Deref(km.Status.Initialization.Provisioned, false) || reason(km.Status.Conditions) != clusterv1.ReadyReason {
		t.Fatalf("running: %+v", km.Status)
	}
	want := []clusterv1.MachineAddress{{Type: clusterv1.MachineInternalIP, Address: "192.0.2.20"}, {Type: clusterv1.MachineHostName, Address: "c1-cp-0"}}
	if !slices.Equal(km.Status.Addresses, want) {
		t.Errorf("addresses %v", km.Status.Addresses)
	}

	// Provisioned stays true; Ready follows the VM.
	f.setVMStatus("Stopped")
	km = f.reconcile()
	if !ptr.Deref(km.Status.Initialization.Provisioned, false) || reason(km.Status.Conditions) != ReasonNotRunning {
		t.Fatalf("stopped: %+v", km.Status)
	}

	// Deletion holds the KaironMachine until Kairon has removed the VM.
	vm, err = f.vm()
	must(t, err)
	vm.SetFinalizers([]string{"kairon.zyvor.dev/runtime-cleanup"})
	must(t, k8s.Update(ctx, vm))
	must(t, k8s.Delete(ctx, km))
	km = f.reconcile()
	if km == nil || reason(km.Status.Conditions) != ReasonDeleting {
		t.Fatalf("deleting: %+v", km)
	}
	vm, err = f.vm()
	must(t, err)
	if vm.GetDeletionTimestamp() == nil {
		t.Fatal("VM not deleted")
	}
	vm.SetFinalizers(nil)
	must(t, k8s.Update(ctx, vm))
	if km = f.reconcile(); km != nil {
		t.Fatalf("still there: %+v", km)
	}
}

func TestMachineNeverRecreatesAProvisionedVM(t *testing.T) {
	f := newFixture(t)
	f.infrastructureReady()
	f.reconcile()
	f.setVMStatus("Running")
	f.reconcile()
	vm, err := f.vm()
	must(t, err)
	must(t, k8s.Delete(context.Background(), vm))
	km := f.reconcile()
	if reason(km.Status.Conditions) != ReasonMachineMissing {
		t.Fatalf("%+v", km.Status)
	}
	if _, err := f.vm(); !apierrors.IsNotFound(err) {
		t.Fatalf("recreated: %v", err)
	}
}

func TestMachineLeavesAForeignVMAlone(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.infrastructureReady()
	foreign := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"image": map[string]any{"path": "/d"}, "resources": map[string]any{"cpu": "1", "memory": "1Gi"}}}}
	foreign.SetGroupVersionKind(KaironMachineGVK)
	foreign.SetNamespace(f.ns)
	foreign.SetName(f.km.Name)
	must(t, k8s.Create(ctx, foreign))
	km := f.reconcile()
	if reason(km.Status.Conditions) != ReasonNameConflict || km.Spec.ProviderID != "" {
		t.Fatalf("%+v", km)
	}
	must(t, k8s.Delete(ctx, km))
	if f.reconcile() != nil {
		t.Fatal("KaironMachine stuck")
	}
	if _, err := f.vm(); err != nil {
		t.Fatalf("foreign VM deleted: %v", err)
	}
}

func TestMachineReportsBadBootstrapDataAndPause(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.infrastructureReady()
	secret := &corev1.Secret{}
	must(t, k8s.Get(ctx, types.NamespacedName{Namespace: f.ns, Name: "boot"}, secret))
	secret.Data["value"] = []byte("#cloud-config\nntp: {enabled: true}\n")
	must(t, k8s.Update(ctx, secret))

	f.cluster.Spec.Paused = ptr.To(true)
	must(t, k8s.Update(ctx, f.cluster))
	km := f.reconcile()
	if len(km.Finalizers) != 0 || len(km.Status.Conditions) != 1 || km.Status.Conditions[0].Type != clusterv1.PausedCondition {
		t.Fatalf("paused: %+v", km)
	}
	f.cluster.Spec.Paused = ptr.To(false)
	must(t, k8s.Update(ctx, f.cluster))
	km = f.reconcile()
	if reason(km.Status.Conditions) != ReasonBootstrapInvalid {
		t.Fatalf("%+v", km.Status)
	}
	if _, err := f.vm(); !apierrors.IsNotFound(err) {
		t.Fatalf("VM created: %v", err)
	}
}

func TestCRDValidation(t *testing.T) {
	f := newFixture(t)
	for name, mutate := range map[string]func(*infrav1.KaironMachineSpec){
		"two images":         func(s *infrav1.KaironMachineSpec) { s.Image.Path = "/x" },
		"no image":           func(s *infrav1.KaironMachineSpec) { s.Image = infrav1.Image{} },
		"tap without bridge": func(s *infrav1.KaironMachineSpec) { s.Network.Bridge = "" },
		"user mode":          func(s *infrav1.KaironMachineSpec) { s.Network.Mode = "user" },
	} {
		tmpl := &infrav1.KaironMachineTemplate{ObjectMeta: metav1.ObjectMeta{GenerateName: "x-", Namespace: f.ns}}
		tmpl.Spec.Template.Spec = *f.km.Spec.DeepCopy()
		mutate(&tmpl.Spec.Template.Spec)
		if err := k8s.Create(context.Background(), tmpl); !apierrors.IsInvalid(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
