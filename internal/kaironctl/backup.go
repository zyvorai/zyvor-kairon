// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/zyvorai/kairon/internal/kaironctl/style"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

const backupUsage = `usage:
  kaironctl backup create MACHINE [--name NAME] [--quiesce auto|required|never] [--atlas] [--atlas-bucket ID] [--atlas-volume NAME]... [--keep N] [--max-age-seconds N]
  kaironctl backup create MACHINE --s3-endpoint URL --s3-bucket NAME --s3-credentials SECRET [--s3-prefix P] [--s3-region R] [--s3-virtual-host]
      [--mode full|incremental|synthetic-full] [--parent BACKUP] [--encryption-key SECRET] [--immutable-for 30d]
      (any backup create: [--dry-run] sends the MachineBackup with dryRun=All and stores nothing)
  kaironctl backup create MACHINE --mode incremental|synthetic-full --parent BACKUP   (S3 settings from the parent)
  kaironctl backup create MACHINE --policy POLICY [--mode ...]                       (S3 settings from a MachineBackupPolicy)
  kaironctl backup chain MACHINE
  kaironctl backup list [-o json|yaml]
  kaironctl backup restore BACKUP [--machine NAME] [--storage-class NAME] [--name NAME]
  kaironctl backup delete NAME [--yes] [--dry-run]`

func cmdBackup(ctx context.Context, kc *kube.Client, args []string) {
	if len(args) < 1 {
		fatal(fmt.Errorf("%s", backupUsage))
	}
	fs := flag.NewFlagSet("backup "+args[0], flag.ExitOnError)
	ns := fs.String("namespace", "default", "namespace")
	switch args[0] {
	case "create":
		if len(args) < 2 {
			fatal(fmt.Errorf("%s", backupUsage))
		}
		name := fs.String("name", "", "MachineBackup name (default MACHINE-<utc>)")
		quiesce := fs.String("quiesce", "", "guest filesystem freeze: auto (default), required or never")
		useAtlas := fs.Bool("atlas", false, "also back up the Machine's Atlas volumes to S3")
		bucket := fs.String("atlas-bucket", "", "Atlas bucket id (implies --atlas; default: the controller's --atlas-backup-bucket)")
		var volumes stringSliceFlag
		fs.Var(&volumes, "atlas-volume", "back up only this Atlas volume (repeatable; implies --atlas)")
		keep := fs.Int64("keep", 0, "Atlas keeps at most this many backups per volume")
		maxAge := fs.Int64("max-age-seconds", 0, "Atlas prunes backups of the volume older than this")
		var s3 s3Flags
		s3.register(fs)
		mode := fs.String("mode", "", "S3 backups: full (default), incremental or synthetic-full")
		parent := fs.String("parent", "", "S3 backups: the MachineBackup an incremental builds on, or the chain point a synthetic full consolidates")
		policy := fs.String("policy", "", "S3 backups: take the target from this MachineBackupPolicy (an incremental without --parent builds on its newest backup)")
		dryRun := fs.Bool("dry-run", false, "send the MachineBackup with dryRun=All: admission runs, nothing is stored")
		parseFlags(fs, args[2:])
		ctx = withDryRun(ctx, *dryRun)
		var atlasSpec *model.MachineBackupAtlas
		if *useAtlas || *bucket != "" || len(volumes) > 0 || *keep > 0 || *maxAge > 0 {
			atlasSpec = &model.MachineBackupAtlas{BucketID: *bucket, VolumeNames: volumes, Keep: *keep, MaxAgeSeconds: *maxAge}
		}
		b := newBackup(*ns, args[1], *name, *quiesce, atlasSpec)
		if s3.set() {
			b.Spec.Target, b.Spec.Encryption, b.Spec.ImmutableFor = s3.target(), s3.encryption(), s3.immutableFor
		}
		b.Spec.Mode, b.Spec.Parent = *mode, *parent
		if err := inheritCBTTarget(ctx, kc, &b, *policy); err != nil {
			fatal(err)
		}
		if mach, err := kc.GetMachine(ctx, *ns, args[1]); err != nil {
			if kube.IsNotFound(err) {
				fatal(fmt.Errorf("machine/%s: %w", args[1], err))
			}
		} else if w := backupWarning(mach); w != "" {
			fmt.Fprintln(os.Stderr, "warning: "+w)
		}
		out, err := submitBackup(ctx, kc, b)
		if err != nil {
			fatal(err)
		}
		if *dryRun {
			doneMsg(ctx, "machinebackup/"+dashOr(out.Metadata.Name, b.Metadata.Name), "created")
			return
		}
		okf("machinebackup/%s created (the node works on it now; watch with `kaironctl backup list`)", out.Metadata.Name)
	case "chain":
		if len(args) < 2 {
			fatal(fmt.Errorf("%s", backupUsage))
		}
		output := outputFlag(fs)
		parseFlags(fs, args[2:])
		if err := checkListOutput(*output); err != nil {
			fatal(err)
		}
		items, err := kc.ListMachineBackupsNamespace(ctx, *ns)
		if err != nil {
			fatal(err)
		}
		chains := model.BackupChains(items, args[1])
		if chains == nil {
			chains = []model.BackupChainView{}
		}
		if done, err := writeList(os.Stdout, chains, *output); done || err != nil {
			if err != nil {
				fatal(err)
			}
			return
		}
		printBackupChains(os.Stdout, chains)
	case "list":
		output := outputFlag(fs)
		parseFlags(fs, args[1:])
		if err := checkListOutput(*output); err != nil {
			fatal(err)
		}
		items, err := kc.ListMachineBackupsNamespace(ctx, *ns)
		if err != nil {
			fatal(err)
		}
		if err := writeBackups(os.Stdout, items, *output); err != nil {
			fatal(err)
		}
	case "restore":
		if len(args) < 2 {
			fatal(fmt.Errorf("%s", backupUsage))
		}
		name := fs.String("name", "", "MachineBackupRestore name (default BACKUP-restore-<utc>)")
		machine := fs.String("machine", "", "restore the disks into this Machine (default: the backed-up Machine); it must be halted")
		storageClass := fs.String("storage-class", "", "StorageClass for restored Atlas volumes")
		parseFlags(fs, args[2:])
		note, err := backupRestorePreflight(ctx, kc, *ns, args[1], *machine)
		if err != nil {
			fatal(err)
		}
		if note != "" {
			fmt.Fprintln(os.Stderr, note)
		}
		out, err := createBackupRestore(ctx, kc, *ns, args[1], *name, *machine, *storageClass)
		if err != nil {
			fatal(err)
		}
		okf("machinebackuprestore/%s created", out.Metadata.Name)
		fmt.Println("the disk half waits until the Machine is halted: kaironctl halt MACHINE")
	case "delete":
		if len(args) < 2 {
			fatal(fmt.Errorf("%s", backupUsage))
		}
		yes := yesFlag(fs)
		dryRun := fs.Bool("dry-run", false, "send the delete with dryRun=All: admission runs, nothing is deleted")
		parseFlags(fs, args[2:])
		if !*dryRun {
			if err := confirmAction(*yes, "delete machinebackup/"+args[1]+" (its data in the backup target is not restored by deleting the object again)"); err != nil {
				fatal(err)
			}
		}
		ctx = withDryRun(ctx, *dryRun)
		if err := kc.DeleteMachineBackup(ctx, *ns, args[1]); err != nil {
			fatal(err)
		}
		doneMsg(ctx, "machinebackup/"+args[1], "deleted")
	default:
		fatal(fmt.Errorf("unknown backup action %q\n%s", args[0], backupUsage))
	}
}

// writeBackups prints `backup list`: the table by default, a v1 List for
// -o json|yaml.
func writeBackups(w io.Writer, items []model.MachineBackup, format string) error {
	if items == nil {
		items = []model.MachineBackup{}
	}
	if done, err := writeList(w, map[string]any{"apiVersion": "v1", "kind": "List", "items": items}, format); done {
		return err
	}
	printBackups(w, items)
	return nil
}

func dashOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func printBackups(w io.Writer, items []model.MachineBackup) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	defer func() { _ = tw.Flush() }()
	_, _ = fmt.Fprintf(tw, "NAME\tMACHINE\tNODE\tPHASE\tKIND\tSIZE\tCHANGED\tQUIESCED\tMESSAGE\n")
	for _, b := range items {
		kind, size, changed, quiesced := "local", "-", "-", "-"
		if b.IsCBT() {
			kind = b.BackupMode()
		}
		if b.Status.Disk != nil && b.Status.Disk.Phase == model.BackupSucceeded {
			size = fmt.Sprintf("%dMiB", b.Status.Disk.SizeBytes>>20)
			quiesced = fmt.Sprint(b.Status.Disk.Quiesced)
			if b.IsCBT() {
				changed = fmt.Sprintf("%dMiB", b.Status.Disk.ChangedBytes>>20)
			}
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", b.Metadata.Name, b.Spec.MachineName, dash(b.Status.NodeName), style.Phase(w, b.Status.Phase), kind, size, changed, quiesced, dash(b.Status.Message))
	}
}

// printBackupChains draws each chain as a tree: incrementals indent under
// their parent; "=" marks a synthetic full standing in for a point.
func printBackupChains(w io.Writer, chains []model.BackupChainView) {
	if len(chains) == 0 {
		_, _ = fmt.Fprintln(w, "no S3 backups")
		return
	}
	for i, c := range chains {
		if i > 0 {
			_, _ = fmt.Fprintln(w)
		}
		_, _ = fmt.Fprintf(w, "chain %s (%d backups, %s stored)\n", c.ID, len(c.Points), mib(c.StoredBytes))
		for _, p := range c.Points {
			mark := "+"
			switch p.Kind {
			case model.BackupModeFull:
				mark = "*"
			case model.BackupModeSyntheticFull:
				mark = "="
			}
			at := "-"
			if p.PointInTime != nil {
				at = p.PointInTime.UTC().Format(time.RFC3339)
			}
			extra := ""
			if p.RetentionUntil != nil && time.Now().Before(*p.RetentionUntil) {
				extra += " locked-until=" + p.RetentionUntil.UTC().Format("2006-01-02")
			}
			if p.Deleting {
				extra += " deleting"
			}
			_, _ = fmt.Fprintf(w, "%s%s %s  #%d %s %s  %s  stored=%s changed=%s%s\n", strings.Repeat("  ", p.Depth), mark, p.Name, p.Sequence, p.Kind, dash(p.Phase), at, mib(p.StoredBytes), mib(p.ChangedBytes), extra)
		}
	}
}

func mib(n int64) string {
	return fmt.Sprintf("%.1fMiB", float64(n)/(1<<20))
}

// s3Flags are the S3 target flags shared by backup create and backuppolicy
// create.
type s3Flags struct {
	endpoint, bucket, prefix, region, credentials, encryptionKey, immutableFor string
	virtualHost                                                                bool
}

func (f *s3Flags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.endpoint, "s3-endpoint", "", "S3 endpoint URL, e.g. http://minio.backup:9000 (selects an incremental-capable S3 backup)")
	fs.StringVar(&f.bucket, "s3-bucket", "", "S3 bucket")
	fs.StringVar(&f.prefix, "s3-prefix", "", "key prefix in front of <namespace>/<machine>")
	fs.StringVar(&f.region, "s3-region", "", "S3 region (default us-east-1)")
	fs.StringVar(&f.credentials, "s3-credentials", "", "Secret with accessKeyId/secretAccessKey, labelled "+model.BackupCredentialsLabel+"=true")
	fs.BoolVar(&f.virtualHost, "s3-virtual-host", false, "address bucket.endpoint/key instead of endpoint/bucket/key")
	fs.StringVar(&f.encryptionKey, "encryption-key", "", "Secret whose \"key\" is a 32-byte AES-256-GCM key (raw or base64), labelled "+model.BackupCredentialsLabel+"=true")
	fs.StringVar(&f.immutableFor, "immutable-for", "", "S3 Object Lock retention, e.g. 30d or 720h (the bucket needs Object Lock enabled)")
}

func (f *s3Flags) set() bool {
	return f.endpoint != "" || f.bucket != "" || f.credentials != ""
}

func (f *s3Flags) target() *model.BackupTarget {
	t := &model.S3BackupTarget{Endpoint: f.endpoint, Bucket: f.bucket, Prefix: f.prefix, Region: f.region, CredentialsSecretRef: f.credentials}
	if f.virtualHost {
		pathStyle := false
		t.PathStyle = &pathStyle
	}
	return &model.BackupTarget{S3: t}
}

func (f *s3Flags) encryption() *model.BackupEncryption {
	if f.encryptionKey == "" {
		return nil
	}
	return &model.BackupEncryption{Algorithm: model.BackupEncryptionAES, KeySecretRef: f.encryptionKey}
}

func newBackup(ns, machine, name, quiesce string, atlasSpec *model.MachineBackupAtlas) model.MachineBackup {
	if name == "" {
		name = resourceName(machine + "-" + time.Now().UTC().Format("20060102-150405"))
	}
	return model.MachineBackup{
		TypeMeta: model.TypeMeta{APIVersion: model.APIVersion, Kind: model.KindMachineBackup},
		Metadata: model.ObjectMeta{Name: name, Namespace: ns},
		Spec:     model.MachineBackupSpec{MachineName: machine, Quiesce: quiesce, Atlas: atlasSpec},
	}
}

// inheritCBTTarget fetches the policy or parent an S3 backup takes its
// target from; see model.InheritBackupTarget.
func inheritCBTTarget(ctx context.Context, kc *kube.Client, b *model.MachineBackup, policy string) error {
	var pol *model.MachineBackupPolicy
	var parent *model.MachineBackup
	if policy != "" {
		p, err := kc.GetMachineBackupPolicy(ctx, b.Namespace(), policy)
		if err != nil {
			return fmt.Errorf("get MachineBackupPolicy %s: %w", policy, err)
		}
		pol = &p
	} else if b.Spec.Target == nil && b.Spec.Parent != "" {
		p, err := kc.GetMachineBackup(ctx, b.Namespace(), b.Spec.Parent)
		if err != nil {
			return fmt.Errorf("get parent MachineBackup %s: %w", b.Spec.Parent, err)
		}
		parent = &p
	}
	return model.InheritBackupTarget(b, pol, parent)
}

// backupWarning says why a disk backup of m is likely to fail on the node, or "".
func backupWarning(m model.Machine) string {
	if m.Spec.PowerState == "Stopped" && len(m.Spec.Volumes) == 0 && !m.KeepsRootDisk() {
		return "machine/" + m.Metadata.Name + " has powerState Stopped, which deletes its FluxVM VM, so a disk backup has nothing to copy (use Halted)"
	}
	return ""
}

func submitBackup(ctx context.Context, kc *kube.Client, b model.MachineBackup) (model.MachineBackup, error) {
	if !model.ValidBackupQuiesce(b.Spec.Quiesce) {
		return model.MachineBackup{}, fmt.Errorf("quiesce must be auto, required or never")
	}
	if err := model.ValidateCBTBackup(b); err != nil {
		return model.MachineBackup{}, err
	}
	return kc.CreateMachineBackup(ctx, b.Namespace(), b)
}

func createBackupRestore(ctx context.Context, kc *kube.Client, ns, backup, name, machine, storageClass string) (model.MachineBackupRestore, error) {
	if name == "" {
		name = resourceName(backup + "-restore-" + time.Now().UTC().Format("20060102-150405"))
	}
	return kc.CreateMachineBackupRestore(ctx, ns, model.MachineBackupRestore{
		TypeMeta: model.TypeMeta{APIVersion: model.APIVersion, Kind: model.KindMachineBackupRestore},
		Metadata: model.ObjectMeta{Name: name, Namespace: ns},
		Spec:     model.MachineBackupRestoreSpec{BackupName: backup, MachineName: machine, StorageClassName: storageClass},
	})
}

// describeBackup prints the MachineBackup as JSON and, for an S3 backup,
// the chain it belongs to with stored and changed bytes per point.
func describeBackup(ctx context.Context, kc *kube.Client, ns, name string) {
	b, err := kc.GetMachineBackup(ctx, ns, name)
	if err != nil {
		fatal(err)
	}
	out, _ := json.MarshalIndent(b, "", "  ")
	fmt.Println(string(out))
	if !b.IsCBT() || b.Status.Chain == nil {
		return
	}
	items, err := kc.ListMachineBackupsNamespace(ctx, ns)
	if err != nil {
		fatal(err)
	}
	fmt.Println("\nChain:")
	for _, c := range model.BackupChains(items, b.Spec.MachineName) {
		if c.ID == b.Status.Chain.ID {
			printBackupChains(os.Stdout, []model.BackupChainView{c})
		}
	}
}

// backupRestorePreflight looks at the cluster before a restore is created. It refuses a second restore of a
// backup (or into a Machine) while another is still running, and returns a note, printed before the restore is
// created, when the target Machine is not halted: the object is accepted, but its disk half waits for the halt.
func backupRestorePreflight(ctx context.Context, kc *kube.Client, ns, backup, machine string) (string, error) {
	b, err := kc.GetMachineBackup(ctx, ns, backup)
	if err != nil {
		if kube.IsNotFound(err) {
			return "", fmt.Errorf("MachineBackup %s/%s not found; `kaironctl backup list -n %s` lists the backups that exist", ns, backup, ns)
		}
		return "", err
	}
	target := machine
	if target == "" {
		target = b.Spec.MachineName
	}
	restores, err := kc.ListMachineBackupRestoresNamespace(ctx, ns)
	if err != nil {
		return "", err
	}
	if active := activeBackupRestore(restores, backup, target); active != "" {
		return "", fmt.Errorf("%s; wait for it to finish (`kaironctl get backuprestores -n %s`) before starting another restore", active, ns)
	}
	if target == "" {
		return "", nil
	}
	m, err := kc.GetMachine(ctx, ns, target)
	if err != nil {
		if kube.IsNotFound(err) {
			return "", nil
		}
		return "", err
	}
	if m.DesiredPowerState() == "Halted" || m.Status.Phase == "Halted" {
		return "", nil
	}
	return fmt.Sprintf("note: machine/%s is not halted (powerState %s, phase %s). The restore is accepted, but its disk half waits until the Machine is halted: run `kaironctl halt %s`, or the disks are not restored.",
		target, m.DesiredPowerState(), dash(m.Status.Phase), target), nil
}

// activeBackupRestore describes a restore of backup or into machine that has not finished, or "".
func activeBackupRestore(restores []model.MachineBackupRestore, backup, machine string) string {
	for _, r := range restores {
		if r.Status.Phase == model.BackupSucceeded || r.Status.Phase == model.BackupFailed || r.Metadata.DeletionTimestamp != nil {
			continue
		}
		sameMachine := machine != "" && (r.Spec.MachineName == machine || r.Status.MachineName == machine)
		if r.Spec.BackupName == backup || sameMachine {
			return fmt.Sprintf("machinebackuprestore/%s is already restoring backup %s (phase %s)", r.Metadata.Name, r.Spec.BackupName, dash(r.Status.Phase))
		}
	}
	return ""
}

// friendlyRestoreMessage rewrites FluxVM's raw 409 for a restore that is already running into kaironctl terms.
func friendlyRestoreMessage(msg string) string {
	if strings.Contains(msg, "HTTP 409") && strings.Contains(msg, "is still running on VM") {
		return "already restoring this Machine's disks; wait for it to finish (check `kaironctl get backuprestores`)"
	}
	return msg
}
