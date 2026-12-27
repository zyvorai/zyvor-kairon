// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/zyvorai/kairon/internal/controller"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

func cmdMigrate(ctx context.Context, kc *kube.Client, args []string) {
	if len(args) < 1 {
		fatal(fmt.Errorf("usage: kaironctl migrate MACHINE [--strategy auto|live|cold|adaptive] [flags]"))
	}
	machine := args[0]
	fs := flag.NewFlagSet("migrate", flag.ExitOnError)
	ns := fs.String("namespace", "default", "namespace")
	name := fs.String("name", "", "MachineMigration name")
	f := migrateFlags{}
	fs.StringVar(&f.strategy, "strategy", "auto", "auto|live|cold|adaptive (adaptive is a live migration steered by kairon-node's adaptive engine; experimental)")
	fs.StringVar(&f.target, "target-node", "", "target Kubernetes node; empty lets the scheduler choose")
	fs.StringVar(&f.mode, "mode", "pre-copy", "pre-copy|post-copy")
	fs.Uint64Var(&f.bandwidth, "bandwidth-mbps", 0, "migration adapter bandwidth limit (with --strategy adaptive and --adaptive-bandwidth, the starting value)")
	fs.Uint64Var(&f.downtime, "max-downtime-ms", 0, "maximum requested downtime")
	fs.UintVar(&f.multifd, "multifd-channels", 0, "QEMU multifd channels (0 disables explicit setting)")
	fs.StringVar(&f.migrationNetwork, "migration-network", "", "migration network name configured on the target node's adapter (-migration-network name=ip); empty uses the adapter's default advertise address")
	fs.StringVar(&f.progressTimeout, "progress-timeout", "", "adaptive: how long remaining RAM may fail to shrink before the transfer counts as stalled, e.g. 30s")
	fs.StringVar(&f.completionTimeoutPerGiB, "completion-timeout-per-gib", "", "adaptive: abort after guest RAM in GiB times this, e.g. 120s")
	fs.BoolVar(&f.autoConverge, "auto-converge", false, "adaptive: throttle guest vCPUs when the transfer stalls")
	fs.Uint64Var(&f.dirtyRateThreshold, "dirty-rate-threshold-mbps", 0, "adaptive: start auto-converge once the guest dirties memory this fast")
	fs.BoolVar(&f.postCopy, "post-copy", false, "adaptive: allow switching a stalled transfer to post-copy (a failure after the switch needs operator recovery)")
	fs.StringVar(&f.postCopyAfter, "post-copy-after", "", "adaptive: switch to post-copy once the transfer has run this long, e.g. 90s")
	fs.StringVar(&f.compression, "compression", "", "adaptive: multifd compression, none|zlib|zstd")
	fs.UintVar(&f.compressionLevel, "compression-level", 0, "adaptive: compression level (zstd 1-20, zlib 1-9)")
	fs.Uint64Var(&f.maxBandwidth, "max-bandwidth-mbps", 0, "adaptive: bandwidth ceiling")
	fs.BoolVar(&f.adaptiveBandwidth, "adaptive-bandwidth", false, "adaptive: raise bandwidth towards --max-bandwidth-mbps while throughput keeps up")
	fs.BoolVar(&f.fallbackToCold, "fallback-to-cold", false, "continue as a cold migration (Machine is stopped for the move) if a live migration is blocked before the source was touched")
	dryRun := fs.Bool("dry-run", false, "create the MachineMigration with dryRun=All: admission (budgets, policies) runs, nothing is stored")
	parseFlags(fs, args[1:])
	f.set = map[string]bool{}
	fs.Visit(func(fl *flag.Flag) { f.set[fl.Name] = true })
	spec, err := f.spec(machine)
	if err != nil {
		fatal(err)
	}
	if *name == "" {
		*name = resourceName("migration-" + machine + "-" + time.Now().UTC().Format("20060102-150405"))
	}
	migration := model.MachineMigration{
		TypeMeta: model.TypeMeta{APIVersion: model.APIVersion, Kind: model.KindMachineMigration},
		Metadata: model.ObjectMeta{Name: *name, Namespace: *ns},
		Spec:     spec,
	}
	if err := requireMigratableMachine(ctx, kc, *ns, machine, spec.Strategy); err != nil {
		fatal(err)
	}
	if err := requireTargetNode(ctx, kc, f.target); err != nil {
		fatal(err)
	}
	if *dryRun {
		if _, err := kc.DryRunCreateMachineMigration(ctx, *ns, migration); err != nil {
			fatal(err)
		}
		okf("machinemigration/%s would be created (server dry run: admission accepted it, nothing changed)", *name)
		return
	}
	out, err := kc.CreateMachineMigration(ctx, *ns, migration)
	if err != nil {
		fatal(err)
	}
	okf("machinemigration/%s created", out.Metadata.Name)
	if reason := watchMigrationStart(ctx, kc, *ns, out.Metadata.Name); reason != "" {
		fmt.Fprintln(os.Stderr, reason)
		fmt.Fprintf(os.Stderr, "run `kaironctl describe migration %s` for details\n", out.Metadata.Name)
	}
}

// migrateWatchWindow and migrateWatchInterval bound how long migrate watches the new MachineMigration for an
// immediate Blocked or Failed verdict before returning.
var (
	migrateWatchWindow   = 5 * time.Second
	migrateWatchInterval = time.Second
)

// watchMigrationStart polls the MachineMigration briefly and returns "migration NAME is Blocked: reason" (or
// Failed/Cancelled) when kairon-controller refuses it straight away, "" otherwise.
func watchMigrationStart(ctx context.Context, kc *kube.Client, ns, name string) string {
	deadline := time.Now().Add(migrateWatchWindow)
	for {
		mig, err := kc.GetMachineMigration(ctx, ns, name)
		if err == nil && !migrationStillPending(mig.Status.Phase) {
			return migrationVerdict(name, mig.Status)
		}
		if !time.Now().Add(migrateWatchInterval).Before(deadline) {
			return ""
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(migrateWatchInterval):
		}
	}
}

// migrationVerdict says why a migration ended Blocked, Failed or Cancelled; "" for Succeeded.
func migrationVerdict(name string, st model.MachineMigrationStatus) string {
	if st.Phase == "Succeeded" {
		return ""
	}
	if st.Message == "" {
		return fmt.Sprintf("migration %s is %s (no reason reported yet)", name, st.Phase)
	}
	return fmt.Sprintf("migration %s is %s: %s", name, st.Phase, st.Message)
}

// requireMigratableMachine rejects a migration the controller could never run: of a Machine that does not
// exist, or a cold (or auto, which the controller runs cold) move of a Machine whose disk only its node holds.
// An identity that may not read Machines is left to the controller.
func requireMigratableMachine(ctx context.Context, kc *kube.Client, ns, name, strategy string) error {
	if kc == nil {
		return nil
	}
	m, err := kc.GetMachine(ctx, ns, name)
	if err != nil {
		if kube.IsForbidden(err) {
			return nil
		}
		return fmt.Errorf("machine/%s: %w", name, err)
	}
	if s := strings.ToLower(strings.TrimSpace(strategy)); (s == "" || s == "auto" || s == "cold") && m.HasKeptDisk() {
		return fmt.Errorf("machine/%s cannot be moved cold: %s", name, model.KeptDiskBlocksMove)
	}
	return nil
}

// requireTargetNode rejects a --target-node that is not a node of the cluster, listing the nodes there are.
// Empty target (let the scheduler choose) is always accepted.
func requireTargetNode(ctx context.Context, kc *kube.Client, target string) error {
	if target == "" || kc == nil {
		return nil
	}
	nodes, err := kc.ListNodes(ctx)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if n.Metadata.Name == target {
			return nil
		}
		names = append(names, n.Metadata.Name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return fmt.Errorf("--target-node %q: the cluster reports no nodes", target)
	}
	return fmt.Errorf("--target-node %q is not a node of this cluster; nodes: %s", target, strings.Join(names, ", "))
}

type migrateFlags struct {
	strategy, target, mode, migrationNetwork string
	bandwidth, downtime                      uint64
	multifd                                  uint

	progressTimeout, completionTimeoutPerGiB, postCopyAfter, compression string
	autoConverge, postCopy, adaptiveBandwidth                            bool
	dirtyRateThreshold, maxBandwidth                                     uint64
	compressionLevel                                                     uint

	// set holds the flags given on the command line, so adaptive overrides
	// only replace policy values the user actually chose.
	set            map[string]bool
	fallbackToCold bool
}

var adaptiveFlagNames = []string{"progress-timeout", "completion-timeout-per-gib", "auto-converge", "dirty-rate-threshold-mbps", "post-copy", "post-copy-after", "compression", "compression-level", "max-bandwidth-mbps", "adaptive-bandwidth"}

func (f migrateFlags) spec(machine string) (model.MachineMigrationSpec, error) {
	if f.multifd > 255 {
		return model.MachineMigrationSpec{}, fmt.Errorf("--multifd-channels must be <= 255")
	}
	spec := model.MachineMigrationSpec{MachineName: machine, Strategy: f.strategy, TargetNode: f.target, Mode: f.mode, BandwidthMbps: f.bandwidth, MaxDowntimeMs: f.downtime, MultifdChannels: uint8(f.multifd), MigrationNetwork: f.migrationNetwork, FallbackToCold: f.fallbackToCold}
	if f.strategy != model.MigrationTuningAdaptive {
		for _, n := range adaptiveFlagNames {
			if f.set[n] {
				return spec, fmt.Errorf("--%s needs --strategy adaptive", n)
			}
		}
		return spec, nil
	}
	spec.Strategy = "live"
	a := &model.MachineMigrationAdaptiveSpec{ProgressTimeout: f.progressTimeout, CompletionTimeoutPerGiB: f.completionTimeoutPerGiB}
	if f.set["auto-converge"] || f.set["dirty-rate-threshold-mbps"] {
		a.AutoConverge = &model.MigrationAutoConverge{Enabled: f.autoConverge || f.dirtyRateThreshold > 0, DirtyRateThresholdMbps: f.dirtyRateThreshold}
	}
	if f.set["post-copy"] || f.set["post-copy-after"] {
		a.PostCopy = &model.MigrationPostCopy{Enabled: f.postCopy || f.postCopyAfter != "", TriggerAfter: f.postCopyAfter}
	}
	if f.compression != "" || f.set["compression-level"] {
		if f.compressionLevel > 20 {
			return spec, fmt.Errorf("--compression-level must be <= 20")
		}
		algorithm := f.compression
		if algorithm == "" {
			algorithm = model.MigrationCompressionZstd
		}
		a.Compression = &model.MigrationCompression{Algorithm: algorithm, Level: uint8(f.compressionLevel)}
		if algorithm != model.MigrationCompressionNone && spec.MultifdChannels == 0 {
			spec.MultifdChannels = 2
		}
	}
	if f.set["max-bandwidth-mbps"] || f.set["adaptive-bandwidth"] {
		a.Bandwidth = &model.MigrationBandwidth{MaxMbps: f.maxBandwidth, Adaptive: f.adaptiveBandwidth}
	}
	if err := controller.ValidateAdaptiveSpec(*a); err != nil {
		return spec, err
	}
	spec.Adaptive = a
	return spec, nil
}

// migrationStillPending reports whether a MachineMigration has NOT yet
// reached one of its real terminal phases (Succeeded/Failed/Blocked/
// Cancelled) -- deliberately different from internal/controller/disruption.go's
// own isTerminalMigrationPhase, which treats "" as terminal too, for that
// function's narrower "does this count toward a budget's currentHealthy"
// purpose. Here "" means "just created, not yet reconciled by
// kairon-controller" -- exactly the case evacuatePass must NOT treat as
// safe to recreate. Found the hard way against a real cluster: running
// evacuate twice in quick succession (within one reconcile interval, before
// kairon-controller had advanced the first migration's phase past "")
// created a real duplicate MachineMigration for the same Machine.
func migrationStillPending(phase string) bool {
	switch phase {
	case "Succeeded", "Failed", "Blocked", "Cancelled":
		return false
	}
	return true
}

// migrationColumns are the STRATEGY, SOURCE and TARGET cells of `get migrations`. Status wins; before
// kairon-controller has filled it in they come from the spec (strategy, requested target node), and the source
// is the node the Machine is on while the migration has not finished (machineNode, "" when unknown).
func migrationColumns(m model.MachineMigration, machineNode string) (strategy, source, target string) {
	strategy = m.Status.EffectiveStrategy
	if strategy == "" {
		strategy = m.Spec.Strategy
	}
	source = m.Status.SourceNode
	if source == "" && m.Status.Phase != "Succeeded" {
		source = machineNode
	}
	target = m.Status.TargetNode
	if target == "" {
		target = m.Spec.TargetNode
	}
	return strategy, source, target
}
