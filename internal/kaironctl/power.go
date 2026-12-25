// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/zyvorai/kairon/internal/blastradius"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

func cmdPower(ctx context.Context, kc *kube.Client, args []string, state string) {
	ns, args := nsFlag(args)
	var dryRun, paused bool
	var rest []string
	for _, a := range args {
		switch {
		case a == "--dry-run" || a == "--dry-run=server":
			dryRun = true
		case a == "--paused" && state == "Running":
			paused = true
		default:
			rest = append(rest, a)
		}
	}
	if len(rest) != 1 {
		fatal(fmt.Errorf("command requires NAME"))
	}
	name := rest[0]
	if paused {
		// The node boots the runtime and pauses it in the same pass.
		state = "Paused"
	}
	if state == model.PowerStateHibernated {
		m, err := kc.GetMachine(ctx, ns, name)
		if err != nil {
			fatal(err)
		}
		if err := hibernateCheck(m); err != nil {
			fatal(err)
		}
	}
	if dryRun {
		if _, err := kc.DryRunPatchMachine(ctx, ns, name, map[string]any{"spec": map[string]any{"powerState": state}}); err != nil {
			fatal(err)
		}
		okf("machine/%s -> %s (server dry run: admission accepted it, nothing changed)", name, state)
		return
	}
	if err := setPowerState(ctx, kc, ns, name, state); err != nil {
		fatal(err)
	}
	okf("machine/%s -> %s", name, state)
}

// hibernateCheck refuses to hibernate a Machine that has no runtime to save.
func hibernateCheck(m model.Machine) error {
	if _, err := hibernatePowerState(m.DesiredPowerState(), true); err != nil {
		return fmt.Errorf("machine/%s has powerState %s; hibernate needs a running Machine -- start it first (kaironctl start %s)", m.Metadata.Name, m.DesiredPowerState(), m.Metadata.Name)
	}
	return nil
}

func setPowerState(ctx context.Context, kc *kube.Client, namespace, name, state string) error {
	if err := requireMachineAction(ctx, kc, namespace, name, powerSubresources(state)...); err != nil {
		return err
	}
	return kc.PatchMachine(ctx, namespace, name, map[string]any{"spec": map[string]any{"powerState": state}})
}

// stopPatch sets powerState and, with --force or --grace-period, the
// Machine's stop grace period annotation (removed by --force).
func stopPatch(state string, force bool, grace int) (map[string]any, error) {
	if force && grace > 0 {
		return nil, fmt.Errorf("--force and --grace-period are mutually exclusive")
	}
	if grace < 0 {
		return nil, fmt.Errorf("--grace-period must be positive")
	}
	patch := map[string]any{"spec": map[string]any{"powerState": state}}
	switch {
	case force:
		patch["metadata"] = map[string]any{"annotations": map[string]any{model.AnnotationStopGracePeriod: nil}}
	case grace > 0:
		patch["metadata"] = map[string]any{"annotations": map[string]any{model.AnnotationStopGracePeriod: strconv.Itoa(grace)}}
	}
	return patch, nil
}

func newStopCmd(opts *Options, use, state string) *cobra.Command {
	var force, dryRun bool
	var grace int
	cmd := &cobra.Command{
		Use:   use + " MACHINE",
		Short: "Set Machine powerState to " + state,
		Long: `Set the Machine's powerState to ` + state + `.

--grace-period N first asks the guest agent to power the guest off and stops
the runtime once it has, or after N seconds (at most 600). The period is kept
on the Machine (kairon.zyvor.dev/stop-grace-period-seconds) for later stops.
It needs spec.guestAgent.enabled; without a guest agent the stop is
immediate. --force stops immediately and removes a stored grace period.

A Machine booted from spec.image keeps its disk across stop. With
spec.image.onStop: Discard, stop (not halt) removes it and the next start boots
from the image again.`,
		Example: `  $ kaironctl ` + use + ` web-1
  $ kaironctl ` + use + ` web-1 --grace-period 60
  $ kaironctl ` + use + ` web-1 --force`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeMachineNames(&opts.Namespace),
		RunE: func(cmd *cobra.Command, args []string) error {
			patch, err := stopPatch(state, force, grace)
			if err != nil {
				return err
			}
			kc, err := newKubeClient()
			if err != nil {
				return err
			}
			if dryRun {
				if _, err := kc.DryRunPatchMachine(cmd.Context(), opts.Namespace, args[0], patch); err != nil {
					return err
				}
				okf("machine/%s -> %s (server dry run: admission accepted it, nothing changed)", args[0], state)
				action := blastradius.Stop
				if state == "Halted" {
					action = blastradius.Halt
				}
				previewMachine(cmd.Context(), kc, cmd.OutOrStdout(), opts.Namespace, args[0], action)
				return nil
			}
			if err := requireMachineAction(cmd.Context(), kc, opts.Namespace, args[0], powerSubresources(state)...); err != nil {
				return err
			}
			if err := kc.PatchMachine(cmd.Context(), opts.Namespace, args[0], patch); err != nil {
				return err
			}
			if state == "Stopped" {
				warnDiskReset(cmd.Context(), cmd.ErrOrStderr(), kc, opts.Namespace, args[0])
			}
			msg := "machine/%s -> " + state
			if grace > 0 {
				msg += fmt.Sprintf(" (guest gets up to %ds to power off)", grace)
			}
			okf(msg, args[0])
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "stop immediately and clear a stored grace period")
	cmd.Flags().IntVar(&grace, "grace-period", 0, "seconds the guest gets to power itself off first")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "send the change with dryRun=All: admission runs, nothing is stored")
	return cmd
}

// warnDiskReset tells whoever stops a Machine without a volume that the guest
// disk does not survive it. It never fails the stop.
func warnDiskReset(ctx context.Context, w io.Writer, kc *kube.Client, namespace, name string) {
	m, err := kc.GetMachine(ctx, namespace, name)
	if err != nil || len(m.Spec.Volumes) > 0 || m.KeepsRootDisk() {
		return
	}
	_, _ = fmt.Fprintf(w, "warning: stop discards what the guest of machine/%s wrote: it next starts from the image (kaironctl halt keeps the disk)\n", name)
}

func restartPatch(now time.Time) map[string]any {
	return map[string]any{"metadata": map[string]any{"annotations": map[string]string{
		model.AnnotationRestartRequested: now.UTC().Format(time.RFC3339Nano),
	}}}
}

func newRestartCmd(opts *Options) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:     "restart MACHINE",
		Aliases: []string{"reset"},
		Short:   "Power-cycle a Running Machine",
		Long: `Power-cycle a Running Machine: kairon-node stops its runtime and starts it again
from its disk, on the same node, keeping its identity and addresses. Like
virtctl restart; "reset" is the same command, because FluxVM's stop is already
an immediate power-off. Use soft-reboot to have the guest OS reboot itself.

Each call is a new request (kairon.zyvor.dev/restart-requested); kairon-node
records the last one it acted on in status.lastRestartRequest. A restart waits
while a migration of the Machine is in flight.

Unlike virtctl restart, the VM is not rebuilt from the current spec: settings
fixed when the runtime is created (such as spec.network.forwards) apply only
after stop and start, which also resets a Machine without spec.volumes to its
image.`,
		Example: `  $ kaironctl restart web-1
  $ kaironctl reset web-1`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeMachineNames(&opts.Namespace),
		RunE: func(cmd *cobra.Command, args []string) error {
			kc, err := newKubeClient()
			if err != nil {
				return err
			}
			m, err := kc.GetMachine(cmd.Context(), opts.Namespace, args[0])
			if err != nil {
				return err
			}
			if s := m.DesiredPowerState(); s != "Running" {
				return fmt.Errorf("machine/%s has powerState %s; restart needs Running (use kaironctl start)", args[0], s)
			}
			if dryRun {
				if _, err := kc.DryRunPatchMachine(cmd.Context(), opts.Namespace, args[0], restartPatch(time.Now())); err != nil {
					return err
				}
				okf("machine/%s restart would be requested (server dry run, nothing changed)", args[0])
				previewMachine(cmd.Context(), kc, cmd.OutOrStdout(), opts.Namespace, args[0], blastradius.Restart)
				return nil
			}
			if err := requireMachineAction(cmd.Context(), kc, opts.Namespace, args[0], "restart"); err != nil {
				return err
			}
			if err := kc.PatchMachine(cmd.Context(), opts.Namespace, args[0], restartPatch(time.Now())); err != nil {
				return err
			}
			okf("machine/%s restart requested", args[0])
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "send the request with dryRun=All: admission runs, nothing is stored")
	return cmd
}

// softRebootCheck refuses a soft-reboot the guest agent cannot carry out.
func softRebootCheck(m model.Machine) error {
	name := m.Metadata.Name
	if s := m.DesiredPowerState(); s != "Running" {
		return fmt.Errorf("machine/%s has powerState %s; soft-reboot needs Running (use kaironctl start)", name, s)
	}
	if !m.Spec.GuestAgent.Enabled {
		return fmt.Errorf("machine/%s has no guest agent (spec.guestAgent.enabled); soft-reboot needs it, use kaironctl restart instead", name)
	}
	return nil
}

func newSoftRebootCmd(opts *Options) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "soft-reboot MACHINE",
		Short: "Ask the guest OS to reboot itself through the guest agent",
		Long: `Ask the guest to reboot (systemctl reboot, or Restart-Computer on Windows) through
the guest agent, like virtctl soft-reboot. The VM keeps running; only the guest
OS restarts. Needs spec.guestAgent.enabled, KAIRON_UI_URL and an administrator
KAIRON_UI_TOKEN. The Machine must be Running with the guest agent enabled; the
command only reports that the request was sent, not that the guest rebooted.

--dry-run runs those checks and sends nothing (kairon-ui has no server-side dry run).`,
		Example: `  $ kaironctl soft-reboot web-1
  $ kaironctl soft-reboot web-1 --dry-run`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeMachineNames(&opts.Namespace),
		RunE: func(cmd *cobra.Command, args []string) error {
			kc, err := newKubeClient()
			if err != nil {
				return err
			}
			m, err := kc.GetMachine(cmd.Context(), opts.Namespace, args[0])
			if err != nil {
				return err
			}
			if err := softRebootCheck(m); err != nil {
				return err
			}
			if dryRun {
				okf("machine/%s soft-reboot would be requested (dry run: nothing sent; kairon-ui has no server-side dry run)", args[0])
				return nil
			}
			if _, err := uiRaw(cmd.Context(), http.MethodPost, machinePath(opts.Namespace, args[0], "soft-reboot"), map[string]any{}); err != nil {
				return err
			}
			okf("machine/%s soft-reboot requested (the guest agent reboots the guest; watch `kaironctl wait %s --for agent`)", args[0], args[0])
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "check the Machine and print what would be sent; send nothing")
	return cmd
}
