// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

// runToSucceeded plays kube and kairon-node: status and thaw are fed back,
// and the volume snapshot becomes ready, until the snapshot stops changing.
func runToSucceeded(t *testing.T, ctl *Controller, fake *snapshotTestServer, snapshot model.MachineSnapshot) model.MachineSnapshotStatus {
	t.Helper()
	for range 4 {
		snapshot.Status = fake.snapshotStatus
		if _, asked := fake.machineAnnos[model.AnnotationQuiesceRequest]; !asked {
			delete(fake.machineAnnos, model.AnnotationQuiesceStatus) // thaw confirmed
		}
		for k, vs := range fake.volumeSnapshots {
			vs.Status.ReadyToUse = readyBoolPtr(true)
			fake.volumeSnapshots[k] = vs
		}
		if snapshot.Status.Phase == "Succeeded" {
			return snapshot.Status
		}
		if err := ctl.reconcileSnapshot(context.Background(), snapshot, machinesByKey(quiesceMachine(fake.machineAnnos))); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatalf("never succeeded: %+v", fake.snapshotStatus)
	return model.MachineSnapshotStatus{}
}

func TestSnapshotRecordsWhetherTheGuestWasQuiesced(t *testing.T) {
	for _, tc := range []struct {
		name      string
		requested time.Time
		confirmed bool
		want      string
	}{
		{"freeze confirmed", time.Now(), true, model.SnapshotQuiesced},
		{"freeze timed out", time.Now().Add(-time.Hour), false, model.SnapshotCrashConsistent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := model.FormatQuiesceRef("snap", tc.requested)
			annos := map[string]string{model.AnnotationQuiesceRequest: ref}
			if tc.confirmed {
				annos[model.AnnotationQuiesceStatus] = ref
			}
			ctl, fake := newSnapshotTestController(t, annos)
			fake.snapshotStatus.Phase = "Freezing"
			got := runToSucceeded(t, ctl, fake, snapshotWithPhase("Freezing"))
			if got.Consistency != tc.want || !strings.Contains(got.Message, tc.want) {
				t.Fatalf("consistency %q message %q, want %q", got.Consistency, got.Message, tc.want)
			}
		})
	}
}

func TestSnapshotWithoutAGuestAgentIsCrashConsistent(t *testing.T) {
	ctl, fake := newSnapshotTestController(t, nil)
	machine := quiesceMachine(nil)
	machine.Spec.GuestAgent.Enabled = false
	if err := ctl.reconcileSnapshot(context.Background(), snapshotWithPhase(""), machinesByKey(machine)); err != nil {
		t.Fatal(err)
	}
	if fake.snapshotStatus.Consistency != model.SnapshotCrashConsistent {
		t.Fatalf("%+v", fake.snapshotStatus)
	}
}

// Volume snapshots from an earlier pass may predate the freeze, so nothing is claimed.
func TestSnapshotDoesNotClaimQuiescedForVolumeSnapshotsItDidNotSeeRequested(t *testing.T) {
	ref := model.FormatQuiesceRef("snap", time.Now())
	ctl, fake := newSnapshotTestController(t, map[string]string{model.AnnotationQuiesceRequest: ref, model.AnnotationQuiesceStatus: ref})
	fake.volumeSnapshots["snap-root"] = model.VolumeSnapshot{Metadata: model.ObjectMeta{Name: "snap-root", Namespace: "prod"}}
	if err := ctl.reconcileSnapshot(context.Background(), snapshotWithPhase("Freezing"), machinesByKey(quiesceMachine(fake.machineAnnos))); err != nil {
		t.Fatal(err)
	}
	if fake.snapshotStatus.Consistency != "" {
		t.Fatalf("claimed %q", fake.snapshotStatus.Consistency)
	}
}

func TestRequireQuiesceFailsInsteadOfFallingBack(t *testing.T) {
	for _, tc := range []struct {
		name  string
		phase string
		agent bool
	}{{"timed out", "Freezing", true}, {"no guest agent", "", false}} {
		t.Run(tc.name, func(t *testing.T) {
			ref := model.FormatQuiesceRef("snap", time.Now().Add(-time.Hour))
			ctl, fake := newSnapshotTestController(t, map[string]string{model.AnnotationQuiesceRequest: ref})
			snapshot := snapshotWithPhase(tc.phase)
			snapshot.Spec.RequireQuiesce = true
			machine := quiesceMachine(fake.machineAnnos)
			machine.Spec.GuestAgent.Enabled = tc.agent
			if err := ctl.reconcileSnapshot(context.Background(), snapshot, machinesByKey(machine)); err != nil {
				t.Fatal(err)
			}
			if fake.snapshotStatus.Phase != "Failed" || len(fake.volumeSnapshots) != 0 || fake.snapshotStatus.Consistency != "" {
				t.Fatalf("status %+v, %d volume snapshots", fake.snapshotStatus, len(fake.volumeSnapshots))
			}
			if _, held := fake.machineAnnos[model.AnnotationQuiesceRequest]; held && tc.agent {
				t.Fatal("freeze request left behind")
			}
		})
	}
}
