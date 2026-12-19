// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"strings"
	"testing"
)

func mkNode(name, providerID string, labels map[string]string) cloudNode {
	var n cloudNode
	n.Metadata.Name = name
	n.Metadata.Labels = labels
	n.Spec.ProviderID = providerID
	return n
}

func TestCloudProviderDetection(t *testing.T) {
	cases := []struct {
		name string
		n    cloudNode
		want string
	}{
		{"aws providerID", mkNode("a", "aws:///us-east-1a/i-0abc", nil), "aws"},
		{"eks label", mkNode("a", "", map[string]string{"eks.amazonaws.com/nodegroup": "kvm"}), "aws"},
		{"gce providerID", mkNode("a", "gce://proj/us-central1-a/n", nil), "gcp"},
		{"gke label", mkNode("a", "", map[string]string{"cloud.google.com/gke-nodepool": "kvm"}), "gcp"},
		{"azure providerID", mkNode("a", "azure:///subscriptions/x", nil), "azure"},
		{"aks label", mkNode("a", "", map[string]string{"kubernetes.azure.com/agentpool": "kvm"}), "azure"},
		{"k3s", mkNode("a", "k3s://a", map[string]string{"node.kubernetes.io/instance-type": "k3s"}), ""},
		{"bare", mkNode("a", "", nil), ""},
	}
	for _, c := range cases {
		if got := cloudProvider(c.n); got != c.want {
			t.Errorf("%s: provider = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestCloudNodeChecksSilentOffCloud(t *testing.T) {
	if got := cloudNodeChecks([]cloudNode{mkNode("a", "k3s://a", nil)}); got != nil {
		t.Fatalf("expected no checks off cloud, got %+v", got)
	}
}

func TestCloudNodeChecksReportsNodeAndWarnsWithoutKVMLabel(t *testing.T) {
	labels := map[string]string{
		"eks.amazonaws.com/nodegroup":      "kvm",
		"node.kubernetes.io/instance-type": "c8i.2xlarge",
		"kairon.zyvor.dev/capable":         "true",
		"topology.kubernetes.io/zone":      "us-east-1a",
	}
	checks := cloudNodeChecks([]cloudNode{mkNode("ip-10-0-0-1", "aws:///us-east-1a/i-1", labels)})
	var node, kvm *doctorCheck
	for i := range checks {
		switch checks[i].Name {
		case "Cloud node ip-10-0-0-1":
			node = &checks[i]
		case "Cloud KVM nodes":
			kvm = &checks[i]
		}
	}
	if node == nil || node.Status != checkWarn || !strings.Contains(node.Detail, "aws") || !strings.Contains(node.Detail, "c8i.2xlarge") || !strings.Contains(node.Hint, "/dev/kvm") {
		t.Fatalf("node check = %+v", node)
	}
	if kvm == nil || kvm.Status != checkWarn {
		t.Fatalf("expected a no-KVM-node warning, got %+v", checks)
	}
}

func TestCloudNodeChecksWithKVMLabelIsInfoOnly(t *testing.T) {
	labels := map[string]string{
		"cloud.google.com/gke-nodepool":    "kvm",
		"node.kubernetes.io/instance-type": "n2-standard-8",
		"kairon.zyvor.dev/capable":         "true",
		"kairon.zyvor.dev/kvm":             "true",
	}
	checks := cloudNodeChecks([]cloudNode{mkNode("gke-1", "gce://p/z/gke-1", labels)})
	for _, c := range checks {
		if c.Status == checkWarn || c.Status == checkFail {
			t.Fatalf("unexpected %s: %+v", c.Status, c)
		}
	}
	if len(checks) != 2 || !strings.Contains(checks[0].Detail, "gcp x1 (GKE)") {
		t.Fatalf("checks = %+v", checks)
	}
	if !strings.Contains(checks[1].Detail, "n2-standard-8") || !strings.Contains(checks[1].Detail, "not reported by the node agent") {
		t.Fatalf("node detail = %q", checks[1].Detail)
	}
}

func TestCloudNodeChecksWarnsWhenNoCapableNode(t *testing.T) {
	checks := cloudNodeChecks([]cloudNode{mkNode("aks-1", "azure:///x", map[string]string{"kubernetes.azure.com/agentpool": "np"})})
	last := checks[len(checks)-1]
	if last.Name != "Cloud KVM nodes" || last.Status != checkWarn || !strings.Contains(last.Hint, "kairon.zyvor.dev/capable=true") {
		t.Fatalf("last = %+v", last)
	}
}
