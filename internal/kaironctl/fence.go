// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/zyvorai/kairon/internal/fencing"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/nodeliveness"
)

func cmdFence(ctx context.Context, kc *kube.Client, args []string) {
	if err := runFence(ctx, kc, args); err != nil {
		fatal(err)
	}
}

func runFence(ctx context.Context, kc *kube.Client, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: kaironctl fence MACHINE --reason REASON [--dry-run] [--yes]")
	}
	name := args[0]
	fs := flag.NewFlagSet("fence", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	ns := fs.String("namespace", "default", "namespace")
	reason := fs.String("reason", "", "your out-of-band evidence the node is truly gone, not just unreachable (required)")
	livenessLeaseNamespace := fs.String("liveness-lease-namespace", "", "namespace holding kairon-node's own liveness Leases (see node.livenessLease.enabled); when set, fence cross-checks the fenced node's own Lease against ConditionNodeUnreachable and refuses if kairon-node itself still looks alive there -- empty (the default) skips this extra check entirely, exactly kaironctl fence's behavior before it existed")
	forceIgnoreLiveness := fs.Bool("force-ignore-liveness", false, "proceed even if the liveness lease cross-check above would refuse")
	dryRun := fs.Bool("dry-run", false, "print the Machine, node, NodeUnreachable condition and liveness-lease verdict, then stop; changes nothing")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	fs.BoolVar(yes, "y", false, "shorthand for --yes")
	if err := parseAllFlags(fs, args[1:]); err != nil {
		return err
	}
	if *reason == "" && !*dryRun {
		return fmt.Errorf("--reason is required: state the out-of-band evidence you have that the node is truly gone")
	}

	m, err := kc.GetMachine(ctx, *ns, name)
	if err != nil {
		return fmt.Errorf("get machine %s/%s: %w", *ns, name, err)
	}
	cond, found := model.FindCondition(m.Status.Conditions, model.ConditionNodeUnreachable)
	if !found || cond.Status != "True" {
		return fmt.Errorf("machine %s/%s does not currently have %s=True -- nothing to fence (its node looks Ready to kairon-controller)", *ns, name, model.ConditionNodeUnreachable)
	}
	fencedNode := m.Spec.NodeName
	// ConditionNodeUnreachable is purely a kubelet Node-Ready-derived
	// signal (internal/controller/fencing.go) -- kubelet can flap
	// NotReady (a brief network blip, an apiserver hiccup) while
	// kairon-node's own reconcile loop keeps running fine on that node.
	// When an operator has opted a node into node.livenessLease.enabled,
	// cross-check kairon-node's own independent liveness signal before
	// trusting Node Ready alone -- see internal/nodeliveness's own doc
	// comment for the full reasoning. Skipped entirely (falls back to
	// today's exact behavior) when --liveness-lease-namespace isn't set,
	// or when no Lease is found for this node (liveness leases disabled
	// on it, or it never came up) -- this is an additional safety gate on
	// top of the existing check, never a replacement for it.
	verdict := "not checked (--liveness-lease-namespace not set)"
	var refusal error
	if *livenessLeaseNamespace != "" {
		lease, err := kc.GetLease(ctx, *livenessLeaseNamespace, nodeliveness.LeaseName(fencedNode))
		switch {
		case kube.IsNotFound(err):
			// No liveness signal recorded for this node -- proceed exactly
			// as before this check existed.
			verdict = "no liveness lease for this node; check skipped"
		case err != nil:
			verdict = fmt.Sprintf("unreadable (%v); check skipped", err)
			fmt.Fprintf(os.Stderr, "warning: could not read kairon-node's liveness lease for node %q (%v) -- proceeding without this extra check\n", fencedNode, err)
		case nodeliveness.IsFresh(lease, 0) && !*forceIgnoreLiveness:
			verdict = "FRESH: kairon-node renewed its lease recently; fence would be refused"
			refusal = fmt.Errorf("refusing to fence: kairon-node on node %q renewed its own liveness lease recently, despite %s=True -- kairon-node's reconcile loop may still be alive and actively managing this Machine, and fencing now risks abandoning a still-live VM instead of a truly dead one; pass --force-ignore-liveness if you are certain this is safe", fencedNode, model.ConditionNodeUnreachable)
		case nodeliveness.IsFresh(lease, 0):
			verdict = "FRESH, but --force-ignore-liveness is set; fence would proceed"
		default:
			verdict = "stale (kairon-node has not renewed it; the node looks dead)"
		}
	}

	if *dryRun {
		fmt.Printf("dry-run: machine %s/%s on node %q\n", *ns, name, fencedNode)
		fmt.Printf("  %s: True (%s)\n", model.ConditionNodeUnreachable, cond.Message)
		fmt.Printf("  liveness lease: %s\n", verdict)
		if refusal != nil {
			fmt.Println("  result: would be refused; nothing was changed")
			return refusal
		}
		fmt.Println("  result: would clear spec.nodeName and the runtime status so the Machine is rescheduled; nothing was changed")
		return nil
	}
	if refusal != nil {
		return refusal
	}
	if err := confirmAction(fmt.Sprintf("Fence machine %s/%s off node %q? This clears spec.nodeName and cannot be undone; if the node is still running the VM, two copies can write the same disk.", *ns, name, fencedNode), *yes); err != nil {
		return err
	}

	if err := fencing.Fence(ctx, kc, m, "OperatorAttested", fmt.Sprintf("fenced off node %q by an operator: %s", fencedNode, *reason)); err != nil {
		return err
	}
	okf("machine/%s fenced off node %q (kairon-controller's last-observed reason: %s)", name, fencedNode, cond.Message)
	okf("machine/%s: spec.nodeName cleared; will be rescheduled onto a different node on kairon-controller's next reconcile tick", name)
	return nil
}
