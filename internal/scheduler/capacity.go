// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package scheduler

import (
	"fmt"
	"math"
	"strconv"

	"github.com/zyvorai/kairon/internal/model"
)

// MaxMemoryOvercommitRatio caps model.AnnotationMemoryOvercommitRatio.
const MaxMemoryOvercommitRatio = 4.0

// MaxCPUOvercommitRatio caps model.AnnotationCPUOvercommitRatio.
const MaxCPUOvercommitRatio = 8.0

// NodeLoad tracks per-node placement pressure for one reconcile pass:
// Machine count (legacy signal) plus requested CPU/memory so simultaneous
// placements cannot overcommit a node's allocatable capacity. CPUMilli,
// MemoryMiB and GuaranteedMemoryMiB cover Pods and Machines together.
type NodeLoad struct {
	Count     int
	CPUMilli  int64
	MemoryMiB uint64
	// GuaranteedMemoryMiB counts elastic-memory Machines at their minimum
	// and every other Machine at its full memory.
	GuaranteedMemoryMiB uint64
	// PodCPUMilli and PodMemoryMiB are the Pods' share of the totals.
	PodCPUMilli  int64
	PodMemoryMiB uint64
	// DedicatedCPUMilli is the cpuPinning Machines' share of CPUMilli, which
	// CPU overcommit never divides.
	DedicatedCPUMilli int64
	// Unknown, when set, says why the node's usage could not be read;
	// nothing new fits there.
	Unknown string
}

// MachineMemoryOverheadMiB is host memory the hypervisor needs per Machine
// on top of guest memory. Each binary sets it once at startup.
var MachineMemoryOverheadMiB uint64

// SetMachineMemoryOverhead parses the -machine-memory-overhead quantity;
// "" and "0" mean none.
func SetMachineMemoryOverhead(v string) error {
	if v == "" || v == "0" {
		MachineMemoryOverheadMiB = 0
		return nil
	}
	mib, err := model.ParseMemoryMiB(v)
	if err != nil {
		return fmt.Errorf("machine memory overhead: %w", err)
	}
	MachineMemoryOverheadMiB = mib
	return nil
}

// BuildNodeLoad sums the requests of everything consuming node capacity:
// Pods (pass WorkloadPods, without Kairon's placeholders) and Machines that
// are Running/Paused with a nodeName, matching countAssigned.
func BuildNodeLoad(machines []model.Machine, pods []model.Pod) map[string]NodeLoad {
	out := map[string]NodeLoad{}
	for _, p := range pods {
		if p.Spec.NodeName == "" || p.Terminated() {
			continue
		}
		cpu, bytes := p.EffectiveRequests()
		mib := uint64((bytes + 1<<20 - 1) >> 20)
		l := out[p.Spec.NodeName]
		l.CPUMilli += cpu
		l.PodCPUMilli += cpu
		l.MemoryMiB += mib
		l.PodMemoryMiB += mib
		l.GuaranteedMemoryMiB += mib
		out[p.Spec.NodeName] = l
	}
	for _, m := range machines {
		desired := m.DesiredPowerState()
		if m.Spec.NodeName == "" || m.Metadata.DeletionTimestamp != nil || (desired != "Running" && desired != "Paused") {
			continue
		}
		if m.AwaitingRestart() && !m.RestartAdmitted() {
			continue // powered off: it takes nothing until admitted
		}
		Reserve(out, m.Spec.NodeName, m)
	}
	return out
}

// WorkloadPods drops Kairon's own placeholders, which stand for Machines
// that are already counted. The label only counts in Kairon's namespace, so
// a tenant cannot hide a Pod by copying it.
func WorkloadPods(pods []model.Pod, kaironNamespace string) []model.Pod {
	out := make([]model.Pod, 0, len(pods))
	for _, p := range pods {
		if _, ok := p.Metadata.Labels[model.LabelCapacityReservation]; ok && p.Metadata.Namespace == kaironNamespace {
			continue
		}
		out = append(out, p)
	}
	return out
}

// ReserveMigrations adds the other end of every migration in flight, which
// needs the Machine's capacity too until the migration ends.
func ReserveMigrations(load map[string]NodeLoad, machines []model.Machine, migrations []model.MachineMigration) {
	if len(migrations) == 0 {
		return
	}
	byKey := make(map[string]model.Machine, len(machines))
	for _, m := range machines {
		byKey[m.Namespace()+"/"+m.Metadata.Name] = m
	}
	for _, mig := range migrations {
		m, ok := byKey[mig.Namespace()+"/"+mig.Spec.MachineName]
		if !ok {
			continue
		}
		for _, node := range MigrationExtraNodes(m, mig) {
			Reserve(load, node, m)
		}
	}
}

// MigrationExtraNodes are the nodes, besides spec.nodeName, where the
// migration needs m's capacity.
func MigrationExtraNodes(m model.Machine, mig model.MachineMigration) []string {
	var candidates []string
	switch mig.Status.Phase {
	case "Starting", "Running", "Cutover", "Stopping":
		candidates = []string{mig.Status.TargetNode}
	case "NeedsRecovery":
		// Which side holds the guest is not known.
		candidates = []string{mig.Status.SourceNode, mig.Status.TargetNode}
	}
	var out []string
	for _, n := range candidates {
		if n != "" && n != m.Spec.NodeName && (len(out) == 0 || out[0] != n) {
			out = append(out, n)
		}
	}
	return out
}

// MarkUnknown blocks placement on every node when usage cannot be read.
func MarkUnknown(load map[string]NodeLoad, nodes []model.Node, reason string) {
	for _, n := range nodes {
		l := load[n.Metadata.Name]
		l.Unknown = reason
		load[n.Metadata.Name] = l
	}
}

// ReservationSize is what m's placeholder requests on n: the same amount
// Fits charges, with shared CPU divided by the node's CPU overcommit ratio,
// and memory by its memory overcommit ratio but never below what is
// guaranteed.
func ReservationSize(m model.Machine, n model.Node) (cpuMilli int64, memoryMiB uint64) {
	cpu, mem := machineRequests(m)
	if r := CPUOvercommitRatio(n); r > 1 && !m.Spec.Resources.CPUPinning {
		cpu = divideCeil(cpu, r)
	}
	if r := MemoryOvercommitRatio(n); r > 1 {
		mem = max(uint64(math.Ceil(float64(mem)/r)), guaranteedMemoryMiB(m, mem))
	}
	return cpu, mem
}

func machineRequests(m model.Machine) (cpuMilli int64, memoryMiB uint64) {
	if vcpus, err := model.ParseVCPUs(m.Spec.Resources.CPU); err == nil {
		cpuMilli = int64(vcpus) * 1000
	}
	if mem, err := model.ParseMemoryMiB(m.Spec.Resources.Memory); err == nil {
		memoryMiB = mem + MachineMemoryOverheadMiB
	}
	return cpuMilli, memoryMiB
}

// guaranteedMemoryMiB is the memory m keeps under host pressure: its
// elastic minimum, or all of memoryMiB.
func guaranteedMemoryMiB(m model.Machine, memoryMiB uint64) uint64 {
	if min, ok := m.Spec.ElasticMinMiB(); ok && min+MachineMemoryOverheadMiB < memoryMiB {
		return min + MachineMemoryOverheadMiB
	}
	return memoryMiB
}

// MemoryOvercommitRatio is the node's model.AnnotationMemoryOvercommitRatio,
// clamped to 1.0..MaxMemoryOvercommitRatio; 1.0 when unset or invalid.
func MemoryOvercommitRatio(n model.Node) float64 {
	return overcommitRatio(n, model.AnnotationMemoryOvercommitRatio, MaxMemoryOvercommitRatio)
}

// CPUOvercommitRatio is the node's model.AnnotationCPUOvercommitRatio,
// clamped to 1.0..MaxCPUOvercommitRatio; 1.0 when unset or invalid.
func CPUOvercommitRatio(n model.Node) float64 {
	return overcommitRatio(n, model.AnnotationCPUOvercommitRatio, MaxCPUOvercommitRatio)
}

func overcommitRatio(n model.Node, annotation string, limit float64) float64 {
	raw, ok := n.Metadata.Annotations[annotation]
	if !ok {
		return 1
	}
	r, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(r) || r < 1 {
		return 1
	}
	return min(r, limit)
}

// ChargedCPUMilli is how much of n's allocatable CPU load takes: Pods and
// cpuPinning Machines in full, shared vCPUs divided by the node's CPU
// overcommit ratio. Without a ratio it is load.CPUMilli.
func ChargedCPUMilli(n model.Node, load NodeLoad) int64 {
	r := CPUOvercommitRatio(n)
	if r == 1 {
		return load.CPUMilli
	}
	full := load.PodCPUMilli + load.DedicatedCPUMilli
	return full + divideCeil(max(load.CPUMilli-full, 0), r)
}

func divideCeil(v int64, r float64) int64 {
	return int64(math.Ceil(float64(v) / r))
}

// withCPU is load plus m's CPU request.
func (l NodeLoad) withCPU(m model.Machine, cpuMilli int64) NodeLoad {
	l.CPUMilli += cpuMilli
	if m.Spec.Resources.CPUPinning {
		l.DedicatedCPUMilli += cpuMilli
	}
	return l
}

func nodeAllocatable(n model.Node) (cpuMilli int64, memoryMiB uint64, ok bool) {
	if n.Status.Allocatable == nil {
		return 0, 0, false
	}
	cpuRaw, hasCPU := n.Status.Allocatable["cpu"]
	memRaw, hasMem := n.Status.Allocatable["memory"]
	if !hasCPU || !hasMem {
		return 0, 0, false
	}
	// Millicores, not ParseVCPUs: that rounds 7500m up to 8.
	milli, ok := model.CPUQuantityMilli(cpuRaw)
	if !ok {
		return 0, 0, false
	}
	mem, ok := model.MemoryQuantityMiB(memRaw)
	if !ok {
		return 0, 0, false
	}
	return milli, mem, true
}

func capacityFits(n model.Node, m model.Machine, load NodeLoad) (bool, string) {
	if load.Unknown != "" {
		return false, load.Unknown
	}
	allocCPU, allocMem, ok := nodeAllocatable(n)
	if !ok {
		// Nodes without allocatable quantities stay eligible for capacity
		// purposes (tests, incomplete Node objects); scoring falls back
		// to Machine count for those nodes.
		return true, ""
	}
	reqCPU, reqMem := machineRequests(m)
	if reqCPU > 0 {
		if ok, reason := cpuFits(n, m, load, reqCPU, allocCPU); !ok {
			return false, reason
		}
	}
	if reqMem > 0 {
		ratio := MemoryOvercommitRatio(n)
		if ratio == 1 {
			if load.MemoryMiB+reqMem > allocMem {
				return false, fmt.Sprintf("insufficient memory: need %dMi, allocatable %dMi with %dMi already assigned", reqMem, allocMem, load.MemoryMiB)
			}
		} else {
			reqMin := guaranteedMemoryMiB(m, reqMem)
			if load.GuaranteedMemoryMiB+reqMin > allocMem {
				return false, fmt.Sprintf("insufficient guaranteed memory: need %dMi, allocatable %dMi with %dMi already guaranteed", reqMin, allocMem, load.GuaranteedMemoryMiB)
			}
			limit := overcommitLimit(allocMem, load.PodMemoryMiB, ratio)
			if load.MemoryMiB+reqMem > limit {
				return false, fmt.Sprintf("insufficient memory: need %dMi, overcommit limit %dMi (%.2gx allocatable) with %dMi already assigned", reqMem, limit, ratio, load.MemoryMiB)
			}
		}
	}
	if m.Spec.Resources.Hugepages {
		if hp, has := n.Status.Allocatable["hugepages-2Mi"]; has {
			if hp == "0" || hp == "0Mi" {
				return false, "hugepages requested but node allocatable hugepages-2Mi is 0"
			}
		}
	}
	return true, ""
}

func cpuFits(n model.Node, m model.Machine, load NodeLoad, reqCPU, allocCPU int64) (bool, string) {
	ratio := CPUOvercommitRatio(n)
	if ratio == 1 {
		if load.CPUMilli+reqCPU > allocCPU {
			return false, fmt.Sprintf("insufficient CPU: need %dm, allocatable %dm with %dm already assigned", reqCPU, allocCPU, load.CPUMilli)
		}
		return true, ""
	}
	// Overcommit shares CPUs between guests; one guest still has to fit.
	if reqCPU > allocCPU {
		return false, fmt.Sprintf("insufficient CPU: need %dm, allocatable %dm (a single Machine is never overcommitted)", reqCPU, allocCPU)
	}
	if ChargedCPUMilli(n, load.withCPU(m, reqCPU)) > allocCPU {
		return false, fmt.Sprintf("insufficient CPU: need %dm, allocatable %dm with %dm already charged (%dm assigned, shared vCPUs at %.3g per CPU)", reqCPU, allocCPU, ChargedCPUMilli(n, load), load.CPUMilli, ratio)
	}
	return true, ""
}

// remainingCapacityScore returns 0..100 based on post-placement remaining
// CPU and memory percentage (average). When allocatable is unknown, falls
// back to -Count so least-loaded-by-count behavior is preserved. Memory is
// the tighter of guaranteed memory against allocatable and full memory
// against the overcommit limit.
func remainingCapacityScore(n model.Node, m model.Machine, load NodeLoad) int {
	allocCPU, allocMem, ok := nodeAllocatable(n)
	if !ok || (allocCPU <= 0 && allocMem <= 0) {
		return -load.Count
	}
	reqCPU, reqMem := machineRequests(m)
	cpuPct, memPct := 100, 100
	if allocCPU > 0 {
		rem := allocCPU - ChargedCPUMilli(n, load.withCPU(m, reqCPU))
		if rem < 0 {
			rem = 0
		}
		cpuPct = int(rem * 100 / allocCPU)
	}
	if allocMem > 0 {
		limit := overcommitLimit(allocMem, load.PodMemoryMiB, MemoryOvercommitRatio(n))
		memPct = remainingPercent(load.MemoryMiB+reqMem, limit)
		if g := remainingPercent(load.GuaranteedMemoryMiB+guaranteedMemoryMiB(m, reqMem), allocMem); g < memPct {
			memPct = g
		}
	}
	return (cpuPct + memPct) / 2
}

// overcommitLimit applies the ratio to what Pods leave: Pods are not
// elastic, so their share is never multiplied.
func overcommitLimit(allocMem, podMem uint64, ratio float64) uint64 {
	pods := min(podMem, allocMem)
	return podMem + uint64(float64(allocMem-pods)*ratio)
}

func remainingPercent(used, total uint64) int {
	if total == 0 || used >= total {
		return 0
	}
	return int((total - used) * 100 / total)
}

// Reserve records that m was just placed on nodeName within this reconcile
// pass so later Choose calls see the reserved capacity.
func Reserve(load map[string]NodeLoad, nodeName string, m model.Machine) {
	cpu, mem := machineRequests(m)
	l := load[nodeName]
	l.Count++
	l = l.withCPU(m, cpu)
	l.MemoryMiB += mem
	l.GuaranteedMemoryMiB += guaranteedMemoryMiB(m, mem)
	load[nodeName] = l
}

// LoadFromCounts builds a NodeLoad map from Machine counts only. Used by
// tests that exercise affinity/taints without capacity accounting.
func LoadFromCounts(counts map[string]int) map[string]NodeLoad {
	out := make(map[string]NodeLoad, len(counts))
	for k, v := range counts {
		out[k] = NodeLoad{Count: v}
	}
	return out
}

// Allocatable reports a Node's allocatable CPU (millicores) and memory
// (MiB); ok is false when the Node object carries no quantities.
func Allocatable(n model.Node) (cpuMilli int64, memoryMiB uint64, ok bool) {
	return nodeAllocatable(n)
}

// Fits reports whether m's CPU/memory/hugepages requests fit n on top of
// load, with the human reason when they do not -- the same hard filter
// Choose applies, exposed for the dashboard's capacity what-if.
func Fits(n model.Node, m model.Machine, load NodeLoad) (bool, string) {
	return capacityFits(n, m, load)
}
