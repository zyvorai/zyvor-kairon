// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/zyvorai/kairon/internal/kaironctl/style"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

const drUsage = `usage:
  kaironctl dr get [PLAN]
  kaironctl dr status PLAN
  kaironctl dr failover [--planned] [--dry-run] [--yes] [--force] PLAN
  kaironctl dr test [--dry-run] PLAN
  kaironctl dr test-end [--dry-run] PLAN
Run failover and test on the site that should take over: the standby. failover
refuses a plan that is active or not Secondary unless --force, and asks for
confirmation (--yes is required when stdin is not a terminal).`

const drExamples = `  $ kaironctl dr status shop -n prod
  $ kaironctl dr test shop -n prod
  $ kaironctl dr test-end shop -n prod
  $ kaironctl dr failover shop -n prod --planned
  $ kaironctl dr failover shop -n prod --dry-run
  $ kaironctl dr failover shop -n prod --yes`

func cmdDR(ctx context.Context, kc *kube.Client, args []string) {
	namespace, args := nsFlag(args)
	ns := &namespace
	if len(args) < 1 {
		fatal(fmt.Errorf("%s", drUsage))
	}
	fs := flag.NewFlagSet("dr "+args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	planned := fs.Bool("planned", false, "failover only: have the reachable active site halt its Machines and take a final backup first")
	dryRun := fs.Bool("dry-run", false, "server-side dry run of failover/test/test-end: nothing changes")
	yes := fs.Bool("yes", false, "failover only: do not ask for confirmation (required when stdin is not a terminal)")
	force := fs.Bool("force", false, "failover only: proceed although the plan is not on the standby")
	// need parses the flags and returns the plan name; flags may come before
	// or after it.
	need := func() string {
		pos, err := parseInterspersed(fs, args[1:])
		if err != nil {
			fatal(err)
		}
		if len(pos) != 1 {
			fatal(fmt.Errorf("%s", drUsage))
		}
		return pos[0]
	}
	switch args[0] {
	case "get", "list":
		name, rest := "", args[1:]
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			name, rest = rest[0], rest[1:]
		}
		output := outputFlag(fs)
		parseFlags(fs, rest)
		if err := checkListOutput(*output); err != nil {
			fatal(err)
		}
		var items []model.MachineProtectionPlan
		if name != "" {
			p, err := kc.GetMachineProtectionPlan(ctx, *ns, name)
			if err != nil {
				fatal(err)
			}
			items = []model.MachineProtectionPlan{p}
		} else {
			list, err := kc.ListMachineProtectionPlansNamespace(ctx, *ns)
			if err != nil {
				fatal(err)
			}
			items = list
		}
		if items == nil {
			items = []model.MachineProtectionPlan{}
		}
		if done, err := writeList(os.Stdout, map[string]any{"apiVersion": "v1", "kind": "List", "items": items}, *output); done || err != nil {
			if err != nil {
				fatal(err)
			}
			break
		}
		printProtectionPlans(os.Stdout, items)
	case "status", "describe":
		output := outputFlag(fs)
		name := need()
		if err := checkListOutput(*output); err != nil {
			fatal(err)
		}
		p, err := kc.GetMachineProtectionPlan(ctx, *ns, name)
		if err != nil {
			fatal(err)
		}
		if done, err := writeList(os.Stdout, p, *output); done || err != nil {
			if err != nil {
				fatal(err)
			}
			break
		}
		printProtectionStatus(os.Stdout, p)
	case "failover", "test", "test-end":
		name := need()
		if err := runDRAction(ctx, kc, os.Stdout, os.Stdin, stdinIsTTY(), *ns, name, args[0], *planned, *dryRun, *yes, *force); err != nil {
			fatal(err)
		}
	default:
		fatal(fmt.Errorf("unknown dr action %q\n%s", args[0], drUsage))
	}
}

// parseInterspersed parses fs from args allowing flags before and after the
// positional arguments, and returns the positionals.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(joinBoolValues(fs, args)); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	return pos, nil
}

// drNotStandby explains why plan is not safe to fail over to, or "" when it is
// the inactive standby.
func drNotStandby(p model.MachineProtectionPlan) string {
	switch {
	case p.Status.Active:
		return "it is the active site (status.active is true)"
	case p.Spec.Role != model.ProtectionRoleSecondary:
		return fmt.Sprintf("its role is %s, not the standby (Secondary)", dash(p.Spec.Role))
	}
	return ""
}

func runDRAction(ctx context.Context, kc *kube.Client, w io.Writer, in io.Reader, interactive bool, ns, name, verb string, planned, dryRun, yes, force bool) error {
	action := model.ProtectionAction{Type: model.ProtectionActionFailover, ID: drActionID(), Planned: planned}
	switch verb {
	case "test":
		action.Type = model.ProtectionActionTest
	case "test-end":
		action.Type = model.ProtectionActionEndTest
	}
	if action.Type != model.ProtectionActionFailover {
		switch {
		case planned:
			return fmt.Errorf("--planned applies to failover only")
		case force:
			return fmt.Errorf("--force applies to failover only")
		}
	} else {
		p, err := kc.GetMachineProtectionPlan(ctx, ns, name)
		if err != nil {
			return err
		}
		if why := drNotStandby(p); why != "" {
			if !force {
				return fmt.Errorf("refusing to fail over plan %s/%s: %s. Run failover on the standby site, or pass --force to override", ns, name, why)
			}
			_, _ = fmt.Fprintf(w, "warning: --force: plan %s/%s is not the standby: %s\n", ns, name, why)
		}
		if !dryRun {
			what := fmt.Sprintf("Failing over plan %s/%s makes this site active", ns, name)
			if planned {
				what += " and halts the peer's Machines"
			}
			if err := confirmDestructive(w, in, interactive, yes, what); err != nil {
				return err
			}
			var cancel context.CancelFunc
			ctx, cancel = promptContext(ctx)
			defer cancel()
		}
	}
	if err := kc.PatchMachineProtectionPlan(withDryRun(ctx, dryRun), ns, name, map[string]any{"spec": map[string]any{"action": action}}); err != nil {
		return err
	}
	if dryRun {
		_, _ = fmt.Fprintln(w, style.Success(w, "machineprotectionplan/%s: %s would be requested %s", name, strings.ToLower(action.Type), dryRunNote))
		return nil
	}
	_, _ = fmt.Fprintln(w, style.Success(w, "machineprotectionplan/%s: %s %s requested; follow with `kaironctl dr status %s -n %s`", name, strings.ToLower(action.Type), action.ID, name, ns))
	return nil
}

func drActionID() string {
	return strconv.FormatInt(time.Now().UnixNano(), 36)
}

func printProtectionPlans(out io.Writer, items []model.MachineProtectionPlan) {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	defer func() { _ = w.Flush() }()
	_, _ = fmt.Fprintf(w, "NAME\tROLE\tPHASE\tACTIVE\tEPOCH\tRPO\tPEER\tMACHINES\n")
	for _, p := range items {
		peer := "-"
		if p.Status.Peer != nil {
			peer = map[bool]string{true: "reachable", false: "unreachable"}[p.Status.Peer.Reachable]
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%v\t%d\t%s\t%s\t%d\n", p.Metadata.Name, p.Spec.Role, dash(p.Status.Phase), p.Status.Active,
			p.Status.Epoch, seconds(p.Status.RPOSeconds), peer, len(p.Spec.Machines))
	}
}

func printProtectionStatus(out io.Writer, p model.MachineProtectionPlan) {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	defer func() { _ = w.Flush() }()
	st := p.Status
	_, _ = fmt.Fprintf(w, "Plan:\t%s/%s (%s)\nPhase:\t%s\nActive:\t%v (epoch %d)\nRPO:\t%s (objective %s)\n",
		p.Metadata.Namespace, p.Metadata.Name, p.Spec.Role, dash(st.Phase), st.Active, st.Epoch, seconds(st.RPOSeconds), dash(p.Spec.Objectives.RPO))
	if st.Message != "" {
		_, _ = fmt.Fprintf(w, "Message:\t%s\n", st.Message)
	}
	if pr := st.Peer; pr != nil {
		_, _ = fmt.Fprintf(w, "Peer:\t%s reachable=%v active=%v epoch=%d %s\n", p.Spec.Peer.Server, pr.Reachable, pr.Active, pr.Epoch, pr.Message)
	}
	_, _ = fmt.Fprint(w, "\nMachines:\n")
	_, _ = fmt.Fprintf(w, "  NAME\tRESTOREPOINT\tPOINTINTIME\tNOTE\n")
	for _, m := range st.Machines {
		pit := "-"
		if m.PointInTime != nil {
			pit = m.PointInTime.UTC().Format(time.RFC3339)
		}
		_, _ = fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", m.Name, dash(m.RestorePoint), pit, dash(m.Message))
	}
	for _, r := range []struct {
		kind string
		run  *model.ProtectionRun
	}{{"Failover", st.Failover}, {"Test", st.Test}} {
		if r.run == nil {
			continue
		}
		_, _ = fmt.Fprintf(w, "\n%s %s:\t%s planned=%v rto=%s dataLoss=%s restored=%v\n", r.kind, r.run.ID, r.run.Phase, r.run.Planned,
			seconds(r.run.RTOSeconds), seconds(r.run.DataLossSeconds), r.run.Restored)
		if r.run.Message != "" {
			_, _ = fmt.Fprintf(w, "  %s\n", r.run.Message)
		}
	}
	if h := st.Handoff; h != nil {
		_, _ = fmt.Fprintf(w, "\nHandoff %s:\t%s %v %s\n", h.ID, h.Phase, h.Backups, h.Message)
	}
	if lt := st.LastTest; lt != nil {
		_, _ = fmt.Fprintf(w, "\nLast test %s:\tsucceeded=%v scheduled=%v rto=%s %s\n", lt.ID, lt.Succeeded, lt.Scheduled, seconds(lt.RTOSeconds), lt.Message)
	}
	if st.NextTest != nil {
		_, _ = fmt.Fprintf(w, "Next test:\t%s (every %s)\n", st.NextTest.UTC().Format(time.RFC3339), p.Spec.Test.Every)
	}
	if n := len(p.Spec.Network.DNS); n > 0 {
		_, _ = fmt.Fprintf(w, "DNS:\t%d of %d records published here\n", st.DNSRecords, n)
	}
	for _, c := range st.Conditions {
		_, _ = fmt.Fprintf(w, "Condition %s=%s %s: %s\n", c.Type, c.Status, c.Reason, c.Message)
	}
}

func seconds(v *float64) string {
	if v == nil {
		return "-"
	}
	return (time.Duration(*v) * time.Second).String()
}
