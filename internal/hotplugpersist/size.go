// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package hotplugpersist keeps a Machine's realized CPU and memory across
// stop/start. FluxVM boots from the create request, not from QMP hotplug
// state, so a restart used to come back at spec.resources even when
// status.applied* was larger. Boot reports the size to create with.
// SpecPatch writes that size back only when the Machine opted in.
package hotplugpersist

import (
	"fmt"
	"strconv"

	"github.com/zyvorai/kairon/internal/model"
)

// AnnPersist opts a Machine into writing the realized size back to
// spec.resources. Without it, stop/start still boots at the realized
// size, but spec stays at whatever GitOps set.
const AnnPersist = "kairon.zyvor.dev/hotplug-persist"

// Size is the boot size and the spec strings that encode it. A quantity
// unset in spec.resources is zero and "" here.
type Size struct {
	VCPUs     uint32
	MemoryMiB uint64
	CPU       string
	Memory    string
}

// Boot is max(spec, last applied), clamped to maxCpu/maxMemory when those
// are set. A zero applied value means there is no realized size yet.
//
// cpu and memory may each be unset (a container sandbox then takes FluxVM's
// profile size). An unset one stays unset, whatever was applied before.
func Boot(res model.ResourceSpec, appliedVCPUs uint32, appliedMemoryMiB uint64) (Size, error) {
	specCPU, specMem, err := Spec(res)
	if err != nil {
		return Size{}, err
	}
	var cpu uint32
	if res.CPU != "" {
		cpu = max(specCPU, appliedVCPUs)
	}
	var mem uint64
	if res.Memory != "" {
		mem = max(specMem, appliedMemoryMiB)
	}
	if res.MaxCPU != "" {
		maxCPU, err := model.ParseVCPUs(res.MaxCPU)
		if err != nil {
			return Size{}, fmt.Errorf("spec.resources.maxCpu: %w", err)
		}
		if cpu > maxCPU {
			cpu = maxCPU
		}
	}
	if res.MaxMemory != "" {
		maxMem, err := model.ParseMemoryMiB(res.MaxMemory)
		if err != nil {
			return Size{}, fmt.Errorf("spec.resources.maxMemory: %w", err)
		}
		if mem > maxMem {
			mem = maxMem
		}
	}
	size := Size{VCPUs: cpu, MemoryMiB: mem}
	if res.CPU != "" {
		size.CPU = strconv.FormatUint(uint64(cpu), 10)
	}
	if res.Memory != "" {
		size.Memory = fmt.Sprintf("%dMi", mem)
	}
	return size, nil
}

// Spec parses spec.resources.cpu and memory. An unset one is zero.
func Spec(res model.ResourceSpec) (vcpus uint32, memoryMiB uint64, err error) {
	if res.CPU != "" {
		if vcpus, err = model.ParseVCPUs(res.CPU); err != nil {
			return 0, 0, fmt.Errorf("spec.resources.cpu: %w", err)
		}
	}
	if res.Memory != "" {
		if memoryMiB, err = model.ParseMemoryMiB(res.Memory); err != nil {
			return 0, 0, fmt.Errorf("spec.resources.memory: %w", err)
		}
	}
	return vcpus, memoryMiB, nil
}

// WantsSpecWrite reports whether the controller-side writeback is requested.
func WantsSpecWrite(annotations map[string]string) bool {
	return annotations[AnnPersist] == "true"
}

// SpecPatch is a merge-patch that raises spec.resources.cpu/memory to the
// realized size. Nil when spec is already at least that large, or when
// persist is off. It never shrinks.
func SpecPatch(m model.Machine, appliedVCPUs uint32, appliedMemoryMiB uint64) map[string]any {
	if !WantsSpecWrite(m.Metadata.Annotations) {
		return nil
	}
	size, err := Boot(m.Spec.Resources, appliedVCPUs, appliedMemoryMiB)
	if err != nil {
		return nil
	}
	specCPU, specMem, err := Spec(m.Spec.Resources)
	if err != nil {
		return nil
	}
	// size is zero for an unset quantity, so it never grows and is never
	// written; a set one that did not grow is rewritten as it was.
	if size.VCPUs <= specCPU && size.MemoryMiB <= specMem {
		return nil
	}
	resources := map[string]any{}
	if cpu := m.Spec.Resources.CPU; cpu != "" {
		if size.VCPUs > specCPU {
			cpu = size.CPU
		}
		resources["cpu"] = cpu
	}
	if mem := m.Spec.Resources.Memory; mem != "" {
		if size.MemoryMiB > specMem {
			mem = size.Memory
		}
		resources["memory"] = mem
	}
	return map[string]any{"spec": map[string]any{"resources": resources}}
}
