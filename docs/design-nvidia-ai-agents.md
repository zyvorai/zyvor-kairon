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
| Kairon `ask` | `ask` MCP tool proposes through `KAIRON_LLM_URL`. Single-shot JSON; no tool calling or streaming. | Run against a local stub only; not against an NVIDIA-served model |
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

The MCP tool table in [ai-agents.md](ai-agents.md) had no GPU inventory or health tool. Added (see Findings): read-only tools in the agent-plane style (pure, `apply: false`, tenant-scoped):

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

## Findings so far

Work done without a GPU, 2026-12-11. These come from reading code and from stub runs, not from hardware.

| Workstream | Done | Still open |
|---|---|---|
| A | [runbook-nvidia-gpu-lab.md](runbook-nvidia-gpu-lab.md) and `scripts/lab-nvidia.sh`. Preflight and `--dry-run` were checked on a host with no GPU. | Everything past preflight is untested. No `kaironctl` command in the runbook was run. |
| B | Admission tests for an agent-pool Machine with a GPU request (`internal/agentplane/admit_gpu_test.go`). | See the gaps below. |
| C | Both clients ran a chat and a tool-call round trip against a local stub (Kairon: chat only, it has no tools). | No real NIM, vLLM or Triton. |
| D | `list_gpus`, `gpu_health`, `explain_gpu_pending`, read-only, tested on synthetic topologies. | Not run over MCP against a real GPU. |
| E | Inventory of what is and is not exported. | Nothing decided about DCGM. |

### Gaps in GPU-backed agent sandboxes (B)

- The `gpu-count` annotation allocates nothing. It only gates admission, so a pool Machine with `gpu-count: 2` and no devices is admitted and gets no GPU. A claim cannot request or match a GPU.
- Admission sees only `gpu-count` and `spec.deviceClaims`. It does not see `spec.devices`, accelerator profiles or vGPU/MIG profiles.
- Admission runs on create only. Adding the annotations by update skips `AdmitMachine`.
- The `live-migrate` annotation is advisory; the real refusals are in the controller.
- Claim expiry and Machine deletion release a vGPU/mdev instance (node agent finalizer, retried on failure). Whether deleting a whole-GPU passthrough VM frees its VFIO binding is not confirmed.
- All GPU TTL enforcement is in the controller. While it is down, expiry stops and a GPU stays held.
- A claim with `ReclaimRetain` keeps its devices after expiry unless `lifecycle.maxLifetimeSeconds` is set. Admission does not forbid GPU plus Retain. **Needs a decision.**
- Nothing sweeps an mdev whose Machine was force-deleted, or one left by a create that failed after the mdev was made.

### Gaps in talking to a NIM, vLLM or Triton endpoint (C)

- Kairon has no tool calling, no streaming and no `max_tokens`. An agent loop through a model would be new code. Its timeout is a fixed 90 s.
- Veyron's timeout is 30 s unless an in-cluster model is selected, and it covers the whole streamed response. Set `VEYRON_AI_TIMEOUT_SECS` for a slow or cold model.
- Veyron defaults the model name to `gpt-4o-mini`. A NIM needs its exact id, for example `meta/llama-3.1-8b-instruct`.
- Veyron's Copilot path drops the response body on an error, so a context-length or tool-support 4xx from the server is invisible. Kairon includes the body.
- Kairon falls back from `json_schema` to `json_object` only on HTTP 400. A server that answers 422 would fail instead.
- A server without tool support rejects `tools`, and Veyron has no no-tools mode. vLLM needs a tool-call parser that fits the model (Veyron's in-cluster path sets `hermes`).
- Reasoning models that return `reasoning_content` or `<think>` text are not handled by either client.
- Fixed: a `VEYRON_AI_URL` that failed Veyron's SSRF screen was replaced by the OpenAI URL while keeping the API key (Veyron #216). It now turns AI off. Local URLs such as `localhost` are still refused, so use a cluster address.

### Gaps in GPU metrics (E)

- Exported today: `kairon_gpu_vram_mib` (total and allocated, a scheduling count rather than usage), `kairon_gpu_devices` by health, `kairon_vgpu_available_instances`.
- FluxVM reports `memory_used_mib` and `mig_mode`; Kairon decodes them and drops them.
- `diagnose` and Veyron's advisors read no GPU data. Absent in both products: utilization, temperature, power, ECC, XID, NVLink counters, and per-Machine GPU metrics. There are no GPU alert rules.
- `gpu_health` can only repeat FluxVM's health state and reason strings. `NodeTopology` has no ECC, AER or quarantine fields, so real reporting needs FluxVM and model changes.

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

- Should a GPU be allowed together with `ReclaimRetain`? Today nothing forbids it and the GPU is held after the claim expires.
- Should `gpu-count` allocate a device, or stay an admission flag? A claim cannot request a GPU today.
- Should `list_gpus` and `gpu_health` get a redacted per-tenant view? They are refused when `KAIRON_MCP_TENANT` is set.
- Which NVIDIA GPU models will we get (passthrough only, vGPU-licensed, MIG-capable)? This decides how much of A can run.
- Is the target a single host or a cluster? The cold-move and DRS cases need two GPU nodes.
- Which of Kairon, Veyron or FluxVM carries the model-serving demo?

## Related

- [ai-agents.md](ai-agents.md)
- [guides/agent-plane.md](guides/agent-plane.md)
- [guides/gpu-vgpu.md](guides/gpu-vgpu.md)
- [guides/accelerator-profiles.md](guides/accelerator-profiles.md)
- [COMPATIBILITY.md](COMPATIBILITY.md)
