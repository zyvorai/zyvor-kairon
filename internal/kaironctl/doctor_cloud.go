// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

const cloudDoc = "docs/guides/cloud-deployment.md"

// kvmPoolLabel marks a node pool the operator provisioned for KVM guests
// (nested virtualization or bare metal). It is set by whoever creates the pool
// (docs/guides/cloud-deployment.md); nothing probes /dev/kvm to set it.
const kvmPoolLabel = "kairon.zyvor.dev/kvm"

// cloudNode is the slice of a Kubernetes Node the cloud checks read.
type cloudNode struct {
	Metadata struct {
		Name   string            `json:"name"`
		Labels map[string]string `json:"labels"`
	} `json:"metadata"`
	Spec struct {
		ProviderID string `json:"providerID"`
	} `json:"spec"`
}

// cloudProvider names the cloud a node runs on, from its providerID and the
// labels the managed-Kubernetes node images set. Empty means not recognised
// (bare metal, kind, or k3s without a cloud controller).
func cloudProvider(n cloudNode) string {
	id := n.Spec.ProviderID
	switch {
	case strings.HasPrefix(id, "aws://"):
		return "aws"
	case strings.HasPrefix(id, "gce://"):
		return "gcp"
	case strings.HasPrefix(id, "azure://"):
		return "azure"
	}
	for k := range n.Metadata.Labels {
		switch {
		case strings.HasPrefix(k, "eks.amazonaws.com/"):
			return "aws"
		case strings.HasPrefix(k, "cloud.google.com/gke-"):
			return "gcp"
		case strings.HasPrefix(k, "kubernetes.azure.com/"):
			return "azure"
		}
	}
	return ""
}

// managedService names the managed Kubernetes product when the labels show one.
func managedService(n cloudNode) string {
	for k := range n.Metadata.Labels {
		switch {
		case strings.HasPrefix(k, "eks.amazonaws.com/"):
			return "EKS"
		case strings.HasPrefix(k, "cloud.google.com/gke-"):
			return "GKE"
		case strings.HasPrefix(k, "kubernetes.azure.com/"):
			return "AKS"
		}
	}
	return ""
}

func instanceType(n cloudNode) string {
	for _, k := range []string{"node.kubernetes.io/instance-type", "beta.kubernetes.io/instance-type"} {
		if v := n.Metadata.Labels[k]; v != "" {
			return v
		}
	}
	return ""
}

func hasKVMPoolLabel(n cloudNode) bool { return n.Metadata.Labels[kvmPoolLabel] == "true" }

func isCapable(n cloudNode) bool { return n.Metadata.Labels[model.CapableLabel] == "true" }

const kvmRemediation = "put kairon-node on a pool with /dev/kvm (nested-virtualization instance family or bare metal), " +
	"label it " + kvmPoolLabel + "=true, and confirm on the node with `ls -l /dev/kvm`; see " + cloudDoc

// cloudNodeChecks turns the node list into doctor checks. It returns nothing
// when no node is recognised as running on a cloud, so self-managed clusters
// see the same output as before. It reads labels only: the node agent does not
// publish /dev/kvm, so presence is reported as the operator's pool label (a
// claim, not a probe) and the hint says how to confirm it on the node.
func cloudNodeChecks(nodes []cloudNode) []doctorCheck {
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Metadata.Name < nodes[j].Metadata.Name })
	counts := map[string]int{}
	managed := map[string]bool{}
	for _, n := range nodes {
		if p := cloudProvider(n); p != "" {
			counts[p]++
			if m := managedService(n); m != "" {
				managed[m] = true
			}
		}
	}
	if len(counts) == 0 {
		return nil
	}
	var provs []string
	for p, c := range counts {
		provs = append(provs, fmt.Sprintf("%s x%d", p, c))
	}
	sort.Strings(provs)
	detail := strings.Join(provs, ", ")
	if len(managed) > 0 {
		var ms []string
		for m := range managed {
			ms = append(ms, m)
		}
		sort.Strings(ms)
		detail += " (" + strings.Join(ms, ", ") + ")"
	}
	checks := []doctorCheck{{Name: "Cloud provider", Status: checkInfo, Detail: detail}}

	capable, kvm := 0, 0
	for _, n := range nodes {
		if cloudProvider(n) == "" {
			continue
		}
		if hasKVMPoolLabel(n) {
			kvm++
		}
		if !isCapable(n) {
			continue
		}
		capable++
		it := instanceType(n)
		if it == "" || it == "k3s" {
			it = "unknown (no cloud instance-type label)"
		}
		d := fmt.Sprintf("provider %s, instance type %s", cloudProvider(n), it)
		if z := n.Metadata.Labels["topology.kubernetes.io/zone"]; z != "" {
			d += ", zone " + z
		}
		c := doctorCheck{Name: "Cloud node " + n.Metadata.Name, Status: checkInfo}
		if hasKVMPoolLabel(n) {
			c.Detail = d + "; pool label " + kvmPoolLabel + "=true (/dev/kvm is not reported by the node agent)"
			c.Hint = "confirm on the node: ls -l /dev/kvm (see " + cloudDoc + ")"
		} else {
			c.Status = checkWarn
			c.Detail = d + "; no " + kvmPoolLabel + "=true label, so nothing says this node has /dev/kvm"
			c.Hint = kvmRemediation
		}
		checks = append(checks, c)
	}
	switch {
	case capable == 0:
		checks = append(checks, doctorCheck{Name: "Cloud KVM nodes", Status: checkWarn,
			Detail: "cloud nodes found but none carries " + model.CapableLabel + "=true",
			Hint:   kvmRemediation + "; then kubectl label node <name> " + model.CapableLabel + "=true"})
	case kvm == 0:
		checks = append(checks, doctorCheck{Name: "Cloud KVM nodes", Status: checkWarn,
			Detail: "no node carries " + kvmPoolLabel + "=true; Machines will not start on nodes without /dev/kvm",
			Hint:   kvmRemediation})
	}
	return checks
}

// checkCloud adds the cloud provider and KVM checks. A node list the identity
// cannot read is already reported by the Capable nodes check, so it is silent here.
func checkCloud(ctx context.Context, kc *kube.Client, rep *doctorReport) {
	var nl struct {
		Items []cloudNode `json:"items"`
	}
	if err := kubeGetJSON(ctx, kc, "/api/v1/nodes", &nl); err != nil {
		return
	}
	for _, c := range cloudNodeChecks(nl.Items) {
		rep.add(c)
	}
}
