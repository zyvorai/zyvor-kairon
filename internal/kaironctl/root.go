// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zyvorai/kairon/internal/kaironctl/style"
	"github.com/zyvorai/kairon/internal/kube"
)

// Options carries process-wide CLI settings shared by root and subcommands.
type Options struct {
	Name      string // "kaironctl" or "kubectl kairon"
	Version   string
	Namespace string
	Color     string
}

// Run dispatches one kaironctl invocation and returns the process exit
// code -- args is the command line without the program name itself
// (os.Args[1:]), the same convention kubectl hands a plugin binary.
// Prefer RunAs when the binary display name differs (kubectl-kairon).
func Run(args []string, version string) int {
	return RunAs("kaironctl", args, version)
}

// RunAs is Run with an explicit root command name for help banners.
func RunAs(name string, args []string, version string) int {
	opts := &Options{Name: name, Version: version, Namespace: "default", Color: "auto"}
	root := NewRootCmd(opts)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		var ec *ExitCodeError
		if errors.As(err, &ec) {
			// A wrapped program's own status (container run --wait):
			// propagate it without an "Error:" banner.
			return ec.Code
		}
		fmt.Fprintln(os.Stderr, "Error:", friendlyError(err))
		return 1
	}
	return 0
}

// NewRootCmd builds the Cobra command tree.
func NewRootCmd(opts *Options) *cobra.Command {
	if opts == nil {
		opts = &Options{Name: "kaironctl", Version: "dev", Namespace: "default", Color: "auto"}
	}
	root := &cobra.Command{
		Use:   opts.Name,
		Short: "Operate Kairon Machines on Kubernetes",
		Long: `Kaironctl is the CLI for Kairon — real VMs on Kubernetes without KubeVirt.

Install the control plane with Helm, then create and operate Machines,
migrations, snapshots, and more. Same command tree as kubectl-kairon.`,
		Example: `  # Install into kairon-system
  $ kaironctl install

  # Create and list a Machine
  $ kaironctl create demo --image /var/lib/fluxvm/images/ubuntu.qcow2 --cpu 2 --memory 2Gi
  $ kaironctl get machines

  # Cluster status
  $ kaironctl status`,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			mode, err := style.ParseColorMode(opts.Color)
			if err != nil {
				return err
			}
			style.SetColorMode(mode)
			return nil
		},
	}
	root.PersistentFlags().StringVarP(&opts.Namespace, "namespace", "n", "default", "Kubernetes namespace for namespaced resources (install defaults to kairon-system)")
	root.PersistentFlags().StringVar(&kubeFlags.Kubeconfig, "kubeconfig", "", "path to the kubeconfig file (default: $KUBECONFIG or ~/.kube/config)")
	root.PersistentFlags().StringVar(&kubeFlags.Context, "context", "", "kubeconfig context to use")
	root.PersistentFlags().StringVar(&opts.Color, "color", "auto", "colorize output: auto|always|never (also respects NO_COLOR)")
	root.SetFlagErrorFunc(func(c *cobra.Command, err error) error { return unknownFlagError(c.Name(), err) })

	root.AddCommand(
		newVersionCmd(opts),
		newFleetCmd(opts),
		newCompletionCmd(root),
		newInstallCmd(opts),
		newUninstallCmd(opts),
		newUpgradeCmd(opts),
		newStatusCmd(opts),
		newConfigCmd(opts),
		newDoctorCmd(opts),
		newExplainCmd(),
		newPreflightCmd(),
		newNewCmd(),
		newAuditCmd(opts),
		newLogsCmd(),
		newEventsCmd(opts),
		newSysdumpCmd(opts),
		newConnectivityCmd(),
		newSelftestCmd(opts),
		newUICmd(),
		newHistoryCmd(),
		newRollbackCmd(),
		newNetworkCmd(opts),
		newContainerCmd(opts),
		newImageCmd(opts),
		newMCPCmd(opts),
		newApproveCmd(opts),
		newNodeCmd(),
		newDRSCmd(),
		newAgentCmd(),
		newSessionCmd(opts),
		newRehearsalCmd(),
		newChangePlanCmd(),
		newRecoveryVerificationCmd(),
		newIncidentWorkflowCmd(),
		newNetworkPlacementCmd(),
		newDiagnoseCmd(opts),
		newPortForwardCmd(opts),
		newSSHCmd(opts),
		newSCPCmd(opts),
		newConsoleCmd(opts),
		newVNCCmd(opts),
		newExportCmd(opts),
		newMemoryDumpCmd(opts),
		newGuestCmd(opts),
		newCredentialsCmd(opts),
		newExposeCmd(opts),
		newAccessCmd(opts),
		newWaitCmd(opts),
		newOpenCmd(opts),
		newRuntimeCmd(),
		legacyCmd(opts, "get [RESOURCE] [NAME...]", "List Kairon resources", getExamples, cmdGet),
		legacyCmd(opts, "describe [RESOURCE] NAME", "Show details of a Kairon resource", describeExamples, cmdDescribe),
		newCreateCmd(opts),
		newExpandCmd(opts),
		legacyCmd(opts, "delete [RESOURCE] NAME", "Delete a Kairon resource", deleteExamples, cmdDelete),
		legacyCmd(opts, "edit RESOURCE NAME", "Edit a Kairon resource (only flags you pass are patched)", editExamples, cmdEdit),
		newMachineSetCmd(opts),
		legacyCmd(opts, "scale RESOURCE NAME --replicas N", "Scale a MachineSet or MachinePool", scaleExamples, cmdScale),
		legacyCmd(opts, "claim", "Claim a warm Machine from a MachinePool", claimExamples, cmdClaim),
		legacyCmd(opts, "fork", "Fork a running Machine into live copies", forkExamples, cmdFork),
		newImportCmd(opts),
		legacyCmd(opts, "top", "Show live Machine or node resource usage", topExamples, cmdTop),
		legacyCmd(opts, "trigger", "Trigger a SnapshotSchedule run now", triggerExamples, cmdTrigger),
		powerCmd(opts, "start", "Running"),
		newStopCmd(opts, "stop", "Stopped"),
		powerCmd(opts, "pause", "Paused"),
		powerCmd(opts, "resume", "Running"),
		newStopCmd(opts, "halt", "Halted"),
		newRestartCmd(opts),
		newFreezeCmd(opts),
		newUnfreezeCmd(opts),
		newObjectGraphCmd(opts),
		newPermittedDevicesCmd(),
		newAdmCmd(),
		newGuestfsCmd(opts),
		newCdromCmd(opts),
		newSoftRebootCmd(opts),
		newDiscardHibernationCmd(opts),
		newRearmHealthRestartsCmd(opts),
		powerCmd(opts, "hibernate", "Hibernated"),
		legacyCmd(opts, "migrate MACHINE", "Create a MachineMigration", migrateExamples, cmdMigrate),
		legacyCmd(opts, "evacuate NODE", "Migrate all Machines off a node", evacuateExamples, cmdEvacuate),
		legacyCmd(opts, "recover", "Attest recovery for a NeedsRecovery migration", recoverExamples, cmdRecover),
		legacyCmd(opts, "cancel-migration", "Cancel an in-flight live migration", cancelExamples, cmdCancelMigration),
		legacyCmd(opts, "fence MACHINE", "Fence a Machine on a dead node for reschedule", fenceExamples, cmdFence),
		legacyCmd(opts, "snapshot MACHINE", "Create a MachineSnapshot", snapshotExamples, cmdSnapshot),
		legacyCmd(opts, "restore SNAPSHOT", "Restore a MachineSnapshot to a PVC", restoreExamples, cmdRestore),
		legacyCmd(opts, "backup create|list|restore|delete|chain [MACHINE|BACKUP]", "Back up a Machine's disks or restore a MachineBackup", backupExamples, cmdBackup),
		legacyCmd(opts, "backuppolicy", "Schedule incremental S3 backups with GFS retention", backupPolicyExamples, cmdBackupPolicy),
		legacyCmd(opts, "dr", "Cross-cluster disaster recovery: plan status, failover, DR tests", drExamples, cmdDR),
		legacyCmd(opts, "mac", "Mac nodes' Apple capabilities and the MacNetworks between them", macExamples, cmdMac),
		legacyCmd(opts, "volumes", "List a Machine's volumes and their provisioning state", volumesExamples, cmdVolumes),
		documentFlags(legacyCmd(opts, "disk attach|detach|list MACHINE [DISK]", "Hot-attach or detach a PVC-backed disk on a Machine", diskExamples, cmdDisk), func(c *cobra.Command) {
			c.Flags().String("claim", "", "PersistentVolumeClaim to attach (attach only)")
			addHotplugFlags(c, "attach/detach", "status.attachedDisks")
		}),
		documentFlags(legacyCmd(opts, "nic add|remove|list MACHINE [NIC]", "Hot-add or remove an extra NIC on a Machine", nicExamples, cmdNIC), func(c *cobra.Command) {
			c.Flags().String("bridge", "", "host bridge (add only)")
			c.Flags().String("mac", "", "MAC address (add only; default derived from the Machine)")
			addHotplugFlags(c, "add/remove", "status.attachedInterfaces")
		}),
	)
	assignCommandGroups(root)
	rejectUnknownSubcommands(root)
	return root
}

// rejectUnknownSubcommands gives every command that only groups subcommands a
// handler: cobra prints help and exits 0 for `group typo` without one.
func rejectUnknownSubcommands(cmd *cobra.Command) {
	for _, c := range cmd.Commands() {
		rejectUnknownSubcommands(c)
	}
	if !cmd.HasParent() || !cmd.HasSubCommands() || cmd.Runnable() {
		return
	}
	cmd.RunE = func(c *cobra.Command, args []string) error {
		if len(args) == 0 {
			return c.Help()
		}
		msg := fmt.Sprintf("unknown command %q for %q", args[0], c.CommandPath())
		if c.SuggestionsMinimumDistance <= 0 {
			c.SuggestionsMinimumDistance = 2
		}
		if s := c.SuggestionsFor(args[0]); len(s) > 0 {
			msg += fmt.Sprintf(" (did you mean %q?)", s[0])
		}
		return fmt.Errorf("%s; run `%s --help`", msg, c.CommandPath())
	}
}

// Command groups for `kaironctl --help`. Grouping changes only how the list is
// printed; every command keeps its name and stays reachable.
const (
	groupEveryday = "everyday"
	groupMachine  = "machine"
	groupStorage  = "storage"
	groupFleet    = "fleet"
	groupInstall  = "install"
	groupAgents   = "agents"
	groupOther    = "other"
)

var commandGroups = map[string][]string{
	groupEveryday: {"create", "get", "describe", "delete", "edit", "start", "stop", "restart", "console", "ssh", "scp", "status", "doctor", "wait"},
	groupMachine: {"pause", "resume", "halt", "hibernate", "discard-hibernation", "soft-reboot", "rearm-health-restarts", "freeze", "unfreeze", "fork", "claim", "expand", "scale", "machineset",
		"migrate", "evacuate", "recover", "cancel-migration", "fence", "cdrom", "disk", "nic", "volumes", "guest", "guestfs", "credentials",
		"expose", "port-forward", "vnc", "open", "ui", "access", "memory-dump", "objectgraph", "diagnose", "top", "events", "logs", "network",
		"permitted-devices", "mac"},
	groupStorage: {"snapshot", "restore", "backup", "backuppolicy", "trigger", "export", "import", "image"},
	groupFleet:   {"fleet", "dr", "drs", "recovery", "rehearsal", "incident", "changeplan", "placement", "node", "adm", "audit"},
	groupInstall: {"install", "upgrade", "uninstall", "rollback", "history", "config", "version", "sysdump", "connectivity", "selftest", "preflight", "new", "explain", "completion"},
	groupAgents:  {"agent", "session", "mcp", "approve", "container", "runtime"},
}

// assignCommandGroups files every top-level command under a help group. A
// command not listed above lands in "Other commands" rather than vanishing.
func assignCommandGroups(root *cobra.Command) {
	root.AddGroup(
		&cobra.Group{ID: groupEveryday, Title: "Everyday commands:"},
		&cobra.Group{ID: groupMachine, Title: "Machine operations:"},
		&cobra.Group{ID: groupStorage, Title: "Storage, backup and images:"},
		&cobra.Group{ID: groupFleet, Title: "Fleet, DR and node administration:"},
		&cobra.Group{ID: groupInstall, Title: "Install, upgrade and tooling:"},
		&cobra.Group{ID: groupAgents, Title: "AI agents, sandboxes and MCP:"},
		&cobra.Group{ID: groupOther, Title: "Other commands:"},
	)
	byName := map[string]string{}
	for g, names := range commandGroups {
		for _, n := range names {
			byName[n] = g
		}
	}
	for _, c := range root.Commands() {
		if c.Name() == "help" {
			continue
		}
		if g, ok := byName[c.Name()]; ok {
			c.GroupID = g
		} else {
			c.GroupID = groupOther
		}
	}
	root.SetHelpCommandGroupID(groupOther)
}

func newCompletionCmd(root *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use:   "completion [bash|zsh|fish|powershell]",
		Short: "Generate shell completion script",
		Long: `Generate completion script for bash, zsh, fish, or powershell.

To load completions:

  # bash
  $ source <(kaironctl completion bash)

  # zsh
  $ source <(kaironctl completion zsh)
`,
		Args:      cobra.ExactArgs(1),
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
		RunE: func(cmd *cobra.Command, args []string) error {
			switch args[0] {
			case "bash":
				return root.GenBashCompletion(os.Stdout)
			case "zsh":
				return root.GenZshCompletion(os.Stdout)
			case "fish":
				return root.GenFishCompletion(os.Stdout, true)
			case "powershell":
				return root.GenPowerShellCompletionWithDesc(os.Stdout)
			default:
				return fmt.Errorf("unsupported shell %q", args[0])
			}
		},
	}
}

// legacyCmd wraps an existing flag.FlagSet-based handler. DisableFlagParsing
// keeps the historical flag surface working unchanged for tests and operators.
// documentFlags registers flags on a legacyCmd only so --help lists them. The
// command has DisableFlagParsing set: the handler parses its own flag set, and
// these declarations are never read.
func documentFlags(cmd *cobra.Command, add func(*cobra.Command)) *cobra.Command {
	add(cmd)
	return cmd
}

func addHotplugFlags(c *cobra.Command, verbs, statusField string) {
	c.Flags().Bool("dry-run", false, verbs+": send the change with dryRun=All, nothing is stored")
	c.Flags().Bool("wait", false, verbs+": wait until "+statusField+" shows the change")
	c.Flags().Duration("timeout", 2*time.Minute, "with --wait: give up after this long (exit non-zero)")
	c.Flags().StringP("output", "o", "", "list only: json or yaml (default: table)")
}

func legacyCmd(opts *Options, use, short, example string, fn func(context.Context, *kube.Client, []string)) *cobra.Command {
	return &cobra.Command{
		Use:                use,
		Short:              short,
		Long:               legacyLongHelp(use, short),
		Example:            example,
		DisableFlagParsing: true,
		ValidArgsFunction:  legacyCompletion(opts, use),
		RunE: func(cmd *cobra.Command, args []string) error {
			if wantsHelp(args) {
				return cmd.Help()
			}
			args = extractConnFlags(args)
			args = withDefaultNamespace(opts.Namespace, args)
			// Handlers read the action, kind or name from args[0], so a
			// namespace given before it goes behind the positionals.
			args = moveLeadingNamespaceLast(args)
			if err := checkLeadingPositional(use, args); err != nil {
				return err
			}
			ctx, cancel := legacyContext(use, args)
			defer cancel()
			kc, err := newKubeClient()
			if err != nil {
				if !dryRunNeedsNoCluster(use, args) {
					return err
				}
				kc = nil // the handler returns before touching the cluster
			}
			// Prefer root -n when the user put it before the verb; handlers
			// still honor -n/--namespace inside args via nsFlag.
			fn(ctx, kc, args)
			return nil
		},
	}
}

func powerCmd(opts *Options, use, state string) *cobra.Command {
	long := "Set the Machine's powerState to " + state + ".\n\n--dry-run sends the change with dryRun=All: admission webhooks and validation run, nothing is stored."
	example := "  $ kaironctl " + use + " web-1\n  $ kaironctl " + use + " web-1 --dry-run"
	if use == "start" {
		long += "\n\n--paused starts the Machine and pauses it at once (powerState Paused): kairon-node boots the\nruntime and pauses it in the same pass, so it holds its memory but runs no guest code until\n`kaironctl resume`. Unlike virtctl start --paused, the guest may run briefly before the pause."
		example += "\n  $ kaironctl start web-1 --paused"
	}
	return &cobra.Command{
		Use:                use + " MACHINE",
		Short:              "Set Machine powerState to " + state,
		Long:               long,
		Example:            example,
		DisableFlagParsing: true,
		ValidArgsFunction:  completeMachineNames(&opts.Namespace),
		RunE: func(cmd *cobra.Command, args []string) error {
			if wantsHelp(args) {
				return cmd.Help()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			args = extractConnFlags(args)
			known := []string{"dry-run"}
			if state == "Running" {
				known = append(known, "paused")
			}
			if err := rejectUnknownFlags(use, args, known...); err != nil {
				return err
			}
			kc, err := newKubeClient()
			if err != nil {
				return err
			}
			cmdPower(ctx, kc, withDefaultNamespace(opts.Namespace, args), state)
			return nil
		},
	}
}

// legacyFlagHelp documents the flags of legacy verbs. Their handlers parse
// flags themselves (DisableFlagParsing), so cobra's generated help cannot list
// them and `kaironctl get --help` would otherwise show none.
var legacyFlagHelp = map[string]string{
	"get": `KIND defaults to machines when omitted.

Kinds (singular, plural and short names are accepted):
  machine (vm), migration, snapshot, restore, export, backup, backuprestore,
  quota, budget, machineset, machinepool, machineclaim (claim), agentsession (asess),
  instancetype, clusterinstancetype (mcit), preference (mpref), clusterpreference (mcpref),
  migrationpolicy, snapshotschedule, backuppolicy, protectionplan (kmpp),
  acceleratorprofile (kmap), macnetwork (kmn), networkpolicy, securitygroup,
  virtualnetwork (vnet), nodetopology (knt), node
` + rawKindsHelp() + `

Flags:
  -n, --namespace NS     namespace (default "default")
  -o, --output FORMAT    json|yaml|name, or wide (adds AGE, INSTANCETYPE and IMAGE for Machines)
  -A, --all-namespaces   every namespace, with a NAMESPACE column
  -l, --selector K=V     only resources carrying this label (repeatable; every pair must match)

These flags are parsed by kaironctl itself, not cobra, so they are not listed under "Flags:" below.`,
	"describe": `Kinds: the same as get (see "kaironctl get --help"), including the fleet kinds
(autoscaler, balancepolicy, haprofile, actionapproval, ...).

Flags:
  -n, --namespace NS     namespace (default "default")
  -o, --output FORMAT    json|yaml|name (default: a human-readable summary where the kind has one)

These flags are parsed by kaironctl itself, not cobra, so they are not listed under "Flags:" below.`,
	"edit": `Only the flags you pass are patched. Kinds and their flags:
  machine NAME         [--priority N] [--hibernate=true|false]
                       [--extend-lifetime 2h | --keep-forever]
  machineset NAME      [--strategy RollingUpdate|Recreate] [--max-unavailable X] [--paused=true|false]
  migrationpolicy NAME [--bandwidth-mbps N] [--max-concurrent N] [--strategy static|adaptive] and tuning flags
  snapshotschedule NAME [--suspend true|false] [--interval-seconds N] [--keep-last N] [--starting-deadline-seconds N]
  quota NAME           [--max-machines N] [--max-total-cpu N] [--max-total-memory SIZE]
  budget NAME          [--selector k=v] [--min-available X] [--max-unavailable X]
  networkpolicy NAME   [--machine-name X] [--selector k=v] [--allow-cidr CIDR] [--deny-cidr CIDR] [--allow-port proto/port]
                       [--default-allow BOOL] [--audit-mode BOOL] [--max-egress-mbps N] [--max-egress-pps N]
  securitygroup NAME   [--group-label k=v] [--priority N] [--description TEXT] and the networkpolicy flags

Flags:
  -n, --namespace NS     namespace (default "default")

These flags are parsed by kaironctl itself, not cobra, so they are not listed under "Flags:" below.`,
	"snapshot": `Usage: kaironctl snapshot MACHINE [flags]

Creates a MachineSnapshot of the Machine's PVC-backed volumes. There are no snapshot list or
delete subcommands; use the generic verbs instead:
  kaironctl get snapshots                list snapshots (add -n NS for another namespace)
  kaironctl describe snapshot NAME       show one
  kaironctl delete snapshot NAME         delete one
  kaironctl restore NAME --target-claim PVC   restore one to a new PVC

Flags:
  -n, --namespace NS     namespace (default "default")
      --name NAME        MachineSnapshot name
      --class CLASS      VolumeSnapshotClass name
      --volume NAME      snapshot only this spec.volumes name (repeatable; default all)
      --dry-run          send the MachineSnapshot with dryRun=All: admission runs, nothing is stored` + legacyParsedNote,
	"restore": `Usage: kaironctl restore SNAPSHOT --target-claim NAME [flags]

SNAPSHOT is the name of an existing MachineSnapshot (kaironctl get snapshots), not a machine name.
The restore creates a new PersistentVolumeClaim from it.

Flags:
  -n, --namespace NS         namespace (default "default")
      --target-claim NAME    name for the new PersistentVolumeClaim (required)
      --name NAME            MachineSnapshotRestore name
      --volume NAME          which snapshotted volume to restore; required when the snapshot covers more than one
      --storage-class CLASS  StorageClass for the new PVC; empty uses the cluster default
      --storage-size SIZE    size for the new PVC; empty uses the VolumeSnapshot's reported restoreSize
      --machine NAME         also create a Machine that boots from the restored claim
      --start                with --machine, create it Running instead of Stopped
      --dry-run              send the restore with dryRun=All: admission runs, nothing is created` + legacyParsedNote,
	"migrate": `Common flags:
  -n, --namespace NS         namespace (default "default")
      --name NAME            MachineMigration name
      --strategy S           auto|live|cold|adaptive (default auto)
      --target-node NODE     target node; empty lets the scheduler choose
      --mode M               pre-copy|post-copy (default pre-copy)
      --bandwidth-mbps N     bandwidth limit
      --max-downtime-ms N    maximum requested downtime
      --multifd-channels N   QEMU multifd channels (0: not set)
      --migration-network N  migration network name configured on the target node's adapter
      --fallback-to-cold     continue as a cold migration if a live one is blocked before the source was touched
      --dry-run              create the MachineMigration with dryRun=All: admission runs, nothing is stored

Adaptive tuning flags (only with --strategy adaptive, which is live and steered by kairon-node):
      --progress-timeout D           time remaining RAM may fail to shrink before the transfer counts as stalled
      --completion-timeout-per-gib D abort after guest RAM in GiB times this
      --auto-converge                throttle guest vCPUs when the transfer stalls
      --dirty-rate-threshold-mbps N  start auto-converge once the guest dirties memory this fast
      --post-copy                    allow switching a stalled transfer to post-copy
      --post-copy-after D            switch to post-copy after the transfer has run this long
      --compression none|zlib|zstd   multifd compression
      --compression-level N          zstd 1-20, zlib 1-9
      --max-bandwidth-mbps N         bandwidth ceiling
      --adaptive-bandwidth           raise bandwidth towards --max-bandwidth-mbps while throughput keeps up

These flags are parsed by kaironctl itself, not cobra, so they are not listed under "Flags:" below.`,
	"scale": `Flags:
  -n, --namespace NS     namespace (default "default")
      --replicas N       desired replica count (required)
      --selector K=V     scale every MachineSet carrying this label (repeatable)
      --dry-run          preview: server-side for one object, a listing with --selector
  -y, --yes              with --selector and --replicas 0, skip the confirmation (required without a terminal)`,
	"evacuate": `Usage: kaironctl evacuate NODE [flags]

Queues a MachineMigration for every Machine on NODE that MachineDisruptionBudget allows
and that is not already migrating. An unknown NODE is an error. Asks for confirmation on a
terminal; without a terminal it refuses unless --yes is given.

Flags:
      --strategy S        cold|auto (default cold). cold stops each Machine, moves it and
                          starts it on another node, so its guest is DOWN for that time;
                          auto lets the controller choose and may fall back to cold. For a
                          live migration use "kaironctl migrate --strategy live" per Machine.
      --dry-run           print which Machines would be queued or skipped (and why); creates nothing
      --wait              keep retrying until NODE is empty or --timeout elapses (kubectl drain style)
      --timeout D         with --wait, give up after D (default 15m)
      --poll-interval D   with --wait, re-check every D (default 10s)
  -y, --yes               do not ask for confirmation
  -n, --namespace NS      accepted and ignored: evacuate covers every namespace

Exit status: 0 when every Machine was queued (or --wait finished); 1 on an unknown node,
a partial result ("partially queued": some Machines skipped by a budget or already
migrating) or a --wait timeout.

These flags are parsed by kaironctl itself, not cobra, so they are not listed under "Flags:" below.`,
	"fence": `Usage: kaironctl fence MACHINE --reason REASON [flags]

Operator-attested recovery for a Machine whose node is dead: clears spec.nodeName so the
Machine is rescheduled elsewhere. It refuses unless the Machine has NodeUnreachable=True.
This cannot be undone, and if the node is in fact still running the VM, two copies can
write the same disk. Asks for confirmation on a terminal; without a terminal it refuses
unless --yes is given.

Flags:
  -n, --namespace NS              namespace (default "default")
      --reason TEXT               your out-of-band evidence that the node is gone (required, except with --dry-run)
      --dry-run                   print the Machine, node, NodeUnreachable condition and liveness-lease
                                  verdict, then stop; changes nothing
      --liveness-lease-namespace NS
                                  cross-check kairon-node's own liveness Lease there and refuse if it is fresh
      --force-ignore-liveness     proceed even if that cross-check would refuse
  -y, --yes                       do not ask for confirmation

These flags are parsed by kaironctl itself, not cobra, so they are not listed under "Flags:" below.`,
	"delete": `Flags:
  -n, --namespace NS     namespace (default "default")
      --selector K=V     delete every resource carrying this label (repeatable; required for bulk delete)
      --dry-run          preview: a server-side dry run for one object, a listing with --selector
  -y, --yes              do not ask for confirmation (see below)

delete of a Machine (one or several via --selector) asks for confirmation; without a
terminal it refuses unless --yes is given. Other kinds are deleted without a question.
A bulk delete tries every match, prints one line each and a summary, and exits non-zero
if any failed. Use --dry-run to preview first.

Kinds: machine (vm), migration, snapshot, restore, export, backup, backuprestore, quota, budget,
  machineset, machinepool, machineclaim, agentsession, instancetype, clusterinstancetype,
  preference, clusterpreference, migrationpolicy, snapshotschedule, backuppolicy, networkpolicy,
  securitygroup, virtualnetwork

` + deleteHelpKinds(),
}

func legacyLongHelp(use, short string) string {
	flags, ok := legacyFlagHelp[strings.Fields(use)[0]]
	if !ok {
		return ""
	}
	return short + "\n\n" + flags
}

// wantsHelp reports whether args ask for help. Commands with
// DisableFlagParsing never see cobra's own -h/--help handling, so without
// this check the flag would be taken as a resource name.
func wantsHelp(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-h" || a == "--help" || a == "-help" {
			return true
		}
	}
	return false
}

// positionalFirst lists the legacy verbs that are refused when a flag comes
// where their resource name (or sub-kind) belongs.
var positionalFirst = map[string]bool{
	"create": true, "scale": true, "edit": true, "trigger": true,
	"migrate": true, "evacuate": true, "recover": true, "cancel-migration": true,
	"fence": true, "snapshot": true, "restore": true, "volumes": true,
	"disk": true, "nic": true, "import": true,
}

// checkLeadingPositional rejects a leading flag-like argument for verbs
// that expect a name first, before any API call is made. Otherwise
// "kaironctl migrate --bogus" would create a MachineMigration named after
// the flag.
func checkLeadingPositional(use string, args []string) error {
	verb := strings.Fields(use)[0]
	if !positionalFirst[verb] || len(args) == 0 {
		return nil
	}
	if strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("%s: expected a name or kind before flags, got %q (see `%s --help`)", verb, args[0], verb)
	}
	return nil
}

// withDefaultNamespace rewrites every spelling of the namespace flag in args
// to "--namespace NS", the one form all handlers parse (flag.FlagSet handlers
// define no short -n), and adds the root flag's value when args name none and
// it is not the default. Anything after "--" is passed through untouched.
func withDefaultNamespace(ns string, args []string) []string {
	// Rewritten in place, and appended rather than prepended: handlers read
	// the name or kind from args[0].
	out := make([]string, 0, len(args)+2)
	named := false
	i := 0
	for ; i < len(args) && args[i] != "--"; i++ {
		flagName, value, joined := strings.Cut(args[i], "=")
		if flagName != "-n" && flagName != "--namespace" && flagName != "-namespace" {
			out = append(out, args[i])
			continue
		}
		named = true
		out = append(out, "--namespace")
		switch {
		case joined:
			out = append(out, value)
		case i+1 < len(args):
			i++
			out = append(out, args[i])
		}
	}
	if !named && ns != "" && ns != "default" {
		out = append(out, "--namespace", ns)
	}
	return append(out, args[i:]...)
}

// dryRunNeedsNoCluster reports whether args ask for a --dry-run of a verb that
// prints its result without contacting the cluster, so a missing kubeconfig
// is not an error: today only `import ova ... --dry-run`.
func dryRunNeedsNoCluster(use string, args []string) bool {
	if strings.Fields(use)[0] != "import" || len(args) == 0 || !strings.EqualFold(args[0], "ova") {
		return false
	}
	for _, a := range args {
		if a == "--dry-run" || a == "-dry-run" || a == "--dry-run=true" || a == "-dry-run=true" {
			return true
		}
	}
	return false
}

// moveLeadingNamespaceLast moves a leading "--namespace NS" (as written by
// withDefaultNamespace) behind the positional arguments, because handlers
// read the action, name or kind from args[0]: `kaironctl -n prod edit quota q`
// and `kaironctl edit -n prod quota q` would otherwise be refused as "expected
// a name or kind before flags". Anything after "--" is left alone.
func moveLeadingNamespaceLast(args []string) []string {
	n := 0
	for n+1 < len(args) && args[n] == "--namespace" {
		n += 2
	}
	if n == 0 {
		return args
	}
	end := len(args)
	for i, a := range args {
		if a == "--" {
			end = i
			break
		}
	}
	if end < n {
		return args
	}
	out := append([]string{}, args[n:end]...)
	out = append(out, args[:n]...)
	return append(out, args[end:]...)
}

const getExamples = `  $ kaironctl get machines
  $ kaironctl get machine demo -o yaml
  $ kaironctl get migrations --selector tier=web
  $ kaironctl get nodes`

const describeExamples = `  $ kaironctl describe machine demo
  $ kaironctl describe quota team-payments`

const createExamples = `  $ kaironctl create demo --image /var/lib/fluxvm/images/ubuntu.qcow2 --cpu 2 --memory 2Gi
  $ kaironctl create machineset web --image /img.qcow2 --replicas 3 --label tier=web
  $ kaironctl create web-2 --image /img.qcow2 --instance-type m.large --dry-run -o yaml > web-2.yaml
  $ kaironctl create du-1 --image /img.qcow2 --cpu 8 --memory 16Gi --hugepages --hugepage-size 1Gi --cpu-pinning --topology-policy single-numa-node --device class=nic,count=2,vf,same-numa --dry-run -o yaml
  $ kaironctl create clone web-1 --name web-1-copy --label-filter 'app*' --label-filter '!app.kubernetes.io/version'`

const deleteExamples = `  $ kaironctl delete machine demo
  $ kaironctl delete machines --selector tier=web --dry-run`

const editExamples = `  $ kaironctl edit machine demo --priority 10
  $ kaironctl edit machine demo --extend-lifetime 2h
  $ kaironctl edit machineset web --paused=true`

// newImportCmd is the legacy `import ova` command plus the offline
// `import kubevirt`, which must run before any cluster client is built.
func newImportCmd(opts *Options) *cobra.Command {
	cmd := legacyCmd(opts, "import", "Create a Machine from a VMware OVA, convert KubeVirt VirtualMachines, or preflight a guest disk", importExamples, cmdImport)
	ova := cmd.RunE
	cmd.RunE = func(c *cobra.Command, all []string) error {
		// The same order legacyCmd produces, to find the action behind
		// global flags.
		args := moveLeadingNamespaceLast(withDefaultNamespace("", extractConnFlags(all)))
		if len(args) > 0 && strings.EqualFold(args[0], "kubevirt") {
			if wantsHelp(args[1:]) {
				return c.Help()
			}
			return importKubevirtArgs(c, args[1:])
		}
		if len(args) > 0 && strings.EqualFold(args[0], "preflight") {
			if wantsHelp(args[1:]) {
				return c.Help()
			}
			_, rest := nsFlag(args[1:]) // reads a local file: no namespace
			return importPreflightArgs(c, rest)
		}
		return ova(c, all)
	}
	return cmd
}

const importExamples = `  $ kaironctl import preflight ./web01.vmdk
  $ kaironctl import preflight ./web01.ova --firmware efi
  $ kaironctl import preflight disk.qcow2 --from-json doctor.json -o json
  $ kaironctl import ova https://files.example.com/web01.ova
  $ kaironctl import ova ./web01.ova --url https://files.example.com/web01.ova --name web01 --network tap
  $ kaironctl import ova https://files.example.com/db.ova --cpu 8 --memory 32Gi --sha256 sha256:... --dry-run
  $ kaironctl import kubevirt vm.yaml -o yaml > machine.yaml
  $ cat vm.yaml | kaironctl import kubevirt - --strict`

const forkExamples = `  $ kaironctl fork base
  $ kaironctl fork base --count 8 --prefix trial
  $ kaironctl fork base --count 4 --no-wait
  $ kaironctl fork base --identity best-effort   # guest without the FluxVM agent`

const claimExamples = `  $ kaironctl claim agents
  $ kaironctl claim agents job-42 --label team=ml --wait 30s
  $ kaironctl claim agents --ttl 1h
  $ kaironctl claim agents --retain --no-wait`

const scaleExamples = `  $ kaironctl scale machinepool agents --replicas 10
  $ kaironctl scale machineset web --replicas 5
  $ kaironctl scale machineset --selector tier=web --replicas 2`

const topExamples = `  $ kaironctl top machines
  $ kaironctl top nodes`

const triggerExamples = `  $ kaironctl trigger snapshotschedule nightly`

const migrateExamples = `  $ kaironctl migrate demo --strategy cold --target-node worker-2`

const evacuateExamples = `  $ kaironctl evacuate worker-1 --dry-run
  $ kaironctl evacuate worker-1 --strategy cold --wait --yes`

const recoverExamples = `  $ kaironctl recover demo-mig --action ConfirmDestinationCommitted --diagnosis DestinationCommitted --reason "destination VM running on worker-2 (virsh/QMP checked)"
  $ kaironctl recover demo-mig --action ForceAbort --diagnosis Unknown --reason "..." --dry-run`

const cancelExamples = `  $ kaironctl cancel-migration demo-mig`

const diskExamples = `  $ kaironctl disk attach db data --claim db-data
  $ kaironctl disk list db
  $ kaironctl disk detach db data --wait --timeout 2m`

const nicExamples = `  $ kaironctl nic add fw lan --bridge br-lan
  $ kaironctl nic list fw
  $ kaironctl nic remove fw lan --wait`

const fenceExamples = `  $ kaironctl fence demo --dry-run
  $ kaironctl fence demo --reason "node worker-1 confirmed dead"`

const snapshotExamples = `  $ kaironctl snapshot demo --name before-upgrade --class csi-snapclass
  $ kaironctl snapshot demo --volume data`

const volumesExamples = `  $ kaironctl volumes demo
  $ kaironctl volumes demo -n prod -o json`

const restoreExamples = `  $ kaironctl restore before-upgrade --target-claim demo-restored`

const backupExamples = `  $ kaironctl backup create web --name nightly
  $ kaironctl backup create db --atlas --keep 7
  $ kaironctl backup list
  $ kaironctl halt web && kaironctl backup restore nightly
  $ kaironctl backup delete nightly
  $ kaironctl backup create web --s3-endpoint http://minio:9000 --s3-bucket vm --s3-credentials s3-creds
  $ kaironctl backup create web --mode incremental --parent web-20260101-000000
  $ kaironctl backup chain web`

// legacyCompletion picks the completion behaviour of a legacy verb by name.
func legacyCompletion(opts *Options, use string) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	switch strings.Fields(use)[0] {
	case "get", "describe", "delete", "edit":
		return completeKindsThenNames(&opts.Namespace)
	case "top":
		return func(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if len(positional(args)) == 0 {
				return filterPrefix([]string{"machines", "nodes"}, toComplete), cobra.ShellCompDirectiveNoFileComp
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
	case "volumes", "fork", "snapshot":
		return completeMachineNames(&opts.Namespace)
	case "claim":
		return func(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			ns, words := completionNamespace(args, &opts.Namespace)
			if len(positional(words)) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return completeNames("machinepools", ns, toComplete), cobra.ShellCompDirectiveNoFileComp
		}
	}
	return nil
}
