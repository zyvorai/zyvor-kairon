// Copyright 2027 Zyvor · https://zyvor.dev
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
	"time"

	"github.com/zyvorai/kairon/internal/kaironctl/style"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

func cmdGet(ctx context.Context, kc *kube.Client, args []string) {
	args, wide := stripWideOutput(args)
	format, args, err := extractOutput(args)
	if err != nil {
		fatal(err)
	}
	ns, args := nsFlag(args)
	args, allNS := stripAllNamespaces(args)
	resource := "machines"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		resource = normalizeKind(args[0])
		args = args[1:]
	}
	fs := flag.NewFlagSet("get", flag.ExitOnError)
	var selectorFlag stringSliceFlag
	fs.Var(&selectorFlag, "selector", "label key=value every listed resource must carry (repeatable -- every pair must match); omitted lists every resource of this kind, exactly as before this flag existed")
	var shortSelector stringSliceFlag
	fs.Var(&shortSelector, "l", "short for --selector; several pairs may be joined with commas")
	// Parse repeatedly: flag.Parse stops at the first name, and flags may follow it.
	var names []string
	args = splitAttachedSelector(args)
	for {
		_ = fs.Parse(args)
		if fs.NArg() == 0 {
			break
		}
		names = append(names, fs.Arg(0))
		args = fs.Args()[1:]
	}
	pairs := []string(selectorFlag)
	for _, l := range shortSelector {
		pairs = append(pairs, strings.Split(l, ",")...)
	}
	selector, err := parseKeyValues(pairs)
	if err != nil {
		fatal(err)
	}
	if len(names) > 0 {
		if allNS {
			fatal(fmt.Errorf("get: a resource cannot be fetched by name across all namespaces; use -n NAMESPACE"))
		}
		if len(selector) > 0 {
			fatal(fmt.Errorf("get: give names or --selector, not both"))
		}
		objects, err := getNamed(ctx, kc, resource, ns, names)
		if err != nil {
			fatal(err)
		}
		if format != "" {
			if err := printNamed(os.Stdout, resource, objects, format); err != nil {
				fatal(err)
			}
			return
		}
	}
	if format != "" {
		if allNS {
			err = getStructuredAllNamespaces(ctx, kc, os.Stdout, resource, selector, format)
		} else {
			err = getStructured(ctx, kc, os.Stdout, resource, ns, selector, format)
		}
		if err != nil {
			fatal(err)
		}
		return
	}
	if allNS {
		if err := getAllNamespaces(ctx, kc, os.Stdout, resource, selector, func(w io.Writer, ns string) {
			printGetTable(ctx, kc, w, resource, ns, names, selector, wide)
		}); err != nil {
			fatal(err)
		}
		return
	}
	printGetTable(ctx, kc, os.Stdout, resource, ns, names, selector, wide)
}

// splitAttachedSelector rewrites kubectl's "-lk=v" to "-l k=v"; the flag
// package would read it as a flag named "lk".
func splitAttachedSelector(args []string) []string {
	out := make([]string, 0, len(args))
	for i, a := range args {
		if a == "--" {
			return append(out, args[i:]...)
		}
		if len(a) > 2 && strings.HasPrefix(a, "-l") && a[2] != '=' && strings.Contains(a, "=") {
			out = append(out, "-l", a[2:])
			continue
		}
		out = append(out, a)
	}
	return out
}

// printGetTable writes the default table of `kaironctl get` for one namespace.
func printGetTable(ctx context.Context, kc *kube.Client, w io.Writer, resource, ns string, names []string, selector map[string]string, wide bool) {
	switch resource {
	case "machine", "machines", "vm", "vms":
		items, err := kc.ListMachinesNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(m model.Machine) model.ObjectMeta { return m.Metadata })
		if wide {
			_, _ = fmt.Fprintf(w, "NAME\tNODE\tPHASE\tCPU\tMEMORY\tIP\tHIBERNATED\tAGE\tINSTANCETYPE\tIMAGE\n")
		} else {
			_, _ = fmt.Fprintf(w, "NAME\tNODE\tPHASE\tCPU\tMEMORY\tIP\tHIBERNATED\n")
		}
		for _, m := range items {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s", m.Metadata.Name, dash(m.Spec.NodeName), style.Phase(os.Stdout, m.DisplayPhase()), m.Spec.Resources.CPU, m.Spec.Resources.Memory, dash(m.Status.GuestIP), hibernatedColumn(m))
			if wide {
				_, _ = fmt.Fprintf(w, "\t%s\t%s\t%s", auditAge(time.Now(), m.Metadata.CreationTimestamp), dash(m.Spec.InstanceTypeName), machineImageColumn(m))
			}
			_, _ = fmt.Fprintln(w)
		}
		// The table has no room for why a machine is in Error; say so on stderr so scripts reading the table are unaffected.
		for _, line := range machineErrorReasons(items) {
			fmt.Fprintln(os.Stderr, line)
		}
	case "migration", "migrations", "machinemigrations":
		items, err := kc.ListMachineMigrationsNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(m model.MachineMigration) model.ObjectMeta { return m.Metadata })
		machineNode := map[string]string{}
		if ms, err := kc.ListMachinesNamespace(ctx, ns); err == nil {
			for _, m := range ms {
				machineNode[m.Metadata.Name] = m.Spec.NodeName
			}
		}
		_, _ = fmt.Fprintf(w, "NAME\tMACHINE\tSTRATEGY\tSOURCE\tTARGET\tPHASE\n")
		for _, m := range items {
			strategy, source, target := migrationColumns(m, machineNode[m.Spec.MachineName])
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", m.Metadata.Name, m.Spec.MachineName, dash(strategy), dash(source), dash(target), style.Phase(os.Stdout, m.Status.Phase))
		}
	case "snapshot", "snapshots", "machinesnapshots":
		items, err := kc.ListMachineSnapshotsNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(s model.MachineSnapshot) model.ObjectMeta { return s.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tMACHINE\tPHASE\tREADY\tCONSISTENCY\tMESSAGE\n")
		for _, s := range items {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", s.Metadata.Name, s.Spec.MachineName, style.Phase(os.Stdout, s.Status.Phase), style.BoolReady(os.Stdout, s.Status.ReadyToUse), dash(s.Status.Consistency), dash(shortMessage(s.Status.Message, 100)))
		}
	case "restore", "restores", "machinesnapshotrestores":
		items, err := kc.ListMachineSnapshotRestoresNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(r model.MachineSnapshotRestore) model.ObjectMeta { return r.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tSNAPSHOT\tCLAIM\tPHASE\n")
		for _, r := range items {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.Metadata.Name, r.Spec.SnapshotName, dash(r.Status.RestoredClaimName), style.Phase(os.Stdout, r.Status.Phase))
		}
	case "export", "exports", "machineexport", "machineexports":
		items, err := kc.ListMachineExportsNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(e model.MachineExport) model.ObjectMeta { return e.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tMACHINE\tFORMAT\tPHASE\tNODE\n")
		for _, e := range items {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", e.Metadata.Name, e.Spec.MachineName, dash(e.Status.Format), style.Phase(os.Stdout, e.Status.Phase), dash(e.Status.NodeName))
		}
	case "backup", "backups", "machinebackups":
		items, err := kc.ListMachineBackupsNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(b model.MachineBackup) model.ObjectMeta { return b.Metadata })
		printBackups(w, items)
	case "backuprestore", "backuprestores", "machinebackuprestores":
		items, err := kc.ListMachineBackupRestoresNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(r model.MachineBackupRestore) model.ObjectMeta { return r.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tBACKUP\tMACHINE\tPHASE\tMESSAGE\n")
		for _, r := range items {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", r.Metadata.Name, r.Spec.BackupName, dash(r.Status.MachineName), style.Phase(os.Stdout, r.Status.Phase), dash(friendlyRestoreMessage(r.Status.Message)))
		}
	case "quota", "quotas", "machinequotas":
		items, err := kc.ListMachineQuotasNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(q model.MachineQuota) model.ObjectMeta { return q.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tMAXMACHINES\tMAXCPU\tMAXMEMORY\tUSEDMACHINES\tUSEDCPU\tUSEDMEMORYMIB\tENFORCED\n")
		var notEnforced []string
		for _, q := range items {
			maxMachines := "-"
			if q.Spec.MaxMachines != nil {
				maxMachines = strconv.Itoa(*q.Spec.MaxMachines)
			}
			enforced := "-"
			if c, ok := model.FindCondition(q.Status.Conditions, model.ConditionValid); ok {
				enforced = "yes"
				if c.Status == "False" {
					enforced = "no"
					notEnforced = append(notEnforced, fmt.Sprintf("quota/%s in namespace %s is not enforced: %s", q.Metadata.Name, ns, c.Message))
				}
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%d\t%d\t%s\n", q.Metadata.Name, maxMachines, dash(q.Spec.MaxTotalCPU), dash(q.Spec.MaxTotalMemory), q.Status.UsedMachines, q.Status.UsedTotalCPUCores, q.Status.UsedTotalMemoryMiB, enforced)
		}
		for _, line := range notEnforced {
			fmt.Fprintln(os.Stderr, line)
		}
	case "budget", "budgets", "machinedisruptionbudgets":
		items, err := kc.ListMachineDisruptionBudgetsNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(b model.MachineDisruptionBudget) model.ObjectMeta { return b.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tMINAVAILABLE\tMAXUNAVAILABLE\tEXPECTED\tHEALTHY\tDESIRED\tALLOWED\n")
		for _, b := range items {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%d\t%d\t%d\n", b.Metadata.Name, dash(b.Spec.MinAvailable), dash(b.Spec.MaxUnavailable), b.Status.ExpectedMachines, b.Status.CurrentHealthy, b.Status.DesiredHealthy, b.Status.DisruptionsAllowed)
		}
	case "machineset", "machinesets":
		items, err := kc.ListMachineSetsNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(s model.MachineSet) model.ObjectMeta { return s.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tSTRATEGY\tREPLICAS\tREADY\tUPDATED\tPAUSED\n")
		for _, s := range items {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%d\t%t\n", s.Metadata.Name, dash(defaultStrategy(s.Spec.Strategy)), s.Spec.Replicas, s.Status.ReadyReplicas, s.Status.UpdatedReplicas, s.Spec.Paused)
		}
	case "machinepool", "machinepools":
		items, err := kc.ListMachinePoolsNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(p model.MachinePool) model.ObjectMeta { return p.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tWARM\tREADY\tCLAIMED\tWARM-STATE\n")
		for _, p := range items {
			warm := p.Spec.WarmPowerState
			if warm == "" {
				warm = "Running"
			}
			_, _ = fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%s\n", p.Metadata.Name, p.Spec.Replicas, p.Status.ReadyReplicas, p.Status.Claimed, warm)
		}
	case "machineclaim", "machineclaims", "claim", "claims":
		items, err := kc.ListMachineClaimsNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(c model.MachineClaim) model.ObjectMeta { return c.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tPOOL\tPHASE\tMACHINE\tBIND-MS\tACTIVE\tSUSPENDED\tVCPU-S\n")
		for _, c := range items {
			u := c.Status.Usage
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\t%s\t%.0f\n", c.Metadata.Name, c.Spec.PoolName, style.Phase(os.Stdout, dash(c.Status.Phase)), dash(c.Status.MachineName), c.Status.BindMillis,
				time.Duration(u.ActiveSeconds)*time.Second, time.Duration(u.SuspendedSeconds)*time.Second, u.VCPUSeconds)
		}
	case "agentsession", "agentsessions", "asess":
		items, err := kc.ListAgentSessionsNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(s model.AgentSession) model.ObjectMeta { return s.Metadata })
		writeAgentSessions(w, items)
	case "instancetype", "instancetypes", "machineinstancetypes":
		items, err := kc.ListMachineInstanceTypesNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(it model.MachineInstanceType) model.ObjectMeta { return it.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tCPU\tMEMORY\n")
		for _, it := range items {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", it.Metadata.Name, dash(it.Spec.Resources.CPU), dash(it.Spec.Resources.Memory))
		}
	case "clusterinstancetype", "clusterinstancetypes", "machineclusterinstancetypes", "mcit":
		items, err := kc.ListMachineClusterInstanceTypes(ctx)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(it model.MachineClusterInstanceType) model.ObjectMeta { return it.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tCPU\tMEMORY\n")
		for _, it := range items {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", it.Metadata.Name, dash(it.Spec.Resources.CPU), dash(it.Spec.Resources.Memory))
		}
	case "preference", "preferences", "machinepreferences", "mpref":
		items, err := kc.ListMachinePreferencesNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(p model.MachinePreference) model.ObjectMeta { return p.Metadata })
		printPreferences(w, itemsPreferenceRows(items, func(p model.MachinePreference) (string, model.MachinePreferenceSpec) { return p.Metadata.Name, p.Spec }))
	case "clusterpreference", "clusterpreferences", "machineclusterpreferences", "mcpref":
		items, err := kc.ListMachineClusterPreferences(ctx)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(p model.MachineClusterPreference) model.ObjectMeta { return p.Metadata })
		printPreferences(w, itemsPreferenceRows(items, func(p model.MachineClusterPreference) (string, model.MachinePreferenceSpec) {
			return p.Metadata.Name, p.Spec
		}))
	case "migrationpolicy", "migrationpolicies":
		items, err := kc.ListMigrationPoliciesNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(p model.MigrationPolicy) model.ObjectMeta { return p.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tBANDWIDTHMBPS\tACTIVEMIGRATIONS\n")
		for _, p := range items {
			bw := "-"
			if p.Spec.BandwidthMbps != 0 {
				bw = strconv.FormatUint(p.Spec.BandwidthMbps, 10)
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\t%d\n", p.Metadata.Name, bw, p.Status.ActiveMigrations)
		}
	case "virtualnetwork", "virtualnetworks", "vnet", "vnets":
		items, err := kc.ListVirtualNetworksNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(v model.VirtualNetwork) model.ObjectMeta { return v.Metadata })
		printVirtualNetworks(w, items)
	case "backuppolicy", "backuppolicies", "machinebackuppolicies":
		items, err := kc.ListMachineBackupPoliciesNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(p model.MachineBackupPolicy) model.ObjectMeta { return p.Metadata })
		printBackupPolicies(w, items)
	case "snapshotschedule", "snapshotschedules", "machinesnapshotschedules":
		items, err := kc.ListMachineSnapshotSchedulesNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(s model.MachineSnapshotSchedule) model.ObjectMeta { return s.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tINTERVALSECONDS\tSTARTINGDEADLINE\tSUSPEND\tLASTRUN\tLASTCOUNT\tNEXTRUN\n")
		for _, s := range items {
			lastRun := "-"
			if !s.Status.LastRunTime.IsZero() {
				lastRun = s.Status.LastRunTime.Format(time.RFC3339)
			}
			deadline := "-"
			if s.Spec.StartingDeadlineSeconds > 0 {
				deadline = strconv.Itoa(s.Spec.StartingDeadlineSeconds)
			}
			interval := strconv.Itoa(s.Spec.IntervalSeconds)
			if s.Spec.DailyAt != "" {
				interval = "daily@" + s.Spec.DailyAt
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%t\t%s\t%d\t%s\n", s.Metadata.Name, interval, deadline, s.Spec.Suspend, lastRun, s.Status.LastRunSnapshotCount, formatNextRun(s))
		}
	// networkpolicy/securitygroup: MachineNetworkPolicy and
	// NetworkSecurityGroup drive FluxVM's real eBPF/TC enforcement (see
	// docs/guides/network-policy.md) but, unlike every other kind here,
	// previously had no kaironctl support at all -- an operator debugging
	// "why is my traffic blocked" could reach for the four network-*
	// diagnostic endpoints but couldn't even list the policy objects
	// themselves without kubectl.
	case "networkpolicy", "networkpolicies", "machinenetworkpolicies":
		items, err := kc.ListMachineNetworkPoliciesNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(p model.MachineNetworkPolicy) model.ObjectMeta { return p.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tTARGET\tDEFAULTALLOW\tPHASE\tSYNCED\n")
		for _, p := range items {
			target := dash(p.Spec.MachineName)
			if target == "-" && len(p.Spec.Selector) > 0 {
				target = fmt.Sprintf("selector(%d)", len(p.Spec.Selector))
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\t%t\t%s\t%s\n", p.Metadata.Name, target, p.Spec.Policy.DefaultAllow, style.Phase(os.Stdout, p.Status.Phase), style.BoolReady(os.Stdout, p.Status.EffectiveSynced))
		}
	case "securitygroup", "securitygroups", "networksecuritygroups":
		items, err := kc.ListNetworkSecurityGroupsNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(g model.NetworkSecurityGroup) model.ObjectMeta { return g.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tGROUPNAME\tPRIORITY\tDEFAULTALLOW\tPHASE\tAPPLIEDON\n")
		for _, g := range items {
			groupName := g.Spec.GroupName
			if groupName == "" {
				groupName = g.Metadata.Name
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\t%d\t%t\t%s\t%s\n", g.Metadata.Name, groupName, g.Spec.Priority, g.Spec.Policy.DefaultAllow, style.Phase(os.Stdout, g.Status.Phase), dash(g.Status.AppliedOn))
		}
	// node/nodes: the real Kubernetes core Node object internal/scheduler
	// itself already reads (spec.taints, spec.unschedulable) to decide
	// where a Machine can land -- see internal/scheduler.go's own
	// toleratesTaint/eligible -- but which previously had no kaironctl
	// support at all, the exact same "no CLI access short of raw kubectl"
	// gap networkpolicy/securitygroup above closed for those two kinds.
	// That gap became sharper the moment Node taints started actually
	// gating scheduling (see 2fd0257): an operator asking "why won't my
	// Machine schedule onto NODE" now has a real reason to look at a
	// node's taints, and had no kaironctl way to do so. Unlike every other
	// case above, NODE is cluster-scoped -- ns (from --namespace/-n) is
	// simply unused here, exactly as it already is for any flag a given
	// kind's underlying API doesn't have.
	case "node", "nodes":
		items, err := kc.ListNodes(ctx)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(n model.Node) model.ObjectMeta { return n.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tREADY\tUNSCHEDULABLE\tTAINTS\n")
		for _, n := range items {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%t\t%s\n", n.Metadata.Name, nodeReadyStatus(n), n.Spec.Unschedulable, nodeTaintsSummary(n))
		}
	case "nodetopology", "nodetopologies", "knt":
		items, err := kc.ListNodeTopologies(ctx)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(t model.NodeTopology) model.ObjectMeta { return t.Metadata })
		machines, merr := kc.ListMachines(ctx)
		printNodeTopologyTable(w, items, machines, merr == nil)
	case "acceleratorprofile", "acceleratorprofiles", "machineacceleratorprofile", "machineacceleratorprofiles", "kmap":
		items, err := kc.ListMachineAcceleratorProfiles(ctx)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(p model.MachineAcceleratorProfile) model.ObjectMeta { return p.Metadata })
		_, _ = fmt.Fprintf(w, "NAME\tCLASS\tCOUNT\tPROFILE\tREADY\tCAPACITY\tMACHINES\n")
		for _, p := range items {
			class, count := p.Spec.Class, p.Spec.Count
			if class == "" {
				class = model.DeviceClassGPU
			}
			if count == 0 {
				count = 1
			}
			ready := "-"
			if c, ok := model.FindCondition(p.Status.Conditions, model.AcceleratorProfileReady); ok {
				ready = c.Status
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%d\t%d\n", p.Metadata.Name, class, count, dash(p.Spec.Profile), ready, p.Status.Capacity, p.Status.Machines)
		}
	case "protectionplan", "protectionplans", "machineprotectionplan", "machineprotectionplans", "kmpp":
		items, err := kc.ListMachineProtectionPlansNamespace(ctx, ns)
		if err != nil {
			fatal(err)
		}
		items = getFilter(items, selector, names, func(p model.MachineProtectionPlan) model.ObjectMeta { return p.Metadata })
		printProtectionPlans(w, items)
	case "macnetwork", "macnetworks", "kmn":
		// ListMacNetworks is cluster-wide; keep -n/--namespace's meaning
		// the same as for every other namespaced kind, like `mac networks`.
		all, err := kc.ListMacNetworks(ctx)
		if err != nil {
			fatal(err)
		}
		var items []model.MacNetwork
		for _, n := range all {
			if n.Namespace() == ns {
				items = append(items, n)
			}
		}
		items = getFilter(items, selector, names, func(n model.MacNetwork) model.ObjectMeta { return n.Metadata })
		printMacNetworks(w, items)
	default:
		k, ok := lookupRawKind(resource)
		if !ok {
			fatal(unknownResource(resource))
		}
		if err := getRawKind(ctx, kc, w, k, ns, selector, names); err != nil {
			fatal(err)
		}
	}
}

// cmdTop is kaironctl's kubectl-top-style view of live, cgroup-derived
// resource usage: `kaironctl top machines` prints each Machine's own
// Status.ResourceUsage (populated by internal/agent/agent.go straight from
// FluxVM's GET /v1/vms/{id}/stats -- see ResourceUsage's own doc comment),
// and `kaironctl top nodes` rolls those same per-Machine samples up by
// Spec.NodeName -- the fleet-wide, per-host hotspot view `kaironctl get
// machines` alone can't answer without an operator mentally grouping and
// summing rows themselves. Deliberately reuses exactly the data every
// Machine already reports rather than adding a new metrics pipeline: no new
// endpoint, no new controller-side aggregation, nothing to keep in sync --
// a rendering of state that already exists, the same "already-collected
// data, just not previously surfaced" shape as `kaironctl get nodes`
// itself.
//
// Like cmdGet, --selector k=v (repeatable) narrows which Machines count,
// via the exact same selectorFilter/model.LabelsMatch semantics; an empty
// selector means every Machine, never "none". "top machines" defaults to
// -n/--namespace exactly like "get machines" (cluster-wide only via an
// explicit selector isn't offered here, matching every other namespaced
// verb in this file); "top nodes" is cluster-wide by construction (a
// Machine's Spec.NodeName can span namespaces onto the same physical node),
// so -n/--namespace has no effect there, the same "ns silently unused for a

type preferenceRow struct {
	name string
	spec model.MachinePreferenceSpec
}

func itemsPreferenceRows[T any](items []T, f func(T) (string, model.MachinePreferenceSpec)) []preferenceRow {
	rows := make([]preferenceRow, 0, len(items))
	for _, it := range items {
		name, spec := f(it)
		rows = append(rows, preferenceRow{name: name, spec: spec})
	}
	return rows
}

func printPreferences(w io.Writer, rows []preferenceRow) {
	_, _ = fmt.Fprintf(w, "NAME\tGUEST-OS\tBACKEND\tARCH\tSECUREBOOT\tTPM\tGUESTAGENT\n")
	for _, r := range rows {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%t\t%t\t%t\n", r.name, dash(r.spec.GuestOS), dash(r.spec.Backend), dash(r.spec.Architecture), r.spec.SecureBoot, r.spec.TPM, r.spec.GuestAgent)
	}
}

// hibernatedColumn is the HIBERNATED cell of `get machines`: the status of
// the Hibernated condition kairon-node sets (True while the guest state is
// saved, False after a resume or failed hibernate), "-" if it never
// hibernated. Mirrors the CRD's Hibernated printer column.
func hibernatedColumn(m model.Machine) string {
	c, _ := model.FindCondition(m.Status.Conditions, "Hibernated")
	return dash(c.Status)
}

// stripWideOutput removes "-o wide" (also -o=wide, --output wide,
// --output=wide) from args. wide is not a structured format: it prints the
// same table as the default with extra columns, so extractOutput never sees it.
func stripWideOutput(args []string) ([]string, bool) {
	rest := make([]string, 0, len(args))
	wide := false
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case (a == "-o" || a == "--output") && i+1 < len(args) && args[i+1] == "wide":
			wide = true
			i++
		case a == "-o=wide" || a == "--output=wide":
			wide = true
		default:
			rest = append(rest, a)
		}
	}
	return rest, wide
}

// machineImageColumn names a Machine's boot image: its node path, else the
// download URL or OCI reference it is imported from.
func machineImageColumn(m model.Machine) string {
	if m.Spec.Image.Path != "" {
		return m.Spec.Image.Path
	}
	if src := m.Spec.Image.Source; src != nil {
		if src.OCI != "" {
			return src.OCI
		}
		return dash(src.HTTPURL)
	}
	return "-"
}

// machineErrorReasons is one "machine/NAME in namespace NS: Error: MESSAGE" line for each machine in phase Error that carries a status message.
func machineErrorReasons(items []model.Machine) []string {
	var out []string
	for _, m := range items {
		if m.Status.Phase == "Error" && m.Status.Message != "" {
			name := m.Metadata.Name
			if m.Metadata.Namespace != "" {
				name += " in namespace " + m.Metadata.Namespace
			}
			out = append(out, fmt.Sprintf("machine/%s: Error: %s", name, shortMessage(m.Status.Message, 300)))
		}
	}
	return out
}
