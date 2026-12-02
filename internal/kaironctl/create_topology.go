// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/zyvorai/kairon/internal/model"
)

// parseDeviceFlag parses one --device value into a spec.devices entry. The
// value is comma-separated: key=value pairs (name, class, vendor, model,
// count, min-memory, profile) and the bare words vf (spec.devices[].
// virtualFunction), same-numa and same-pcie-root (spec.devices[].alignment).
// An unnamed device is named after its class, with -N appended by the caller
// when that would repeat.
func parseDeviceFlag(s string) (model.MachineDevice, error) {
	var d model.MachineDevice
	for _, tok := range strings.Split(s, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		key, val, hasVal := strings.Cut(tok, "=")
		switch key {
		case "vf":
			if hasVal {
				return d, fmt.Errorf("--device %q: vf is a bare word", s)
			}
			d.VirtualFunction = true
			continue
		case "same-numa":
			if hasVal {
				return d, fmt.Errorf("--device %q: same-numa is a bare word", s)
			}
			d.Alignment = alignUnique(d.Alignment, model.AlignSameNUMA)
			continue
		case "same-pcie-root":
			if hasVal {
				return d, fmt.Errorf("--device %q: same-pcie-root is a bare word", s)
			}
			d.Alignment = alignUnique(d.Alignment, model.AlignSamePCIeRoot)
			continue
		}
		if !hasVal || val == "" {
			return d, fmt.Errorf("--device %q: %q needs key=value (or one of vf, same-numa, same-pcie-root)", s, tok)
		}
		switch key {
		case "name":
			d.Name = val
		case "class":
			d.Class = val
		case "vendor":
			d.Vendor = val
		case "model":
			d.Model = val
		case "profile":
			d.Profile = val
		case "min-memory":
			d.MinMemory = val
		case "count":
			n, err := strconv.Atoi(val)
			if err != nil {
				return d, fmt.Errorf("--device %q: count %q is not a number", s, val)
			}
			d.Count = n
		default:
			return d, fmt.Errorf("--device %q: unknown key %q (want name, class, vendor, model, count, min-memory, profile, vf, same-numa, same-pcie-root)", s, key)
		}
	}
	if d.Class == "" {
		return d, fmt.Errorf("--device %q: class= is required (gpu, nic, nvme or accelerator)", s)
	}
	return d, nil
}

func alignUnique(list []string, v string) []string {
	for _, e := range list {
		if e == v {
			return list
		}
	}
	return append(list, v)
}

// parseDeviceFlags parses every --device value, naming unnamed devices after
// their class (nic, nic-2, ...).
func parseDeviceFlags(specs []string) ([]model.MachineDevice, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	out := make([]model.MachineDevice, 0, len(specs))
	used := map[string]bool{}
	for _, s := range specs {
		d, err := parseDeviceFlag(s)
		if err != nil {
			return nil, err
		}
		if d.Name != "" {
			used[d.Name] = true
		}
		out = append(out, d)
	}
	for i := range out {
		if out[i].Name != "" {
			continue
		}
		name := out[i].Class
		for n := 2; used[name]; n++ {
			name = fmt.Sprintf("%s-%d", out[i].Class, n)
		}
		used[name] = true
		out[i].Name = name
	}
	return out, nil
}

// topologyFromFlags builds spec.topology from --topology-policy and
// --hugepage-size, nil when neither was given.
func topologyFromFlags(policy, hugepageSize string) *model.TopologySpec {
	if policy == "" && hugepageSize == "" {
		return nil
	}
	return &model.TopologySpec{Policy: policy, HugepageSize: hugepageSize}
}
