// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

const defaultUnfreezeTimeout = 5 * time.Minute

func freezePatch(now time.Time, timeout time.Duration) map[string]any {
	return map[string]any{"metadata": map[string]any{"annotations": map[string]any{
		model.AnnotationFsFreezeUntil: now.Add(timeout).UTC().Format(time.RFC3339),
	}}}
}

func unfreezePatch() map[string]any {
	return map[string]any{"metadata": map[string]any{"annotations": map[string]any{
		model.AnnotationFsFreezeUntil: nil,
	}}}
}

// waitFrozen polls until kairon-node confirms (want true) or clears (want
// false) kairon.zyvor.dev/fs-frozen.
func waitFrozen(ctx context.Context, kc *kube.Client, ns, name string, want bool, timeout time.Duration) error {
	start := time.Now()
	deadline := start.Add(timeout)
	for tick := 0; ; tick++ {
		m, err := kc.GetMachine(ctx, ns, name)
		if err != nil {
			return err
		}
		if (m.Metadata.Annotations[model.AnnotationFsFrozen] != "") == want {
			return nil
		}
		// kairon-node records FreezeFailed as soon as the guest agent refuses (or is not there). Stop on
		// it instead of waiting out the whole timeout with no output.
		if want && tick%2 == 1 {
			if evs, err := kc.ListEventsFor(ctx, ns, "Machine", name); err == nil {
				if why := freezeFailureSince(evs, start); why != "" {
					return fmt.Errorf("kairon-node could not freeze machine/%s: %s", name, why)
				}
			}
		}
		if time.Now().After(deadline) {
			if evs, err := kc.ListEventsFor(ctx, ns, "Machine", name); err == nil {
				if why := lastWarningSince(evs, start); why != "" {
					return fmt.Errorf("kairon-node has not confirmed within %s: %s", timeout, why)
				}
			}
			return fmt.Errorf("kairon-node has not confirmed within %s; check `kaironctl events -n %s`", timeout, ns)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func newFreezeCmd(opts *Options) *cobra.Command {
	var timeout time.Duration
	var noWait bool
	cmd := &cobra.Command{
		Use:   "freeze MACHINE",
		Short: "Freeze the guest's filesystems through the guest agent",
		Long: `Freeze every mounted, writable filesystem in the guest (qemu-guest-agent
guest-fsfreeze-freeze), like virtctl freeze -- for a consistent backup taken
outside Kairon. Needs spec.guestAgent.enabled.

kairon-node holds the freeze until --unfreeze-timeout (default 5m) and then
thaws on its own, so a forgotten freeze cannot wedge the guest. Run
kaironctl unfreeze to thaw earlier. A snapshot quiesce takes precedence while
it runs; the freeze is restored afterwards.`,
		Example: `  $ kaironctl freeze db-1
  $ kaironctl freeze db-1 --unfreeze-timeout 15m`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeMachineNames(&opts.Namespace),
		RunE: func(cmd *cobra.Command, args []string) error {
			if timeout <= 0 {
				return fmt.Errorf("--unfreeze-timeout must be positive")
			}
			kc, err := newKubeClient()
			if err != nil {
				return err
			}
			m, err := kc.GetMachine(cmd.Context(), opts.Namespace, args[0])
			if err != nil {
				return err
			}
			if !m.Spec.GuestAgent.Enabled {
				return noGuestAgentError(m, "frozen")
			}
			if m.Status.Phase == "" {
				return fmt.Errorf("machine/%s has no phase yet, so kairon-node has not started it; wait with `kaironctl wait %s --for phase=Running` and retry", args[0], args[0])
			}
			if m.Status.Phase != "Running" {
				return fmt.Errorf("machine/%s is %s; freeze needs Running", args[0], m.Status.Phase)
			}
			if err := requireMachineAction(cmd.Context(), kc, opts.Namespace, args[0], "freeze"); err != nil {
				return err
			}
			if err := kc.PatchMachine(cmd.Context(), opts.Namespace, args[0], freezePatch(time.Now(), timeout)); err != nil {
				return err
			}
			if !noWait {
				fmt.Fprintf(os.Stderr, "waiting for kairon-node to freeze machine/%s (up to 1m)...\n", args[0])
				if err := waitFrozen(cmd.Context(), kc, opts.Namespace, args[0], true, time.Minute); err != nil {
					return err
				}
			}
			if noWait {
				okf("machine/%s freeze requested; kairon-node will confirm (check the %s annotation or `kaironctl events`)", args[0], model.AnnotationFsFrozen)
				return nil
			}
			okf("machine/%s filesystems frozen (auto-thaw in %s)", args[0], timeout)
			return nil
		},
	}
	cmd.Flags().DurationVar(&timeout, "unfreeze-timeout", defaultUnfreezeTimeout, "thaw automatically after this long")
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "return once the request is recorded, without waiting for kairon-node")
	return cmd
}

func newUnfreezeCmd(opts *Options) *cobra.Command {
	var noWait bool
	cmd := &cobra.Command{
		Use:               "unfreeze MACHINE",
		Short:             "Thaw the guest's filesystems frozen by kaironctl freeze",
		Example:           `  $ kaironctl unfreeze db-1`,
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
			if !isFreezeRequested(m) {
				if !m.Spec.GuestAgent.Enabled {
					return noGuestAgentError(m, "frozen or thawed")
				}
				// Nothing to thaw. Saying "thawed" here made a machine with no guest agent look as if
				// freeze/unfreeze had worked, right after freeze refused it.
				fmt.Printf("machine/%s is not frozen; nothing to do\n", args[0])
				return nil
			}
			if err := requireMachineAction(cmd.Context(), kc, opts.Namespace, args[0], "freeze"); err != nil {
				return err
			}
			if err := kc.PatchMachine(cmd.Context(), opts.Namespace, args[0], unfreezePatch()); err != nil {
				return err
			}
			if !noWait {
				if err := waitFrozen(cmd.Context(), kc, opts.Namespace, args[0], false, time.Minute); err != nil {
					return err
				}
			}
			if noWait {
				okf("machine/%s unfreeze requested; kairon-node will confirm (check the %s annotation or `kaironctl events`)", args[0], model.AnnotationFsFrozen)
				return nil
			}
			okf("machine/%s filesystems thawed", args[0])
			return nil
		},
	}
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "return once the request is recorded, without waiting for kairon-node")
	return cmd
}

// noGuestAgentError explains why freeze is unavailable: a backend without a guest agent can never have one,
// while on a qemu or cloud-hypervisor Machine it only has to be turned on.
func noGuestAgentError(m model.Machine, verb string) error {
	if b := guestAgentUnsupportedBackend(m.Status.Backend, m.Spec.Runtime.Backend); b != "" {
		return fmt.Errorf("machine/%s uses the %s backend, which has no guest agent, so its filesystems cannot be %s; freeze needs a qemu or cloud-hypervisor Machine created with --guest-agent", m.Metadata.Name, b, verb)
	}
	return fmt.Errorf("machine/%s has no guest agent (spec.guestAgent.enabled), so it cannot be %s; create it with --guest-agent (the image must run qemu-guest-agent)", m.Metadata.Name, verb)
}

// guestAgentUnsupportedBackend returns the backend name (status wins over spec) when it cannot carry a guest
// agent channel, "" otherwise.
func guestAgentUnsupportedBackend(backends ...string) string {
	for _, b := range backends {
		switch strings.ToLower(b) {
		case "flux-vm", "fluxvm", "flux_vm", "firecracker":
			return b
		case "":
			continue
		}
		return ""
	}
	return ""
}

// isFreezeRequested reports whether the machine is frozen or has a freeze pending (either annotation set).
func isFreezeRequested(m model.Machine) bool {
	return m.Metadata.Annotations[model.AnnotationFsFrozen] != "" || m.Metadata.Annotations[model.AnnotationFsFreezeUntil] != ""
}

// lastWarningSince is the message of the newest Warning event recorded at or after since.
// freezeFailureSince is the message of the newest FreezeFailed warning recorded since the wait began.
func freezeFailureSince(events []model.Event, since time.Time) string {
	var failed []model.Event
	for _, e := range events {
		if e.Reason == "FreezeFailed" {
			failed = append(failed, e)
		}
	}
	return lastWarningSince(failed, since)
}

func lastWarningSince(events []model.Event, since time.Time) string {
	var msg string
	var newest time.Time
	for _, e := range events {
		at := e.LastTimestamp
		if at.IsZero() {
			at = e.FirstTimestamp
		}
		if e.Type == "Warning" && !at.Before(since.Add(-time.Second)) && !at.Before(newest) {
			msg, newest = e.Message, at
		}
	}
	return msg
}
