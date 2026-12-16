// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"regexp"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

func cmdSnapshot(ctx context.Context, kc *kube.Client, args []string) {
	if len(args) < 1 {
		fatal(errors.New("usage: kaironctl snapshot MACHINE [--name NAME] [--class CSI_CLASS] [--volume NAME ...] [--dry-run]"))
	}
	machine := args[0]
	fs := flag.NewFlagSet("snapshot", flag.ExitOnError)
	ns := fs.String("namespace", "default", "namespace")
	name := fs.String("name", "", "MachineSnapshot name")
	class := fs.String("class", "", "VolumeSnapshotClass name")
	var volumes stringSliceFlag
	fs.Var(&volumes, "volume", "snapshot only this spec.volumes name (repeatable); default all")
	dryRun := fs.Bool("dry-run", false, "send the MachineSnapshot with dryRun=All: admission runs, nothing is stored")
	parseFlags(fs, args[1:])
	ctx = withDryRun(ctx, *dryRun)
	m, err := kc.GetMachine(ctx, *ns, machine)
	if err != nil {
		fatal(err)
	}
	if why := snapshotRefusal(m); why != "" {
		fatal(errors.New(why))
	}
	out, err := createSnapshot(ctx, kc, *ns, machine, *name, *class, volumes...)
	if err != nil {
		fatal(err)
	}
	if *dryRun {
		doneMsg(ctx, "machinesnapshot/"+out.Metadata.Name, "created")
		return
	}
	okf("machinesnapshot/%s created (the node works on it now; watch with `kaironctl get snapshots`)", out.Metadata.Name)
}

// snapshotRefusal says why a machine cannot be snapshotted now, or "" when it can. A machine in Error never
// ran, so its snapshot would only come back Failed and stay behind as an object to clean up.
func snapshotRefusal(m model.Machine) string {
	if len(m.Spec.Volumes) == 0 {
		// kairon-controller fails the snapshot with this same reason a moment after it is created.
		return "machine/" + m.Metadata.Name + " has no PVC-backed spec.volumes, so a disk snapshot would fail; " +
			"snapshots need a PVC-backed volume (see `kaironctl volumes " + m.Metadata.Name + "`), so add a claim in spec.volumes, " +
			"or run `kaironctl backup create " + m.Metadata.Name + "` to back up its disks instead"
	}
	if m.Status.Phase != "Error" {
		return ""
	}
	why := "machine/" + m.Metadata.Name + " is in phase Error, so a snapshot would fail"
	if m.Status.Message != "" {
		why += ": " + shortMessage(m.Status.Message, 200)
	}
	return why
}

// createSnapshot creates a MachineSnapshot; an empty name is generated
// from the Machine name and the current time.
func createSnapshot(ctx context.Context, kc *kube.Client, namespace, machine, name, class string, volumes ...string) (model.MachineSnapshot, error) {
	if name == "" {
		name = resourceName(machine + "-" + time.Now().UTC().Format("20060102-150405"))
	}
	snapshot := model.MachineSnapshot{
		TypeMeta: model.TypeMeta{APIVersion: model.APIVersion, Kind: model.KindMachineSnapshot},
		Metadata: model.ObjectMeta{Name: name, Namespace: namespace},
		Spec:     model.MachineSnapshotSpec{MachineName: machine, VolumeSnapshotClassName: class, VolumeNames: volumes},
	}
	return kc.CreateMachineSnapshot(ctx, namespace, snapshot)
}

func cmdRestore(ctx context.Context, kc *kube.Client, args []string) {
	if len(args) < 1 {
		fatal(fmt.Errorf("usage: kaironctl restore SNAPSHOT --target-claim NAME [--volume NAME] [--dry-run] [flags]"))
	}
	snapshot := args[0]
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	ns := fs.String("namespace", "default", "namespace")
	name := fs.String("name", "", "MachineSnapshotRestore name")
	volume := fs.String("volume", "", "which snapshotted volume to restore; required when the snapshot covers more than one")
	targetClaim := fs.String("target-claim", "", "name for the new PersistentVolumeClaim (required)")
	storageClass := fs.String("storage-class", "", "StorageClass for the new PVC; empty uses the cluster default")
	storageSize := fs.String("storage-size", "", "size for the new PVC; empty defaults to the VolumeSnapshot's own reported restoreSize")
	machine := fs.String("machine", "", "also create a Machine with this name that boots from the restored claim (the boot volume must be the one restored)")
	start := fs.Bool("start", false, "with --machine, create it Running instead of Stopped")
	dryRun := fs.Bool("dry-run", false, "send the restore with dryRun=All: admission runs, nothing is created")
	parseFlags(fs, args[1:])
	ctx = withDryRun(ctx, *dryRun)
	if *targetClaim == "" {
		fatal(fmt.Errorf("--target-claim is required"))
	}
	if err := requireSnapshot(ctx, kc, *ns, snapshot); err != nil {
		fatal(err)
	}
	if *name == "" {
		*name = resourceName(snapshot + "-restore-" + time.Now().UTC().Format("20060102-150405"))
	}
	restore := model.MachineSnapshotRestore{
		TypeMeta: model.TypeMeta{APIVersion: model.APIVersion, Kind: model.KindMachineSnapshotRestore},
		Metadata: model.ObjectMeta{Name: *name, Namespace: *ns},
		Spec: model.MachineSnapshotRestoreSpec{
			SnapshotName:     snapshot,
			VolumeName:       *volume,
			TargetClaimName:  *targetClaim,
			StorageClassName: *storageClass,
			StorageSize:      *storageSize,
		},
	}
	if *machine != "" {
		power := "Stopped"
		if *start {
			power = "Running"
		}
		restore.Spec.Machine = &model.RestoreMachineSpec{Name: *machine, PowerState: power}
	}
	out, err := kc.CreateMachineSnapshotRestore(ctx, *ns, restore)
	if err != nil {
		fatal(err)
	}
	doneMsg(ctx, "machinesnapshotrestore/"+out.Metadata.Name, "created")
	if *dryRun {
		return
	}
	if *machine != "" {
		fmt.Printf("machine %q will be created from the snapshot, booting from %q\n", *machine, *targetClaim)
		return
	}
	fmt.Printf("once Succeeded, point a new Machine's spec.volumes[0].claimName at %q\n", *targetClaim)
}

// requireSnapshot fails with a plain message when the MachineSnapshot to restore does not exist, instead of
// creating a MachineSnapshotRestore that goes Failed a moment later. kc is nil only when no cluster is reachable.
func requireSnapshot(ctx context.Context, kc *kube.Client, ns, snapshot string) error {
	if kc == nil {
		return nil
	}
	if _, err := kc.GetMachineSnapshot(ctx, ns, snapshot); err != nil {
		if kube.IsNotFound(err) {
			return fmt.Errorf("MachineSnapshot %s/%s not found: restore takes a snapshot name, not a machine name; `kaironctl get snapshots -n %s` lists the snapshots that exist", ns, snapshot, ns)
		}
		return err
	}
	return nil
}

var invalidResourceName = regexp.MustCompile(`[^a-z0-9-]+`)
