---
title: NVIDIA and AI agent plan
description: What Kairon, Veyron and FluxVM already do for AI agents and GPUs, what has not been proven on NVIDIA hardware, and the order we plan to close the gap.
---

# NVIDIA and AI agent plan

This is a plan, not a feature. Nothing on this page is built yet. It sets the order of work for AI agent and GPU support across Kairon, Veyron and FluxVM now that Zyvor is an NVIDIA Inception member.

## Where we are

What exists today, from the repositories:

| Area | What ships | Evidence |
|---|---|---|
| Agent access (MCP) | `kaironctl mcp serve` and `fluxctl mcp serve`: read tools always, write tools only with `--allow-write`, optional tenant scoping. See [ai-agents.md](ai-agents.md). | Tool table in the guide; not re-checked for this plan |
| Agent plane | `internal/agentplane`: pure compilers for network policy, claims, boot repair, drop and pending explanations. They return proposals (`apply: false`); the model is never in the reconcile loop. See [guides/agent-plane.md](guides/agent-plane.md). | Unit tests |
| Agent sessions and sandboxes | Time-limited Machine sessions for agents, with signed image, egress allowlist and eBPF data plane required for `agent-pool=true`. | Not re-checked for this plan; see [COMPATIBILITY.md](COMPATIBILITY.md) for what ran |
| Veyron AI | Console assistant, Copilot agent (plan, approve, execute), proposals, investigations, MCP server at `POST /mcp`, in-cluster models (**AI → Models**), any OpenAI-compatible endpoint through `VEYRON_AI_URL`. | Veyron's own pages say "Not tested live" |
| Kairon `ask` | `ask` MCP tool proposes through `KAIRON_LLM_URL`. | Needs an endpoint; not run against an NVIDIA-served model |
| GPU passthrough | Whole-GPU claims (`kairon.zyvor.dev/gpu-count`), VFIO prep scripts, Veyron GPU inventory and create-time preflight. Veyron's GPU page says "Not tested live". | Not run on an NVIDIA card |
| vGPU and MIG scheduling | `spec.devices[].profile`, accelerator profiles, GPU health in `NodeTopology`, VRAM metrics. | Passed with the `mbochs` sample mdev driver; **NVIDIA vGPU, MIG and GPU-health rows are "not run"** in [COMPATIBILITY.md](COMPATIBILITY.md) |
| Simulated GPUs | `internal/gpusim` runs the scheduler against synthetic topologies. It is not hardware evidence. | Tests only |

## The gap

No NVIDIA GPU has ever run under Kairon, Veyron or FluxVM in our tests. Everything GPU-related is either simulated, run on a stand-in driver, or marked "not run". Each AI feature above works against a model endpoint someone else runs; none of it has been shown on the GPUs it is meant for.

So the plan starts with hardware and proof, then builds agent features on top. We make no NVIDIA performance or compatibility claim until the matching row in [COMPATIBILITY.md](COMPATIBILITY.md) says `pass`.

## Workstreams

### A. Run on a real NVIDIA GPU (first, blocks the rest)

Goal: turn the "not run" GPU rows into `pass` or an honest `fail`.

- Passthrough: prepare a host, boot a Machine with one whole GPU, see `nvidia-smi` in the guest, delete it, check the card returns to the host.
- vGPU: needs the NVIDIA vGPU host driver and licensing. Run the same cases as the `mbochs` rows (inventory, health, boot, accounting, stop, start, delete).
- MIG: on a MIG-capable card, run MIG-backed profiles and read VRAM and health through `nvidia-smi`.
- GPU health: an unhealthy GPU is skipped by the scheduler (unit-tested today).
- Cold move of a passthrough VM; confirm live migration is refused with its blocker list.
- Veyron: the DRA `ResourceClaim` and device-plugin steps its GPU page leaves to the user, with the NVIDIA GPU Operator and DRA driver.

Exit: the GPU, vGPU and MIG rows in COMPATIBILITY.md have dates and notes from a real card; Veyron's GPU page loses "Not tested live" or says what failed.

### B. GPU-backed agent sandboxes

Goal: an agent session that gets a GPU, safely.

- Combine `agent-pool=true` (signed image, egress allowlist, eBPF) with a `gpu-count` or vGPU/MIG profile. Today `gpu-count` refuses live migration; confirm the admission path accepts the pair and the session TTL frees the device.
- Make GPU release part of session expiry, and test that a crashed agent cannot hold a card past its TTL.
- Treat MIG slices as the default for agent work (many small isolated slices), whole GPUs as the exception.

Exit: a session with a GPU starts, runs a workload, expires, and the GPU is free again; the run is recorded as a COMPATIBILITY row.

### C. Models served on NVIDIA's stack

Goal: the assistants and `ask` use a model running on our own GPUs.

- Run an OpenAI-compatible server (NVIDIA NIM, vLLM or Triton) in a GPU VM or pod, then point `VEYRON_AI_URL` and `KAIRON_LLM_URL` at it.
- Test Veyron's **AI → Models** path against a real GPU instead of a stub, including the 300 s timeout it uses for in-cluster models.
- Record the model, the container, and what the assistant could and could not do with it. Do not name a model in docs until a run used it.

Exit: Veyron assistant and Kairon `ask` answer a fixed set of questions from a model on our GPU, with the questions and results written down.

### D. GPU tools for agents

Goal: an agent can see GPUs the way it already sees Machines.

The MCP tool table in [ai-agents.md](ai-agents.md) has no GPU inventory or health tool. Add read-only tools in the agent-plane style (pure, `apply: false`, tenant-scoped):

- `list_gpus`: per node, device, profile, free instances, VRAM, health (from `NodeTopology`).
- `explain_gpu_pending`: why a GPU Machine is Pending (extends `explain_pending`).
- `gpu_health`: AER, ECC and quarantine state.

Write tools stay out. Claiming a GPU already goes through the claim path with its limits.

Exit: tools merged with tests; tested over MCP against the real GPU from workstream A.

### E. Observability

Goal: GPU metrics available to diagnosis and to agents.

- Check how `kairon_gpu_vram_mib` and `kairon_vgpu_available_instances` look on a real card.
- Decide whether to scrape NVIDIA DCGM metrics and feed them to `diagnose`. Decide after A shows what the current metrics miss.

### F. Inception program

Not engineering; owned by the team.

- Confirm which Inception benefits our membership includes (GPU access or credits, training, hardware discounts, co-marketing) and who holds them. This page does not list benefits because we have not checked.
- Ask for GPU access first: workstream A cannot start without it.
- Publish results only after the matching COMPATIBILITY rows pass.

## Order

1. A, then D and C in parallel, once a GPU is available.
2. B after A passes for passthrough or MIG.
3. E after A and C show what is missing.
4. F runs alongside, with A as its first ask.

## Rules for every phase

- Agents propose; people or an already-reviewed controller path apply. No new write tool without `--allow-write`, tenant scoping and a test.
- A feature stays "experimental" until a real-hardware row passes.
- Record what ran and what did not in the same change that ships the feature.
- Simulated results never go in the COMPATIBILITY pass rows.

## Open questions

- Which NVIDIA GPU models will we get (passthrough only, vGPU-licensed, MIG-capable)? This decides how much of A can run.
- Is the target a single host or a cluster? The cold-move and DRS cases need two GPU nodes.
- Which of Kairon, Veyron or FluxVM carries the model-serving demo?

## Related

- [ai-agents.md](ai-agents.md)
- [guides/agent-plane.md](guides/agent-plane.md)
- [guides/gpu-vgpu.md](guides/gpu-vgpu.md)
- [guides/accelerator-profiles.md](guides/accelerator-profiles.md)
- [COMPATIBILITY.md](COMPATIBILITY.md)
