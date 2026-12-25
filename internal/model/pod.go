// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"math"
	"strconv"
	"strings"
)

const (
	// LabelCapacityReservation marks a placeholder Pod that stands for a
	// Machine (or agent session) toward kube-scheduler. Its value hashes the
	// reservation key.
	LabelCapacityReservation = "kairon.zyvor.dev/capacity-reservation"
	// AnnotationReservationFor is node/Kind/namespace/name on a placeholder.
	AnnotationReservationFor = "kairon.zyvor.dev/reservation-for"
)

// Pod is the slice of a core/v1 Pod capacity accounting reads.
type Pod struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     PodSpec    `json:"spec"`
	Status   PodStatus  `json:"status,omitempty"`
}

type PodSpec struct {
	NodeName       string            `json:"nodeName,omitempty"`
	Containers     []PodContainer    `json:"containers,omitempty"`
	InitContainers []PodContainer    `json:"initContainers,omitempty"`
	Overhead       map[string]string `json:"overhead,omitempty"`
	// Resources are pod-level requests, which replace the containers' sum.
	Resources *PodResources `json:"resources,omitempty"`
}

type PodContainer struct {
	Name          string       `json:"name"`
	RestartPolicy string       `json:"restartPolicy,omitempty"`
	Resources     PodResources `json:"resources,omitempty"`
}

type PodResources struct {
	Requests map[string]string `json:"requests,omitempty"`
}

type PodStatus struct {
	Phase                 string               `json:"phase,omitempty"`
	Conditions            []PodCondition       `json:"conditions,omitempty"`
	ContainerStatuses     []PodContainerStatus `json:"containerStatuses,omitempty"`
	InitContainerStatuses []PodContainerStatus `json:"initContainerStatuses,omitempty"`
}

type PodCondition struct {
	Type   string `json:"type"`
	Reason string `json:"reason,omitempty"`
}

// PodContainerStatus carries what an in-place resize has actually granted.
type PodContainerStatus struct {
	Name               string            `json:"name"`
	AllocatedResources map[string]string `json:"allocatedResources,omitempty"`
	Resources          *PodResources     `json:"resources,omitempty"`
}

// Terminated reports a Pod that holds no node resources any more.
func (p Pod) Terminated() bool {
	return p.Status.Phase == "Succeeded" || p.Status.Phase == "Failed"
}

// EffectiveRequests is what kube-scheduler charges the Pod's node: the
// larger of the running containers (sidecars included) and the biggest init
// step, replaced by pod-level requests when set, plus the pod overhead.
func (p Pod) EffectiveRequests() (cpuMilli int64, memoryBytes int64) {
	cpu := p.effective("cpu")
	mem := p.effective("memory")
	return int64(math.Ceil(cpu*1000 - 1e-6)), int64(math.Ceil(mem - 1e-6))
}

func (p Pod) effective(resource string) float64 {
	infeasible := false
	for _, c := range p.Status.Conditions {
		if c.Type == "PodResizePending" && c.Reason == "Infeasible" {
			infeasible = true
		}
	}
	request := func(c PodContainer, statuses []PodContainerStatus) float64 {
		spec := quantity(c.Resources.Requests[resource])
		for _, s := range statuses {
			if s.Name != c.Name {
				continue
			}
			granted := quantity(s.AllocatedResources[resource])
			if s.Resources != nil {
				granted = max(granted, quantity(s.Resources.Requests[resource]))
			}
			if infeasible && granted > 0 {
				return granted
			}
			return max(spec, granted)
		}
		return spec
	}
	var running, sidecars, initPeak float64
	for _, c := range p.Spec.Containers {
		running += request(c, p.Status.ContainerStatuses)
	}
	for _, c := range p.Spec.InitContainers {
		r := request(c, p.Status.InitContainerStatuses)
		if c.RestartPolicy == "Always" {
			sidecars += r
			initPeak = max(initPeak, sidecars)
			continue
		}
		initPeak = max(initPeak, sidecars+r)
	}
	total := max(running+sidecars, initPeak)
	if p.Spec.Resources != nil {
		if v, ok := p.Spec.Resources.Requests[resource]; ok {
			total = quantity(v)
		}
	}
	return total + quantity(p.Spec.Overhead[resource])
}

// quantity reads any Kubernetes resource quantity into base units (cores,
// bytes). The API server has already validated it; "" and garbage are 0.
func quantity(s string) float64 {
	s = strings.TrimSpace(s)
	mult := 1.0
	for _, u := range []struct {
		suffix string
		mult   float64
	}{
		{"Ki", 1 << 10}, {"Mi", 1 << 20}, {"Gi", 1 << 30}, {"Ti", 1 << 40}, {"Pi", 1 << 50}, {"Ei", 1 << 60},
		{"n", 1e-9}, {"u", 1e-6}, {"m", 1e-3}, {"k", 1e3}, {"M", 1e6}, {"G", 1e9}, {"T", 1e12}, {"P", 1e15}, {"E", 1e18},
	} {
		if strings.HasSuffix(s, u.suffix) {
			s, mult = strings.TrimSuffix(s, u.suffix), u.mult
			break
		}
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || n <= 0 || !finite(n*mult) || n*mult > math.MaxInt64/4 {
		return 0
	}
	return n * mult
}

// CPUQuantityMilli reads a CPU quantity into millicores, rounding down, for
// a node's allocatable.
func CPUQuantityMilli(s string) (int64, bool) {
	v := quantity(s)
	return int64(math.Floor(v*1000 + 1e-6)), v > 0
}

// MemoryQuantityMiB reads a memory quantity into whole MiB, rounding down,
// for a node's allocatable: rounding up would promise memory kubelet refuses.
func MemoryQuantityMiB(s string) (uint64, bool) {
	v := quantity(s)
	return uint64(math.Floor(v/(1<<20) + 1e-9)), v > 0
}
