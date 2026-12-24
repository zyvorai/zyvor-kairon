// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/scheduler"
)

const (
	// DefaultDrainGuardImage only has to start and stay running.
	DefaultDrainGuardImage = "registry.k8s.io/pause:3.10"
	// DrainGuardOwnerName is the ConfigMap, shipped by the chart while drain
	// protection is enabled, that owns every guard Pod and budget: disabling
	// the feature or uninstalling deletes it and Kubernetes garbage
	// collects the guards, with no controller involved.
	DrainGuardOwnerName = "kairon-drain-guard"

	drainGuardPrefix = "kairon-drain-guard-"
	drainGuardSlow   = time.Minute
)

// DrainProtection makes `kubectl drain` wait for Machines. Drain only sees
// Pods, so each node holding a protected Machine gets a guard Pod with a
// PodDisruptionBudget allowing no disruption: the API server then refuses
// the eviction, with or without kairon-controller running. The guard is
// removed once no protected Machine is left on the node. Off by default.
// See docs/guides/node-drain.md.
type DrainProtection struct {
	Enabled bool
	// Namespace holds the guards and their owner ConfigMap.
	Namespace string
	// DefaultStrategy applies to Machines that set none. "" means none.
	DefaultStrategy   string
	Image             string
	PriorityClassName string
	// MaxParallel caps in-flight drain migrations per node.
	MaxParallel      int
	MinRetryInterval time.Duration
}

func (d DrainProtection) strategyFor(m model.Machine) string {
	return m.EvictionStrategy(d.DefaultStrategy)
}

func (d DrainProtection) maxParallel() int {
	if d.MaxParallel > 0 {
		return d.MaxParallel
	}
	return DefaultMaintenanceMaxParallel
}

func (d DrainProtection) minRetryInterval() time.Duration {
	if d.MinRetryInterval > 0 {
		return d.MinRetryInterval
	}
	return DefaultMaintenanceMinRetryInterval
}

func drainGuardID(node string) string {
	sum := sha256.Sum256([]byte(node))
	return hex.EncodeToString(sum[:8])
}

// holdsVMM reports whether m may still have a VMM that a drain would lose.
func holdsVMM(m model.Machine) bool {
	desired := m.DesiredPowerState()
	if !model.PowerStateFreesCapacity(desired) {
		return true
	}
	return m.Status.RuntimeID != "" && m.Status.Phase != desired
}

// drainHolds maps each node to the protected Machines keeping it, including
// both ends of a migration still in flight.
func (d DrainProtection) drainHolds(machines []model.Machine, migrations []model.MachineMigration) map[string][]model.Machine {
	holds := map[string][]model.Machine{}
	seen := map[string]bool{}
	add := func(node string, m model.Machine) {
		key := node + "/" + m.Namespace() + "/" + m.Metadata.Name
		if node != "" && !seen[key] {
			seen[key] = true
			holds[node] = append(holds[node], m)
		}
	}
	index := indexMachines(machines)
	for _, m := range machines {
		if d.strategyFor(m) != model.EvictionNone && holdsVMM(m) {
			add(m.Spec.NodeName, m)
		}
	}
	for _, mig := range migrations {
		if !isActiveMigrationPhase(mig.Status.Phase) {
			continue
		}
		m, ok := index[mig.Namespace()+"/"+mig.Spec.MachineName]
		if ok && d.strategyFor(m) != model.EvictionNone {
			add(mig.Status.SourceNode, m)
			add(mig.Status.TargetNode, m)
		}
	}
	return holds
}

// reconcileDrainProtection keeps one guard per node with protected Machines
// and, once such a node is cordoned, moves the Machines that asked for it.
func (c *Controller) reconcileDrainProtection(ctx context.Context, machines []model.Machine, nodes []model.Node, migrations []model.MachineMigration, nodeLoad map[string]scheduler.NodeLoad) {
	d := c.DrainProtection
	if !d.Enabled {
		return
	}
	pods, err := c.Kube.ListGuardPods(ctx, d.Namespace)
	if err != nil {
		c.Log.Error("drain protection: list guard pods failed", "error", err)
		return
	}
	budgets, err := c.Kube.ListGuardBudgets(ctx, d.Namespace)
	if err != nil {
		c.Log.Error("drain protection: list guard budgets failed", "error", err)
		return
	}
	podByName := map[string]kube.GuardPod{}
	for _, p := range pods {
		podByName[p.Metadata.Name] = p
	}
	budgetByName := map[string]bool{}
	for _, b := range budgets {
		budgetByName[b.Metadata.Name] = true
	}

	holds := d.drainHolds(machines, migrations)
	wanted := map[string]bool{}
	var held []model.Node
	for _, n := range nodes {
		if len(holds[n.Metadata.Name]) > 0 && n.Metadata.Annotations[model.AnnotationDrainProtection] != model.DrainProtectionDisabled {
			held = append(held, n)
			wanted[drainGuardPrefix+drainGuardID(n.Metadata.Name)] = true
		}
	}
	// Release first, so a drain waiting on an emptied node proceeds even if
	// guarding another node fails. Budget before Pod.
	for name := range budgetByName {
		if !wanted[name] {
			if err := c.Kube.DeletePodDisruptionBudget(ctx, d.Namespace, name); err != nil && !kube.IsNotFound(err) {
				c.Log.Error("drain protection: delete budget failed", "budget", name, "error", err)
			}
		}
	}
	for name, p := range podByName {
		if !wanted[name] && p.Metadata.DeletionTimestamp == nil {
			if err := c.Kube.DeletePod(ctx, d.Namespace, name); err != nil && !kube.IsNotFound(err) {
				c.Log.Error("drain protection: delete guard pod failed", "pod", name, "error", err)
				continue
			}
			c.Log.Info("drain protection: released node", "node", p.Metadata.Annotations[model.AnnotationDrainNode])
		}
	}
	if len(held) == 0 {
		return
	}

	owner, err := c.Kube.GetConfigMap(ctx, d.Namespace, DrainGuardOwnerName)
	if err != nil {
		c.Log.Error("drain protection: cannot read the guard owner ConfigMap; no new guards", "configMap", DrainGuardOwnerName, "error", err)
		return
	}
	var states []*BudgetState
	disruption, err := c.Kube.ListMachineDisruptionBudgets(ctx)
	budgetsKnown := err == nil || kube.IsNotFound(err)
	if budgetsKnown {
		states, err = LoadBudgetStates(disruption, machines, migrations)
		budgetsKnown = err == nil
	}
	if !budgetsKnown {
		c.Log.Error("drain protection: machine disruption budgets unavailable; not migrating", "error", err)
	}
	inFlight := map[string]model.MachineMigration{}
	for _, mig := range migrations {
		if !cordonEvacuateTerminal(mig.Status.Phase) {
			inFlight[mig.Namespace()+"/"+mig.Spec.MachineName] = mig
		}
	}

	for _, n := range held {
		node := n.Metadata.Name
		name := drainGuardPrefix + drainGuardID(node)
		// Budget before Pod: a Running Pod is never without one.
		if !budgetByName[name] {
			if err := c.Kube.CreatePodDisruptionBudget(ctx, d.Namespace, d.guardBudget(node, owner)); err != nil && !kube.IsConflict(err) {
				c.Log.Error("drain protection: create budget failed", "node", node, "error", err)
				continue
			}
		}
		pod, exists := podByName[name]
		switch {
		case !exists:
			if err := c.Kube.CreatePod(ctx, d.Namespace, d.guardPod(node, owner)); err != nil && !kube.IsConflict(err) {
				c.Log.Error("drain protection: create guard pod failed; node is NOT protected", "node", node, "error", err)
				c.recordNodeEvent(ctx, n, "DrainUnprotected", "cannot create the drain guard Pod: "+err.Error(), "Warning")
				continue
			}
			c.Log.Info("drain protection: guarding node", "node", node)
			continue
		case pod.Metadata.DeletionTimestamp != nil:
			continue
		case pod.Status.Phase == "Failed" || pod.Status.Phase == "Succeeded":
			// Recreated next tick.
			if err := c.Kube.DeletePod(ctx, d.Namespace, name); err != nil && !kube.IsNotFound(err) {
				c.Log.Error("drain protection: delete finished guard pod failed", "node", node, "error", err)
			}
			continue
		}
		var parts []string
		// The API server ignores budgets for a Pending Pod.
		if pod.Status.Phase == "Pending" && !pod.Metadata.CreationTimestamp.IsZero() && time.Since(pod.Metadata.CreationTimestamp) > drainGuardSlow {
			parts = append(parts, "NOT protected: the guard Pod is still Pending (check its image and events)")
		}
		if n.Spec.Unschedulable {
			parts = append(parts, c.evictFromNode(ctx, n, holds[node], machines, nodes, inFlight, states, budgetsKnown, nodeLoad)...)
		}
		c.setDrainStatus(ctx, n, pod, strings.Join(parts, "; "))
	}
}

// evictFromNode starts the migrations a cordoned node's Machines asked for
// and returns one line per Machine saying why it is still there.
func (c *Controller) evictFromNode(ctx context.Context, n model.Node, held, machines []model.Machine, nodes []model.Node, inFlight map[string]model.MachineMigration, states []*BudgetState, budgetsKnown bool, nodeLoad map[string]scheduler.NodeLoad) []string {
	d := c.DrainProtection
	node := n.Metadata.Name
	sort.Slice(held, func(i, j int) bool {
		return held[i].Namespace()+"/"+held[i].Metadata.Name < held[j].Namespace()+"/"+held[j].Metadata.Name
	})
	parallel := 0
	for _, mig := range inFlight {
		if strings.HasPrefix(mig.Metadata.Name, "drain-"+node+"-") {
			parallel++
		}
	}
	now := time.Now().UTC()
	var lines []string
	for _, m := range held {
		key := m.Namespace() + "/" + m.Metadata.Name
		say := func(why string) { lines = append(lines, key+": "+why) }
		strategy := d.strategyFor(m)
		if _, ok := inFlight[key]; ok {
			say("migrating")
			continue
		}
		if m.Metadata.DeletionTimestamp != nil {
			say("being deleted")
			continue
		}
		if model.PowerStateFreesCapacity(m.DesiredPowerState()) {
			say("stopping")
			continue
		}
		if model.MaintenanceRequested(n) {
			say("handled by node maintenance")
			continue
		}
		if strategy == model.EvictionBlock {
			say("eviction strategy block; stop or move it yourself")
			continue
		}
		if strategy == model.EvictionLive && maintenanceStrategyFor(m, "live") != "live" {
			say("cannot live migrate (backend or passthrough devices); stop it or use strategy cold")
			continue
		}
		if at, ok := m.Metadata.Annotations[model.AnnotationEvictionAttemptedAt]; ok {
			if t, err := time.Parse(time.RFC3339, at); err == nil && now.Sub(t) < d.minRetryInterval() {
				say("waiting to retry")
				continue
			}
		}
		if !budgetsKnown {
			say("MachineDisruptionBudgets unavailable")
			continue
		}
		target, err := c.migrationTarget(ctx, m, "", strategy, nodes, machines, nodeLoad)
		if err != nil {
			say("no eligible target node: " + err.Error())
			continue
		}
		if parallel >= d.maxParallel() {
			say("queued")
			continue
		}
		if blocker := AdmitDisruption(states, m); blocker != "" {
			say(blocker)
			continue
		}
		migration := model.MachineMigration{
			TypeMeta: model.TypeMeta{APIVersion: model.APIVersion, Kind: model.KindMachineMigration},
			Metadata: model.ObjectMeta{Name: "drain-" + node + "-" + m.Metadata.Name + "-" + now.Format("20060102-150405"), Namespace: m.Namespace()},
			Spec:     model.MachineMigrationSpec{MachineName: m.Metadata.Name, Strategy: strategy},
		}
		patch := map[string]any{"metadata": map[string]any{"annotations": map[string]string{
			model.AnnotationEvictionAttemptedAt: now.Format(time.RFC3339),
		}}}
		if err := c.Kube.PatchMachine(ctx, m.Namespace(), m.Metadata.Name, patch); err != nil {
			c.Log.Error("drain protection: patch attempt annotation failed", "machine", key, "error", err)
		}
		if _, err := c.Kube.CreateMachineMigration(ctx, m.Namespace(), migration); err != nil {
			c.Log.Error("drain protection: create machine migration failed", "machine", key, "error", err)
			say("could not create a migration")
			continue
		}
		c.Log.Info("drain protection: created machine migration", "machine", key, "node", node, "target", target, "strategy", strategy)
		scheduler.Reserve(nodeLoad, target, m)
		parallel++
		say("migrating")
	}
	return lines
}

// setDrainStatus records on the guard Pod, and as a Node Event, what holds
// the node, when that changes.
func (c *Controller) setDrainStatus(ctx context.Context, n model.Node, pod kube.GuardPod, status string) {
	const maxStatus = 900
	if len(status) > maxStatus {
		status = strings.ToValidUTF8(status[:maxStatus], "") + " ..."
	}
	if pod.Metadata.Annotations[model.AnnotationDrainStatus] == status {
		return
	}
	var value any
	if status != "" {
		value = status
	}
	patch := map[string]any{"metadata": map[string]any{"annotations": map[string]any{model.AnnotationDrainStatus: value}}}
	if err := c.Kube.PatchPod(ctx, c.DrainProtection.Namespace, pod.Metadata.Name, patch); err != nil {
		c.Log.Error("drain protection: patch guard status failed", "node", n.Metadata.Name, "error", err)
		return
	}
	if status != "" {
		c.recordNodeEvent(ctx, n, "DrainWaiting", fmt.Sprintf("drain is waiting for Machines: %s", status), "Warning")
	}
}

func (d DrainProtection) guardMeta(node string, owner model.ConfigMap) map[string]any {
	id := drainGuardID(node)
	return map[string]any{
		"name":        drainGuardPrefix + id,
		"namespace":   d.Namespace,
		"labels":      map[string]string{model.LabelDrainGuard: id},
		"annotations": map[string]string{model.AnnotationDrainNode: node},
		// controller: true is what lets `kubectl drain` treat the Pod as
		// managed instead of demanding --force.
		"ownerReferences": []map[string]any{{
			"apiVersion": "v1", "kind": "ConfigMap", "name": DrainGuardOwnerName,
			"uid": owner.Metadata.UID, "controller": true,
		}},
	}
}

func (d DrainProtection) guardBudget(node string, owner model.ConfigMap) map[string]any {
	return map[string]any{
		"apiVersion": "policy/v1", "kind": "PodDisruptionBudget",
		"metadata": d.guardMeta(node, owner),
		// An integer minAvailable needs no scale lookup on the owner.
		"spec": map[string]any{
			"minAvailable": 1,
			"selector":     map[string]any{"matchLabels": map[string]string{model.LabelDrainGuard: drainGuardID(node)}},
		},
	}
}

func (d DrainProtection) guardPod(node string, owner model.ConfigMap) map[string]any {
	image := d.Image
	if image == "" {
		image = DefaultDrainGuardImage
	}
	spec := map[string]any{
		// Bound directly: the node is usually cordoned by the time a
		// replacement is needed.
		"nodeName":                      node,
		"tolerations":                   []map[string]any{{"operator": "Exists"}},
		"automountServiceAccountToken":  false,
		"enableServiceLinks":            false,
		"terminationGracePeriodSeconds": 1,
		"securityContext": map[string]any{
			"runAsNonRoot": true, "runAsUser": 65535,
			"seccompProfile": map[string]any{"type": "RuntimeDefault"},
		},
		"containers": []map[string]any{{
			"name": "guard", "image": image,
			"securityContext": map[string]any{
				"allowPrivilegeEscalation": false,
				"readOnlyRootFilesystem":   true,
				"capabilities":             map[string]any{"drop": []string{"ALL"}},
			},
		}},
	}
	if d.PriorityClassName != "" {
		spec["priorityClassName"] = d.PriorityClassName
	}
	return map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": d.guardMeta(node, owner), "spec": spec}
}
