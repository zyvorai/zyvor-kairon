// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/zyvorai/kairon/internal/model"
)

// The command-line form of two of the dashboard's "fix it" buttons
// (internal/uiapi/remedies.go): same refusals, same patch.

func newDiscardHibernationCmd(opts *Options) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "discard-hibernation MACHINE",
		Short: "Throw away a hibernated Machine's saved memory and boot from disk",
		Long: `Ask kairon-node to delete the state a Machine saved when it hibernated, so
that it boots from disk instead of resuming. The way out of a resume that
cannot succeed. What was only in the guest's memory is lost.

kairon-node acts when the Machine is next wanted Running: a Machine still set
to Hibernated needs kaironctl start afterwards. Refused when the Machine has
no saved state. Asks first; --yes skips the question.`,
		Example: `  $ kaironctl discard-hibernation db
  $ kaironctl discard-hibernation db --yes && kaironctl start db`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeMachineNames(&opts.Namespace),
		RunE: func(cmd *cobra.Command, args []string) error {
			kc, err := newKubeClient()
			if err != nil {
				return err
			}
			name := args[0]
			m, err := kc.GetMachine(cmd.Context(), opts.Namespace, name)
			if err != nil {
				return err
			}
			if m.Status.Hibernation == nil {
				return fmt.Errorf("machine/%s has no saved hibernation state to discard", name)
			}
			ctx := withDryRun(cmd.Context(), dryRun)
			if !dryRun {
				if err := requireMachineAction(ctx, kc, opts.Namespace, name, "hibernate"); err != nil {
					return err
				}
				if err := confirmAction(yes, "discard the saved memory of machine/"+name); err != nil {
					return err
				}
			}
			patch := map[string]any{"metadata": map[string]any{"annotations": map[string]any{model.AnnotationDiscardHibernation: "true"}}}
			if err := kc.PatchMachine(ctx, opts.Namespace, name, patch); err != nil {
				return err
			}
			doneMsg(ctx, "machine/"+name, "set to discard its saved state")
			if !dryRun && m.DesiredPowerState() == model.PowerStateHibernated {
				okf("it stays Hibernated until you run `kaironctl start %s -n %s`, which boots it from disk", name, opts.Namespace)
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation (required when stdin is not a terminal)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "send the change with dryRun=All: admission runs, nothing is stored")
	return cmd
}

func newRearmHealthRestartsCmd(opts *Options) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "rearm-health-restarts MACHINE",
		Short: "Let the health restart policy restart a Machine again after it gave up",
		Long: `Clear the automatic restart counter of a Machine whose health probe restart
policy reached maxRestarts and stopped (condition reason RestartLimitReached,
event HealthRestartsExhausted). The policy may then restart it again; fix what
made the probes fail first. Refused when the policy has not given up.`,
		Example:           `  $ kaironctl rearm-health-restarts web-1`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeMachineNames(&opts.Namespace),
		RunE: func(cmd *cobra.Command, args []string) error {
			kc, err := newKubeClient()
			if err != nil {
				return err
			}
			name := args[0]
			m, err := kc.GetMachine(cmd.Context(), opts.Namespace, name)
			if err != nil {
				return err
			}
			if m.Metadata.Annotations[model.AnnotationHealthExhausted] != "true" {
				return fmt.Errorf("machine/%s: the restart policy has not given up, so there is nothing to re-arm", name)
			}
			ctx := withDryRun(cmd.Context(), dryRun)
			if !dryRun {
				if err := requireMachineAction(ctx, kc, opts.Namespace, name, "restart"); err != nil {
					return err
				}
			}
			patch := map[string]any{"metadata": map[string]any{"annotations": map[string]any{
				model.AnnotationHealthRestarts:  nil,
				model.AnnotationHealthExhausted: nil,
			}}}
			if err := kc.PatchMachine(ctx, opts.Namespace, name, patch); err != nil {
				return err
			}
			doneMsg(ctx, "machine/"+name, "re-armed for health restarts")
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "send the change with dryRun=All: admission runs, nothing is stored")
	return cmd
}
