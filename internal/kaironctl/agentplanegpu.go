// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/zyvorai/kairon/internal/agentplane"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/mcp"
	"github.com/zyvorai/kairon/internal/model"
)

// errFleetHardwareScoped refuses a tenant-scoped caller fleet-wide
// hardware views: NodeTopology is cluster-scoped and carries no tenant,
// so it would show other tenants' utilization.
func errFleetHardwareScoped() error {
	if mcpTenantVisible("") {
		return nil
	}
	return fmt.Errorf("fleet GPU inventory is not available to a tenant-scoped caller (KAIRON_MCP_TENANT is set); use explain_gpu_pending for your own Machines")
}

// agentPlaneGPUTools are read-only views of GPUs from NodeTopology. They
// never apply and have no write counterpart.
func agentPlaneGPUTools(nsDefault string, withKube func(context.Context, time.Duration, func(context.Context, *kube.Client) (string, error)) (string, error)) []mcp.Tool {
	nsProp := mcp.String("Kubernetes namespace; defaults to " + nsOrDefault(nsDefault))
	return []mcp.Tool{
		{
			Name:        "list_gpus",
			Description: "List GPUs per node from NodeTopology: whole devices (VRAM, health, allowlist, held, free) and vGPU/MIG parents with each profile's free instances. Read-only; refused when KAIRON_MCP_TENANT is set.",
			Schema:      mcp.Object(map[string]any{"node": mcp.String("only this node")}),
			Call: func(ctx context.Context, raw json.RawMessage) (string, error) {
				var a struct {
					Node string `json:"node"`
				}
				if err := decodeArgs(raw, &a); err != nil {
					return "", err
				}
				if err := errFleetHardwareScoped(); err != nil {
					return "", err
				}
				return withKube(ctx, mcpCallTimeout, func(ctx context.Context, kc *kube.Client) (string, error) {
					topos, err := kc.ListNodeTopologies(ctx)
					if err != nil {
						return "", err
					}
					nodes := agentplane.ListGPUs(filterTopologies(topos, a.Node))
					return mcp.JSON(map[string]any{"nodes": nodes, "apply": false})
				})
			},
		},
		{
			Name:        "gpu_health",
			Description: "GPU health per node from NodeTopology (FluxVM's GPU health): Healthy, Degraded or Unhealthy with reasons, AER/ECC when a reason names them, and whether the scheduler excludes the device. Read-only; refused when KAIRON_MCP_TENANT is set.",
			Schema:      mcp.Object(map[string]any{"node": mcp.String("only this node")}),
			Call: func(ctx context.Context, raw json.RawMessage) (string, error) {
				var a struct {
					Node string `json:"node"`
				}
				if err := decodeArgs(raw, &a); err != nil {
					return "", err
				}
				if err := errFleetHardwareScoped(); err != nil {
					return "", err
				}
				return withKube(ctx, mcpCallTimeout, func(ctx context.Context, kc *kube.Client) (string, error) {
					topos, err := kc.ListNodeTopologies(ctx)
					if err != nil {
						return "", err
					}
					return mcp.JSON(agentplane.GPUHealth(filterTopologies(topos, a.Node)))
				})
			},
		},
		{
			Name:        "explain_gpu_pending",
			Description: "Explain why a Machine that requests GPUs (spec.devices, class gpu) is Pending: per node, how many matching GPUs are free and what excluded the rest, next to the scheduler's own message. Does not reschedule. Scoped to KAIRON_MCP_TENANT through the Machine's tenant label.",
			Schema:      mcp.Object(map[string]any{"namespace": nsProp, "machine": mcp.String("Machine name")}, "machine"),
			Call: func(ctx context.Context, raw json.RawMessage) (string, error) {
				var a struct {
					Namespace string `json:"namespace"`
					Machine   string `json:"machine"`
				}
				if err := decodeArgs(raw, &a); err != nil {
					return "", err
				}
				ns := a.Namespace
				if ns == "" {
					ns = nsOrDefault(nsDefault)
				}
				return withKube(ctx, mcpCallTimeout, func(ctx context.Context, kc *kube.Client) (string, error) {
					m, err := kc.GetMachine(ctx, ns, a.Machine)
					if err != nil {
						return "", err
					}
					if !mcpTenantVisible(m.Metadata.Labels[agentplane.LabelTenant]) {
						return "", fmt.Errorf("machine %s/%s not found", ns, a.Machine)
					}
					topos, err := kc.ListNodeTopologies(ctx)
					if err != nil {
						return "", err
					}
					return mcp.JSON(agentplane.ExplainGPUPending(a.Machine, m.Spec.Devices, topos, schedulerReasons(m)))
				})
			},
		},
	}
}

func filterTopologies(topos []model.NodeTopology, node string) []model.NodeTopology {
	if node == "" {
		return topos
	}
	var out []model.NodeTopology
	for _, t := range topos {
		if t.Metadata.Name == node {
			out = append(out, t)
		}
	}
	return out
}

// schedulerReasons repeats what the scheduler left on the Machine: failing
// Unschedulable-style conditions, else the status message while Pending.
func schedulerReasons(m model.Machine) []agentplane.NodeFit {
	var reasons []string
	for _, c := range m.Status.Conditions {
		if c.Status != "True" && strings.EqualFold(c.Type, "Scheduled") && c.Message != "" {
			reasons = append(reasons, c.Message)
		}
		if c.Status == "True" && strings.EqualFold(c.Type, "Unschedulable") && c.Message != "" {
			reasons = append(reasons, c.Message)
		}
	}
	if len(reasons) == 0 && m.Status.Phase == "Pending" && m.Status.Message != "" {
		reasons = append(reasons, m.Status.Message)
	}
	if len(reasons) == 0 {
		return nil
	}
	return []agentplane.NodeFit{{Name: "scheduler", Reasons: reasons}}
}
