// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/zyvorai/kairon/internal/controller"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// Seams replaced in tests.
var (
	confirmStdin io.Reader = os.Stdin
	confirmIsTTY           = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
)

// confirmAction asks the operator to approve a destructive action. yes (from
// --yes) skips the question. Without a terminal there is nobody to ask, so it
// refuses and names --yes rather than guessing.
func confirmAction(prompt string, yes bool) error {
	if yes {
		return nil
	}
	if !confirmIsTTY() {
		return fmt.Errorf("refusing to proceed without confirmation: stdin is not a terminal; pass --yes to confirm")
	}
	fmt.Fprintf(os.Stderr, "%s [y/N]: ", prompt)
	line, _ := bufio.NewReader(confirmStdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	}
	return errors.New("aborted: nothing was changed")
}

// legacyContext picks the context a legacy handler runs under: 30s for most
// verbs, but `evacuate --wait` honours its own --timeout (plus a minute of
// slack so the handler's own deadline fires first and reports properly) and
// `import` (OVA download and scan) has no fixed deadline; Ctrl-C ends it.
func legacyContext(use string, args []string) (context.Context, context.CancelFunc) {
	switch strings.Fields(use)[0] {
	case "evacuate":
		wait, timeout := false, 15*time.Minute
		for i, a := range args {
			name, val, joined := strings.Cut(strings.TrimLeft(a, "-"), "=")
			switch {
			case name == "wait" && strings.HasPrefix(a, "-"):
				wait = !joined || val != "false"
			case name == "timeout" && strings.HasPrefix(a, "-"):
				if !joined && i+1 < len(args) {
					val = args[i+1]
				}
				if d, err := time.ParseDuration(val); err == nil && d > 0 {
					timeout = d
				}
			}
		}
		if wait {
			return context.WithTimeout(context.Background(), timeout+time.Minute)
		}
	case "import":
		return context.WithCancel(context.Background())
	}
	return context.WithTimeout(context.Background(), 30*time.Second)
}

func cmdEvacuate(ctx context.Context, kc *kube.Client, args []string) {
	if err := runEvacuate(ctx, kc, args); err != nil {
		fatal(err)
	}
}

func runEvacuate(ctx context.Context, kc *kube.Client, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: kaironctl evacuate NODE [--strategy cold|auto] [--dry-run] [--wait] [--timeout 15m] [--poll-interval 10s] [--yes]")
	}
	node := args[0]
	fs := flag.NewFlagSet("evacuate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	strategy := fs.String("strategy", "cold", "cold|auto; use migrate --strategy live for the secure peer handshake")
	wait := fs.Bool("wait", false, "keep retrying -- respecting MachineDisruptionBudget and skipping any Machine already mid-migration -- until every Machine has left NODE or --timeout elapses, instead of the default single pass that leaves budget-blocked Machines behind for good. Matches kubectl drain's own retry model; this is the closest thing to an automatic node-drain Kairon has, deliberately still operator-invoked rather than triggered silently by e.g. node.spec.unschedulable, the same 'operator attests, Kairon then follows through' shape as kaironctl fence/recover.")
	timeout := fs.Duration("timeout", 15*time.Minute, "with --wait, how long to keep retrying before giving up")
	pollInterval := fs.Duration("poll-interval", 10*time.Second, "with --wait, how often to re-check and retry")
	dryRun := fs.Bool("dry-run", false, "print which Machines would be migrated and which would be skipped (and why) without creating any MachineMigration; reads the cluster only")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	fs.BoolVar(yes, "y", false, "shorthand for --yes")
	if err := parseAllFlags(fs, args[1:]); err != nil {
		return err
	}
	if *dryRun && *wait {
		return fmt.Errorf("evacuate --dry-run is a single read-only preview; it cannot be combined with --wait")
	}
	if *strategy != "cold" && *strategy != "auto" {
		return fmt.Errorf("evacuate supports --strategy cold|auto; use migrate for explicit live migration")
	}

	if _, err := kc.GetNode(ctx, node); kube.IsNotFound(err) {
		return fmt.Errorf("node %q not found; see `kaironctl get nodes`", node)
	} else if err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not confirm that node %q exists (%v); continuing\n", node, err)
	}

	if *dryRun {
		would, skipped, remaining, err := evacuatePassMode(ctx, kc, node, *strategy, true)
		if err != nil {
			return err
		}
		fmt.Printf("dry-run: %d of %d machine(s) on %s would be queued for evacuation, %d skipped; nothing was created\n", would, remaining, node, skipped)
		return nil
	}

	machines, err := kc.ListMachines(ctx)
	if err != nil {
		return err
	}
	onNode := 0
	for _, m := range machines {
		if m.Spec.NodeName == node && m.Metadata.DeletionTimestamp == nil {
			onNode++
		}
	}
	if onNode == 0 {
		fmt.Printf("no machines on %s; nothing to evacuate\n", node)
		return nil
	}
	prompt := fmt.Sprintf("Evacuate %d machine(s) from node %s (strategy %s)?", onNode, node, *strategy)
	if *strategy == "cold" {
		prompt += " Each Machine is stopped, moved and restarted, so its guest is down meanwhile."
	}
	if err := confirmAction(prompt, *yes); err != nil {
		return err
	}

	created, skipped, remaining, err := evacuatePass(ctx, kc, node, *strategy)
	if err != nil {
		return err
	}
	if !*wait {
		if skipped > 0 {
			state := "partially queued"
			if created == 0 {
				state = "not queued"
			}
			return fmt.Errorf("evacuation %s: %d machine(s) queued from %s, %d skipped (MachineDisruptionBudget or already mid-migration); re-run with --wait to retry until the node is empty", state, created, node, skipped)
		}
		fmt.Printf("evacuation queued: %d machine(s) from %s\n", created, node)
		return nil
	}

	deadline := time.Now().Add(*timeout)
	for remaining > 0 {
		if time.Now().After(deadline) {
			return fmt.Errorf("evacuate --wait timed out after %s: %d machine(s) still on %s", *timeout, remaining, node)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(*pollInterval):
		}
		createdThisPass, _, r, err := evacuatePass(ctx, kc, node, *strategy)
		if err != nil {
			return err
		}
		created += createdThisPass
		remaining = r
		fmt.Printf("%s: %d machine(s) still on %s (%d newly queued this pass, %d total queued)\n", time.Now().UTC().Format(time.RFC3339), remaining, node, createdThisPass, created)
	}
	fmt.Printf("evacuation of %s complete: %d machine(s) migrated\n", node, created)
	return nil
}

// evacuatePass makes one pass over every Machine currently on node: creates
// a MachineMigration for each one MachineDisruptionBudget allows and that
// isn't already mid-migration (a Machine can only sensibly have one active
// MachineMigration at a time -- skip rather than create a conflicting
// second one; nothing else in this codebase already guarded against that,
// so this closes a real latent gap, not just something --wait needed).
// remaining is how many Machines are still assigned to node afterward
// (including ones just queued this pass, since they haven't actually left
// yet) -- the number cmdEvacuate's --wait loop polls until it reaches 0.
func evacuatePass(ctx context.Context, kc *kube.Client, node, strategy string) (created, skipped, remaining int, err error) {
	return evacuatePassMode(ctx, kc, node, strategy, false)
}

// evacuatePassMode is evacuatePass with an optional dryRun: it makes the
// same decisions (budget admission, already-migrating skip) but creates no
// MachineMigration and only prints what it would do. In dry-run mode the
// returned created counts the migrations that would be created.
func evacuatePassMode(ctx context.Context, kc *kube.Client, node, strategy string, dryRun bool) (created, skipped, remaining int, err error) {
	machines, err := kc.ListMachines(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	migrations, err := kc.ListMachineMigrations(ctx)
	if err != nil && !kube.IsNotFound(err) {
		return 0, 0, 0, err
	}
	budgets, err := kc.ListMachineDisruptionBudgets(ctx)
	if err != nil && !kube.IsNotFound(err) {
		return 0, 0, 0, err
	}
	states, err := controller.LoadBudgetStates(budgets, machines, migrations)
	if err != nil {
		return 0, 0, 0, err
	}
	inFlight := map[string]bool{}
	for _, mig := range migrations {
		if migrationStillPending(mig.Status.Phase) {
			inFlight[mig.Namespace()+"/"+mig.Spec.MachineName] = true
		}
	}

	stamp := time.Now().UTC().Format("20060102-150405")
	for _, machine := range machines {
		if machine.Spec.NodeName != node || machine.Metadata.DeletionTimestamp != nil {
			continue
		}
		remaining++
		key := machine.Namespace() + "/" + machine.Metadata.Name
		if inFlight[key] {
			if dryRun {
				fmt.Printf("machine %s skipped: already has a MachineMigration in flight\n", key)
			}
			skipped++
			continue // already migrating -- wait for it, don't create a second one
		}
		if blocker := controller.AdmitDisruption(states, machine); blocker != "" {
			fmt.Printf("machine %s/%s skipped: %s\n", machine.Namespace(), machine.Metadata.Name, blocker)
			skipped++
			continue
		}
		name := resourceName("evacuate-" + node + "-" + machine.Metadata.Name + "-" + stamp)
		if dryRun {
			fmt.Printf("machine %s would be migrated (strategy %s, machinemigration/%s)\n", key, strategy, name)
			created++
			continue
		}
		migration := model.MachineMigration{
			TypeMeta: model.TypeMeta{APIVersion: model.APIVersion, Kind: model.KindMachineMigration},
			Metadata: model.ObjectMeta{Name: name, Namespace: machine.Namespace()},
			Spec:     model.MachineMigrationSpec{MachineName: machine.Metadata.Name, Strategy: strategy},
		}
		if _, err := kc.CreateMachineMigration(ctx, machine.Namespace(), migration); err != nil {
			return created, skipped, remaining, fmt.Errorf("create migration for %s/%s: %w", machine.Namespace(), machine.Metadata.Name, err)
		}
		okf("machinemigration/%s created for %s/%s", name, machine.Namespace(), machine.Metadata.Name)
		created++
	}
	return created, skipped, remaining, nil
}

// cmdRecover is a thin convenience layer over spec.recovery, not a second
// source of truth: it prints the migration's current status.Recovery
// diagnosis (so the operator sees ground truth before acting), then patches
// spec.recovery -- internal/agent's reconcileNeedsRecovery is what actually
