// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/zyvorai/kairon/internal/kaironctl/style"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// recoveryActions are the values spec.recovery.action accepts, in the order
// the help lists them.
var recoveryActions = []string{
	model.RecoveryActionConfirmDestinationCommitted,
	model.RecoveryActionConfirmDestinationNotCommitted,
	model.RecoveryActionForceAbort,
}

var recoveryDiagnoses = []string{
	model.RecoveryDiagnosisDestinationCommitted,
	model.RecoveryDiagnosisDestinationNotCommitted,
	model.RecoveryDiagnosisUnknown,
}

func init() {
	legacyFlagHelp["recover"] = recoverFlagHelp
}

const recoverFlagHelp = `Attest the outcome of a migration parked in NeedsRecovery (the commit was
ambiguous). This is the MachineMigration recovery attestation; it is unrelated
to the "recovery" command (recovery plans and reports).

  --action ACTION        ConfirmDestinationCommitted | ConfirmDestinationNotCommitted | ForceAbort (required)
  --diagnosis DIAGNOSIS  what you observed: DestinationCommitted | DestinationNotCommitted | Unknown (required;
                         must match the action, ForceAbort accepts any)
  --reason TEXT          evidence for the decision (required)
  --dry-run              server-side dry run: validate the patch, change nothing
  --yes                  skip the ForceAbort confirmation (required when stdin is not a terminal)
  -n, --namespace NS     namespace of the migration

This command reports that the attestation was ACCEPTED by the API server, not that
recovery completed: the source node's agent validates and applies it on its next
reconcile and may still refuse it (see status.message). Follow with
"kaironctl get migration NAME -n NS". ForceAbort abandons the migration and can
lose the guest if the destination had committed; it asks for confirmation.`

func oneOf(v string, set []string) bool {
	for _, s := range set {
		if s == v {
			return true
		}
	}
	return false
}

// validateRecovery checks --action and --diagnosis the way the agent will, so
// a typo fails here instead of after the attestation is stored. Empty values
// are not checked (the caller reports missing flags).
func validateRecovery(action, diagnosis string) error {
	if action != "" && !oneOf(action, recoveryActions) {
		return fmt.Errorf("unknown --action %q (want %s)", action, strings.Join(recoveryActions, " | "))
	}
	if diagnosis != "" && !oneOf(diagnosis, recoveryDiagnoses) {
		return fmt.Errorf("unknown --diagnosis %q (want %s)", diagnosis, strings.Join(recoveryDiagnoses, " | "))
	}
	want := map[string]string{
		model.RecoveryActionConfirmDestinationCommitted:    model.RecoveryDiagnosisDestinationCommitted,
		model.RecoveryActionConfirmDestinationNotCommitted: model.RecoveryDiagnosisDestinationNotCommitted,
	}[action]
	if want != "" && diagnosis != "" && diagnosis != want {
		return fmt.Errorf("--action %s needs --diagnosis %s (got %s)", action, want, diagnosis)
	}
	return nil
}

// stdinIsTTY reports whether standard input is an interactive terminal.
// A character-device check is not enough: /dev/null is one, and a script
// run with </dev/null must be refused, not shown a prompt.
func stdinIsTTY() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// confirmDestructive asks the operator to type "yes" on in. With yes set it
// returns at once; when in is not interactive it refuses, naming --yes.
func confirmDestructive(w io.Writer, in io.Reader, interactive, yes bool, what string) error {
	if yes {
		return nil
	}
	if !interactive {
		return fmt.Errorf("%s: stdin is not a terminal, pass --yes to confirm", what)
	}
	_, _ = fmt.Fprintf(w, "%s. Type yes to continue: ", what)
	line, _ := bufio.NewReader(in).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(line)); a != "yes" && a != "y" {
		return fmt.Errorf("aborted")
	}
	return nil
}

// promptContext gives the API call after a confirmation prompt a fresh
// deadline: the prompt can outlive the 30 s the verb started with.
func promptContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
}

func cmdRecover(ctx context.Context, kc *kube.Client, args []string) {
	if err := runRecover(ctx, kc, os.Stdout, os.Stdin, stdinIsTTY(), args); err != nil {
		fatal(err)
	}
}

func runRecover(ctx context.Context, kc *kube.Client, w io.Writer, in io.Reader, interactive bool, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: kaironctl recover MIGRATION --action ACTION --diagnosis DIAGNOSIS --reason REASON [--dry-run] [--yes]\n  ACTION: %s\n  DIAGNOSIS: %s",
			strings.Join(recoveryActions, " | "), strings.Join(recoveryDiagnoses, " | "))
	}
	name := args[0]
	fs := flag.NewFlagSet("recover", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	ns := fs.String("namespace", "default", "namespace")
	action := fs.String("action", "", "recovery action (required)")
	diagnosis := fs.String("diagnosis", "", "what you observed, attested (required)")
	reason := fs.String("reason", "", "evidence for this decision (required)")
	dryRun := fs.Bool("dry-run", false, "server-side dry run")
	yes := fs.Bool("yes", false, "skip the ForceAbort confirmation")
	if err := parseAllFlags(fs, args[1:]); err != nil {
		return err
	}
	if err := validateRecovery(*action, *diagnosis); err != nil {
		return err
	}

	current, err := kc.GetMachineMigration(ctx, *ns, name)
	if err != nil {
		return fmt.Errorf("get machinemigration %s/%s: %w", *ns, name, err)
	}
	if current.Status.Phase != "NeedsRecovery" {
		return fmt.Errorf("machinemigration %s/%s is in phase %q, not NeedsRecovery", *ns, name, current.Status.Phase)
	}
	_, _ = fmt.Fprintln(w, "current diagnosis:")
	if r := current.Status.Recovery; r != nil {
		_, _ = fmt.Fprintf(w, "  source runtime status:       %s\n", dash(r.SourceRuntimeStatus))
		_, _ = fmt.Fprintf(w, "  destination session phase:   %s\n", dash(r.DestinationSessionPhase))
		_, _ = fmt.Fprintf(w, "  destination runtime found:   %v\n", r.DestinationRuntimeFound)
		_, _ = fmt.Fprintf(w, "  destination runtime status:  %s\n", dash(r.DestinationRuntimeStatus))
		if r.DiagnosedAt != nil {
			_, _ = fmt.Fprintf(w, "  diagnosed at:                %s\n", r.DiagnosedAt.Format(time.RFC3339))
		}
	} else {
		_, _ = fmt.Fprintln(w, "  (none yet -- wait for the source agent's next reconcile tick)")
	}

	if *action == "" || *diagnosis == "" || *reason == "" {
		return fmt.Errorf("--action, --diagnosis and --reason are all required")
	}
	if *action == model.RecoveryActionForceAbort && !*dryRun {
		if err := confirmDestructive(w, in, interactive, *yes, fmt.Sprintf("ForceAbort of machinemigration %s/%s abandons the migration and can lose the guest if the destination had committed", *ns, name)); err != nil {
			return err
		}
		var cancel context.CancelFunc
		ctx, cancel = promptContext(ctx)
		defer cancel()
	}
	patch := map[string]any{
		"spec": map[string]any{
			"recovery": model.MachineMigrationRecoverySpec{
				Action:                *action,
				AcknowledgedDiagnosis: *diagnosis,
				Reason:                *reason,
			},
		},
	}
	if err := kc.PatchMachineMigration(withDryRun(ctx, *dryRun), *ns, name, patch); err != nil {
		return fmt.Errorf("patch machinemigration %s/%s: %w", *ns, name, err)
	}
	if *dryRun {
		_, _ = fmt.Fprintln(w, style.Success(w, "machinemigration/%s: recovery %s would be accepted %s", name, *action, dryRunNote))
		return nil
	}
	_, _ = fmt.Fprintln(w, style.Success(w, "machinemigration/%s: recovery %s accepted by the API server (not yet applied); the source node's agent validates and applies it on its next reconcile and may still refuse it: check `kaironctl get migration %s -n %s`", name, *action, name, *ns))
	return nil
}

// cancelStrategy is the strategy cancel-migration judges: the agent's
// effective one, or the requested one while the agent has not chosen yet
// (Starting), as audit does.
func cancelStrategy(m model.MachineMigration) string {
	if s := m.Status.EffectiveStrategy; s != "" {
		return s
	}
	return m.Spec.Strategy
}

// cmdCancelMigration is a thin convenience layer over spec.cancel, matching
// cmdRecover's own "print current state, then patch spec, then let the
// source node's agent actually apply it" shape. Only meaningful while the
// migration is still Starting or Running (before the destination has
// committed) -- refuses locally rather than silently patching a migration
// that's already past the point where cancelling is safe, so an operator
// gets an immediate, clear answer instead of a spec.cancel that the agent
// will just ignore as a documented no-op.
func cmdCancelMigration(ctx context.Context, kc *kube.Client, args []string) {
	if len(args) < 1 {
		fatal(fmt.Errorf("usage: kaironctl cancel-migration MIGRATION [-n NAMESPACE]"))
	}
	name := args[0]
	ns, _ := nsFlag(args[1:])

	current, err := kc.GetMachineMigration(ctx, ns, name)
	if err != nil {
		fatal(fmt.Errorf("get machinemigration %s/%s: %w", ns, name, err))
	}
	if current.Status.Phase != "Starting" && current.Status.Phase != "Running" {
		fatal(fmt.Errorf("machinemigration %s/%s is in phase %q; cancel only applies to a live migration still in Starting or Running, before the destination has committed", ns, name, current.Status.Phase))
	}
	if s := cancelStrategy(current); s != "live" {
		fatal(fmt.Errorf("machinemigration %s/%s is a %q-strategy migration; cancel only applies to live migrations", ns, name, s))
	}
	if a := current.Status.Adaptive; a != nil && a.PostCopyStarted {
		fatal(fmt.Errorf("machinemigration %s/%s has started post-copy; the source can no longer take the guest back, so it can't be cancelled", ns, name))
	}
	if current.Spec.Cancel {
		okf("machinemigration/%s: cancel already requested; waiting for the source node's agent to apply it", name)
		return
	}
	patch := map[string]any{"spec": map[string]any{"cancel": true}}
	if err := kc.PatchMachineMigration(ctx, ns, name, patch); err != nil {
		fatal(fmt.Errorf("patch machinemigration %s/%s: %w", ns, name, err))
	}
	okf("machinemigration/%s: cancel requested; the source node's agent will abort the in-flight transfer and mark it Cancelled on its next reconcile", name)
}
