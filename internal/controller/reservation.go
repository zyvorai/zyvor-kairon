// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/scheduler"
)

const (
	// ReservationOwnerName is the ConfigMap, shipped by the chart while
	// capacity reservation is enabled, that owns every placeholder Pod:
	// disabling or uninstalling deletes it and Kubernetes garbage collects
	// them.
	ReservationOwnerName = "kairon-reservations"
	// DefaultReservationPriorityClass is high enough that ordinary workloads
	// cannot preempt a placeholder, and below kubelet's critical threshold,
	// so admitting one never evicts another Pod.
	DefaultReservationPriorityClass = "kairon-machine-reservation"

	reservationPrefix = "kairon-reserve-"
	// reservationRetry spaces out retries after kubelet rejects one.
	reservationRetry = 30 * time.Second
	// reservationMaxChunks bounds the Pods one Machine can be split into.
	reservationMaxChunks = 4
)

// CapacityReservation shows Machines to kube-scheduler: Kairon's VMs run
// outside any Pod, so each gets a placeholder Pod on its node requesting the
// same CPU and memory. Kairon's own accounting ignores these Pods. See
// docs/guides/node-capacity.md.
type CapacityReservation struct {
	Enabled bool
	// Namespace holds the placeholders and their owner ConfigMap. It is set
	// even when disabled, so leftovers are never counted twice.
	Namespace         string
	Image             string
	PriorityClassName string
}

// tickUsage is what one reconcile pass knows beyond the Machines.
type tickUsage struct {
	pods       []model.Pod // workload Pods, placeholders excluded
	sessions   []model.AgentSession
	migrations []model.MachineMigration
	err        error
}

func (c *Controller) readUsage(ctx context.Context) tickUsage {
	pods, err := c.Kube.ListCapacityPods(ctx)
	if err != nil && !kube.IsNotFound(err) {
		c.Log.Error("list pods failed; nothing new will be placed", "error", err)
		return tickUsage{err: err}
	}
	return tickUsage{pods: scheduler.WorkloadPods(pods, c.Reservation.Namespace)}
}

// withSessions adds the agent sessions holding a VM, as Machines of their
// size. They have no status, so no planner picks them to move.
func withSessions(machines []model.Machine, sessions []model.AgentSession) []model.Machine {
	out := append([]model.Machine(nil), machines...)
	for _, s := range sessions {
		if s.Active() {
			out = append(out, model.AgentSessionMachine(s))
		}
	}
	return out
}

type reservation struct {
	key, node string
	cpuMilli  int64
	memoryMiB uint64
}

// wantedReservations lists what each node must show as taken. Unlike
// Kairon's own placement accounting it keeps a Machine that is stopping
// until its VM is really gone.
func wantedReservations(machines []model.Machine, nodes []model.Node, migrations []model.MachineMigration, sessions []model.AgentSession) []reservation {
	byNode := make(map[string]model.Node, len(nodes))
	for _, n := range nodes {
		byNode[n.Metadata.Name] = n
	}
	wanted := map[string]reservation{}
	add := func(kind, nodeName string, m model.Machine) {
		n, ok := byNode[nodeName]
		if !ok || vmOnlyNode(n) {
			return
		}
		cpu, mem := scheduler.ReservationSize(m, n)
		if cpu <= 0 && mem == 0 {
			return
		}
		key := nodeName + "/" + kind + "/" + m.Namespace() + "/" + m.Metadata.Name
		wanted[key] = reservation{key: key, node: nodeName, cpuMilli: cpu, memoryMiB: mem}
	}
	index := indexMachines(machines)
	for _, m := range machines {
		holds := holdsVMM(m)
		if m.Metadata.DeletionTimestamp != nil {
			holds = m.Status.RuntimeID != ""
		}
		if m.AwaitingRestart() && !m.RestartAdmitted() {
			holds = false
		}
		if holds && m.Spec.NodeName != "" {
			add(model.KindMachine, m.Spec.NodeName, m)
		}
	}
	for _, mig := range migrations {
		if m, ok := index[mig.Namespace()+"/"+mig.Spec.MachineName]; ok {
			for _, node := range scheduler.MigrationExtraNodes(m, mig) {
				add(model.KindMachine, node, m)
			}
		}
	}
	for _, s := range sessions {
		if s.Active() {
			add(model.KindAgentSession, s.Spec.NodeName, model.AgentSessionMachine(s))
		}
	}
	out := make([]reservation, 0, len(wanted))
	for _, r := range wanted {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

// vmOnlyNode reports a node with no kubelet to run a Pod (macOS hosts).
func vmOnlyNode(n model.Node) bool {
	for _, t := range n.Spec.Taints {
		if t.Key == model.TaintVMOnly {
			return true
		}
	}
	return false
}

func reservationID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

// reconcileCapacityReservations makes the placeholders match the Machines.
// It only ever creates and deletes its own Pods: a node with no room left is
// filled as far as it goes, and no VM or workload Pod is touched.
func (c *Controller) reconcileCapacityReservations(ctx context.Context, machines []model.Machine, nodes []model.Node, migrations []model.MachineMigration, sessions []model.AgentSession) {
	r := c.Reservation
	if !r.Enabled {
		return
	}
	pods, err := c.Kube.ListReservationPods(ctx, r.Namespace)
	if err != nil {
		c.Log.Error("capacity reservation: list placeholders failed", "error", err)
		return
	}
	wanted := wantedReservations(machines, nodes, migrations, sessions)
	isWanted := map[string]bool{}
	for _, w := range wanted {
		isWanted[w.key] = true
	}
	live := map[string][]model.Pod{}
	names := map[string]bool{}
	backoff := map[string]bool{}
	del := func(p model.Pod) bool {
		if err := c.Kube.DeletePod(ctx, r.Namespace, p.Metadata.Name); err != nil && !kube.IsNotFound(err) {
			c.Log.Error("capacity reservation: delete placeholder failed", "pod", p.Metadata.Name, "error", err)
			return false
		}
		return true
	}
	for _, p := range pods {
		names[p.Metadata.Name] = true
		key := p.Metadata.Annotations[model.AnnotationReservationFor]
		switch {
		case p.Metadata.DeletionTimestamp != nil:
		case p.Terminated():
			// Rejected by kubelet, or evicted: it reserves nothing.
			if isWanted[key] && time.Since(p.Metadata.CreationTimestamp) < reservationRetry {
				backoff[key] = true
				continue
			}
			del(p)
		case !isWanted[key]:
			del(p)
		default:
			live[key] = append(live[key], p)
		}
	}

	byNode := map[string]model.Node{}
	for _, n := range nodes {
		byNode[n.Metadata.Name] = n
	}
	// Without the Pods there is no knowing what room is left: keep what is
	// there.
	if c.usage.err != nil {
		return
	}
	used := scheduler.BuildNodeLoad(nil, c.usage.pods)
	take := func(node string, cpu int64, mib uint64) {
		l := used[node]
		l.CPUMilli += cpu
		l.MemoryMiB += mib
		used[node] = l
	}
	size := func(list []model.Pod) (cpu int64, mib uint64) {
		for _, p := range list {
			c, b := p.EffectiveRequests()
			cpu += c
			mib += uint64(b >> 20)
		}
		return cpu, mib
	}
	// Shrink first (a resize down, or a lower overcommit), so the room is
	// there for everyone else. A cordoned node takes no new Pods, so what it
	// has stays.
	for _, w := range wanted {
		cpu, mib := size(live[w.key])
		oversize := cpu > w.cpuMilli || mib > w.memoryMiB
		fragmented := len(live[w.key]) >= reservationMaxChunks && (cpu < w.cpuMilli || mib < w.memoryMiB)
		if (oversize || fragmented) && !byNode[w.node].Spec.Unschedulable {
			var kept []model.Pod
			for _, p := range live[w.key] {
				if !del(p) {
					kept = append(kept, p)
				}
			}
			live[w.key] = kept
			cpu, mib = size(kept)
			// kubelet counts the old Pod until it is gone; replace it on
			// the next pass.
			backoff[w.key] = true
		}
		take(w.node, cpu, mib)
	}

	var owner *model.ConfigMap
	for _, w := range wanted {
		n := byNode[w.node]
		// A drain evicts placeholders; putting them back would keep drain
		// tools that wait for an empty node from ever finishing.
		if n.Spec.Unschedulable || backoff[w.key] {
			continue
		}
		haveCPU, haveMem := size(live[w.key])
		cpu := max(w.cpuMilli-haveCPU, 0)
		mib := w.memoryMiB - min(haveMem, w.memoryMiB)
		if allocCPU, allocMem, ok := scheduler.Allocatable(n); ok {
			// kubelet rejects a Pod that does not fit, so ask only for what
			// is left. On a node already full this leaves nothing to do, and
			// the rest is added as Pods finish.
			cpu = min(cpu, max(allocCPU-used[w.node].CPUMilli, 0))
			mib = min(mib, allocMem-min(used[w.node].MemoryMiB, allocMem))
		}
		if cpu == 0 && mib == 0 {
			continue
		}
		if owner == nil {
			cm, err := c.Kube.GetConfigMap(ctx, r.Namespace, ReservationOwnerName)
			if err != nil {
				c.Log.Error("capacity reservation: cannot read the owner ConfigMap; kube-scheduler does not see new Machines", "configMap", ReservationOwnerName, "error", err)
				return
			}
			owner = &cm
		}
		id := reservationID(w.key)
		name := ""
		for i := 0; name == "" || names[name]; i++ {
			name = reservationPrefix + id + "-" + strconv.Itoa(i)
		}
		if err := c.Kube.CreatePod(ctx, r.Namespace, r.pod(name, id, w, cpu, mib, *owner)); err != nil {
			if !kube.IsConflict(err) {
				c.Log.Error("capacity reservation: create placeholder failed; kube-scheduler does not see this Machine", "node", w.node, "for", w.key, "error", err)
				if n, ok := byNode[w.node]; ok && !c.reservationFailed[w.key] {
					c.recordNodeEvent(ctx, n, "CapacityNotReserved", fmt.Sprintf("cannot reserve capacity for %s: %v", w.key, err), "Warning")
				}
				if c.reservationFailed == nil {
					c.reservationFailed = map[string]bool{}
				}
				c.reservationFailed[w.key] = true
			}
			continue
		}
		delete(c.reservationFailed, w.key)
		names[name] = true
		take(w.node, cpu, mib)
	}
}

func (r CapacityReservation) pod(name, id string, w reservation, cpuMilli int64, memoryMiB uint64, owner model.ConfigMap) map[string]any {
	image := r.Image
	if image == "" {
		image = DefaultDrainGuardImage
	}
	requests := map[string]any{}
	if cpuMilli > 0 {
		requests["cpu"] = strconv.FormatInt(cpuMilli, 10) + "m"
	}
	if memoryMiB > 0 {
		requests["memory"] = strconv.FormatUint(memoryMiB, 10) + "Mi"
	}
	spec := map[string]any{
		// Bound directly: the VM is already on this node.
		"nodeName":                      w.node,
		"tolerations":                   []map[string]any{{"operator": "Exists"}},
		"automountServiceAccountToken":  false,
		"enableServiceLinks":            false,
		"terminationGracePeriodSeconds": 1,
		"securityContext": map[string]any{
			"runAsNonRoot": true, "runAsUser": 65535,
			"seccompProfile": map[string]any{"type": "RuntimeDefault"},
		},
		"containers": []map[string]any{{
			"name": "reserve", "image": image,
			"resources": map[string]any{"requests": requests},
			"securityContext": map[string]any{
				"allowPrivilegeEscalation": false,
				"readOnlyRootFilesystem":   true,
				"capabilities":             map[string]any{"drop": []string{"ALL"}},
			},
		}},
	}
	if r.PriorityClassName != "" {
		spec["priorityClassName"] = r.PriorityClassName
	}
	return map[string]any{"apiVersion": "v1", "kind": "Pod", "spec": spec, "metadata": map[string]any{
		"name": name, "namespace": r.Namespace,
		"labels": map[string]string{model.LabelCapacityReservation: id},
		"annotations": map[string]string{
			model.AnnotationReservationFor:                   w.key,
			"cluster-autoscaler.kubernetes.io/safe-to-evict": "false",
		},
		// controller: true lets `kubectl drain` evict it without --force.
		"ownerReferences": []map[string]any{{
			"apiVersion": "v1", "kind": "ConfigMap", "name": ReservationOwnerName,
			"uid": owner.Metadata.UID, "controller": true,
		}},
	}}
}
