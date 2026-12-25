// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agentplane

import (
	"fmt"
	"strings"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

// Verdict answers "why is it stuck": one sentence, the evidence it rests on
// and what to do. Known is false when nothing read names a cause; the
// sentence then says so and the raw evidence is all there is.
type Verdict struct {
	// State is pending, not running, failed, blocked or deleting.
	State string `json:"state"`
	Known bool   `json:"known"`
	// Waiting marks an object that is simply not finished yet.
	Waiting  bool     `json:"waiting,omitempty"`
	Sentence string   `json:"sentence"`
	Evidence []string `json:"evidence,omitempty"`
	Fix      string   `json:"fix,omitempty"`
}

// NodeFact is the state of the node a Machine is placed on.
type NodeFact struct {
	Name    string `json:"name"`
	Found   bool   `json:"found"`
	Ready   string `json:"ready,omitempty"` // status of the Ready condition
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

const (
	// youngFor is how long an object may sit without an explanation before
	// that is itself worth reporting.
	youngFor = 5 * time.Minute
	// migrationSlowAfter matches the dashboard's "stuck migration" insight.
	migrationSlowAfter = 30 * time.Minute
)

// Why explains a Machine, Migration or Snapshot that is not where it was asked
// to be, and returns nil for one that is. It uses only what is in f: a fact
// that could not be read is listed in f.Unread and is never taken as fine.
func Why(f DiagnoseFacts) *Verdict {
	var v *Verdict
	switch f.Kind {
	case "Machine":
		v = whyMachine(f)
	case "Migration":
		v = whyMigration(f)
	case "Snapshot":
		v = whySnapshot(f)
	}
	if v == nil {
		return nil
	}
	v.Evidence = append(v.Evidence, baseEvidence(f)...)
	return v
}

func known(state, sentence, fix string, evidence ...string) *Verdict {
	return &Verdict{State: state, Known: true, Sentence: sentence, Fix: fix, Evidence: evidence}
}

func waiting(state, sentence string) *Verdict {
	v := known(state, sentence, "Nothing to do yet; check again in a few minutes.")
	v.Waiting = true
	return v
}

func unknown(state, what, fix string) *Verdict {
	return &Verdict{State: state, Sentence: "The cause is unknown: " + what, Fix: fix}
}

// age is how long ago t was; a missing time counts as long ago, so that it
// never passes for "just created".
func age(f DiagnoseFacts, t time.Time) time.Duration {
	if t.IsZero() {
		return 1<<63 - 1
	}
	now := f.Now
	if now.IsZero() {
		now = time.Now()
	}
	return now.Sub(t)
}

func oneSentence(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.TrimRight(s, ".")
}

func baseEvidence(f DiagnoseFacts) []string {
	var out []string
	if f.Phase != "" {
		out = append(out, "phase "+f.Phase)
	}
	if f.Message != "" {
		out = append(out, "status message: "+f.Message)
	}
	for _, c := range f.Conditions {
		if conditionBad(c) && !idleOnPurpose(c, f.PowerState) {
			s := fmt.Sprintf("condition %s=%s", c.Type, c.Status)
			if c.Reason != "" {
				s += " (" + c.Reason + ")"
			}
			if c.Message != "" && c.Message != f.Message {
				s += ": " + c.Message
			}
			out = append(out, s)
		}
	}
	var warnings []string
	for _, e := range f.Events {
		if strings.EqualFold(e.Type, "Warning") {
			warnings = append(warnings, fmt.Sprintf("event %s (x%d): %s", e.Reason, max(e.Count, 1), e.Message))
		}
	}
	if len(warnings) > 3 {
		warnings = warnings[len(warnings)-3:]
	}
	out = append(out, warnings...)
	if n := f.Node; n != nil {
		switch {
		case !n.Found:
			out = append(out, fmt.Sprintf("node %s does not exist", n.Name))
		default:
			s := fmt.Sprintf("node %s: Ready=%s", n.Name, n.Ready)
			if n.Reason != "" {
				s += " (" + n.Reason + ")"
			}
			out = append(out, s)
		}
	} else if f.NodeNote != "" {
		out = append(out, f.NodeNote)
	}
	for _, u := range f.Unread {
		out = append(out, "could not read "+u)
	}
	return out
}

func condition(f DiagnoseFacts, typ string) (FactCondition, bool) {
	for _, c := range f.Conditions {
		if c.Type == typ {
			return c, true
		}
	}
	return FactCondition{}, false
}

// nodeDown says what is wrong with the Machine's node, or "".
func nodeDown(f DiagnoseFacts) string {
	n := f.Node
	switch {
	case n == nil:
		return ""
	case !n.Found:
		return fmt.Sprintf("node %s no longer exists", n.Name)
	case n.Ready != "True":
		return fmt.Sprintf("node %s is not Ready", n.Name)
	}
	return ""
}

const fixNode = "Bring the node and its kairon-node pod back. If the host is gone for good, follow the fencing guide (docs/guides/fencing.md) before starting the Machine elsewhere."

func whyMachine(f DiagnoseFacts) *Verdict {
	if !f.DeletedAt.IsZero() {
		return whyDeleting(f)
	}
	desired := f.PowerState
	if desired == "" {
		desired = "Running"
	}
	state := "pending"
	switch f.Phase {
	case "Failed", "Error", "Lost":
		state = "failed"
	case "Blocked":
		state = "blocked"
	case "Pending", "":
	default:
		state = "not running"
	}
	if c, ok := condition(f, model.ConditionNodeUnreachable); ok && c.Status == "True" {
		return known(state, oneSentence(fmt.Sprintf("Node %s is unreachable, so Kairon cannot tell whether the guest is running", f.NodeName))+".", fixNode)
	}
	if c, ok := condition(f, model.ConditionValid); ok && c.Status == "False" {
		return known(state, "The Machine's spec is invalid: "+oneSentence(c.Message)+".", "Correct the field the message names (kubectl edit machine), or delete the Machine and create it again.")
	}
	if down := nodeDown(f); down != "" && desired == "Running" {
		return known(state, "Its "+down+", so the status shown may be out of date and nothing on it can act.", fixNode)
	}
	if desiredPhase(desired) == f.Phase {
		return nil
	}
	ready, hasReady := condition(f, "Ready")
	// A Machine asked to be off that is merely on its way there is not stuck.
	if desired != "Running" && state == "not running" && (!hasReady || ready.Reason != "HibernateRefused") {
		return nil
	}

	if f.NodeName == "" {
		if c, ok := condition(f, "Scheduled"); ok && c.Status == "False" {
			return whyUnscheduled(c)
		}
	}
	if hasReady && ready.Status == "False" {
		if v := whyNotReady(f, state, ready); v != nil {
			return v
		}
	}
	msg := oneSentence(f.Message)
	switch {
	case state == "failed" && msg != "":
		return known(state, "It failed: "+msg+".", "Correct what the message names; if it does not retry by itself, delete the Machine and create it again.")
	case state == "blocked" && msg != "":
		return known(state, "It is blocked: "+msg+".", "Remove what the message names.")
	case state == "pending" && f.NodeName == "" && msg != "":
		return known(state, "It has not been scheduled yet: "+msg+".", "Provide what the message is waiting for.")
	case state == "failed":
		return unknown(state, "it is "+f.Phase+" and the status gives no reason.", "Read the events and the kairon-controller and kairon-node logs.")
	case age(f, f.Created) < youngFor:
		return waiting(state, "It was created a moment ago and is still starting.")
	case f.NodeName == "" && desired == "Running":
		return unknown(state, "nothing has scheduled it and no status says why.", "Check that kairon-controller is running and read its logs.")
	case f.NodeName != "":
		return unknown(state, fmt.Sprintf("it is placed on node %s but is not %s, and no status says why.", f.NodeName, strings.ToLower(desired)), "Read the logs of the kairon-node pod on that node.")
	}
	return unknown(state, "it has not reached the requested state and no status says why.", "Read the kairon-controller logs.")
}

func desiredPhase(desired string) string {
	switch desired {
	case "Stopped", "Halted", "Paused", model.PowerStateHibernated:
		return desired
	}
	return "Running"
}

func whyUnscheduled(c FactCondition) *Verdict {
	msg := oneSentence(c.Message)
	sentence, fix := "No node can take it: "+msg+".", "Free capacity, add a matching node, or relax the Machine's resources and placement."
	switch c.Reason {
	case "QuotaBlocked":
		sentence, fix = "A MachineQuota blocks it: "+msg+".", "Stop or delete other Machines, or raise the quota (kaironctl get quotas)."
	case "VolumesNotReady":
		sentence, fix = "It is waiting for its volumes: "+msg+".", "Check the PersistentVolumeClaim or Atlas volume the message names."
	case "TopologyUnsatisfiable":
		sentence, fix = "No node can satisfy its CPU, NUMA or device requirements: "+msg+".", "Relax spec.topology, spec.devices or hugepages, or add a node that has them."
	case "CPUPinningFailed":
		sentence, fix = "Its CPUs could not be pinned: "+msg+".", "Ask for fewer vCPUs, turn CPU pinning off, or free cores on an eligible node."
	case "DRAAllocationPending":
		sentence, fix = "It is waiting for a device allocation: "+msg+".", "Check the ResourceClaim and the DRA driver."
	case model.ReasonAcceleratorProfileUnavailable:
		sentence, fix = "Its accelerator profile is not available: "+msg+".", "Check the MachineAcceleratorProfile and the nodes that offer it."
	case "Unschedulable":
	default:
		sentence, fix = fmt.Sprintf("It has not been scheduled (%s): %s.", c.Reason, msg), "Remove what the message names."
	}
	return known("pending", sentence, fix)
}

// whyNotReady reads the Ready=False reasons kairon-node records. It returns
// nil for one that only describes the power state.
func whyNotReady(f DiagnoseFacts, state string, c FactCondition) *Verdict {
	msg := oneSentence(c.Message)
	if msg == "" {
		msg = oneSentence(f.Message)
	}
	with := func(lead string) string {
		if msg == "" {
			return lead + "."
		}
		return lead + ": " + msg + "."
	}
	on := "kairon-node"
	if f.NodeName != "" {
		on = "kairon-node on " + f.NodeName
	}
	switch c.Reason {
	case "PoweredOff", "Paused", "Halted", "Hibernated":
		return nil
	case "ReconcileFailed":
		return known(state, with(on+" could not bring it to the requested state"), "Correct what the error names; kairon-node retries by itself.")
	case "BackendUnavailable":
		return known(state, with("The hypervisor backend it asks for is not available on its node"), "Install or enable that backend on the node, or choose another one.")
	case "FluxVMAuthRequired":
		return known(state, with(on+" is not allowed to use FluxVM"), "Give kairon-node the FluxVM API token (see docs/installation.md).")
	case "CloningDisk", "Creating":
		if age(f, f.Created) < migrationSlowAfter {
			return waiting(state, with("Its disk or runtime is still being prepared"))
		}
		return known(state, with("Preparing its disk or runtime has taken over 30 minutes"), "Check the storage behind it and the kairon-node logs.")
	case "IncomingRuntimeMissing":
		return known(state, with("The runtime a migration should have handed over is missing"), "Check the MachineMigration for this Machine (kaironctl get migrations).")
	case "NoRuntime":
		return known(state, with("It has no runtime to act on"), "Set powerState Running to create one.")
	case "HibernateRefused":
		return known(state, with("It cannot be hibernated"), "Set powerState back to Running or Stopped.")
	case "ResumeWaiting":
		return known(state, with("It is waiting to resume from hibernation"), "Make the node holding the saved state available, or discard the saved state to boot cold.")
	case "ResumeBlocked":
		return known(state, with("Its saved state cannot be resumed here"), "Resume on a compatible node, or discard the saved state to boot cold (this loses the guest's memory).")
	case "ShuttingDown":
		return waiting(state, with("The guest is shutting down"))
	case "StaticIPConflict":
		return known(state, with("Its static IP address is in conflict"), "Choose a free address in spec.network.")
	case "WaitingForCloudInitSecret":
		return known(state, with("It is waiting for its cloud-init Secret"), "Create the Secret that spec.cloudInit.secretRef names, in the same namespace.")
	case "RootDiskOnAnotherNode", "RootDiskMissing", "RootImageChanged":
		return known(state, with("Its root disk cannot be used"), "Follow the message; see docs/guides/storage.md before changing the disk or image.")
	case "Restoring", "BackupRestoreInProgress", "OperationInProgress":
		return waiting(state, with("Another operation holds it"))
	}
	if msg == "" {
		return nil
	}
	return known(state, fmt.Sprintf("It is not ready (%s): %s.", c.Reason, msg), "Remove what the message names.")
}

func whyDeleting(f DiagnoseFacts) *Verdict {
	const state = "deleting"
	ours := false
	var others []string
	for _, name := range f.Finalizers {
		if name == model.Finalizer {
			ours = true
		} else {
			others = append(others, name)
		}
	}
	since := age(f, f.DeletedAt)
	if ours {
		unreachable, _ := condition(f, model.ConditionNodeUnreachable)
		down := nodeDown(f)
		if down == "" && unreachable.Status == "True" {
			down = fmt.Sprintf("node %s is unreachable", f.NodeName)
		}
		if down != "" {
			return known(state, "Deletion waits for kairon-node to remove the runtime, but its "+down+".", fixNode,
				"finalizer "+model.Finalizer)
		}
		if c, ok := condition(f, "Ready"); ok && c.Reason == "ReconcileFailed" && !c.Since.Before(f.DeletedAt) {
			return known(state, "kairon-node could not remove the runtime: "+oneSentence(c.Message)+".", "Correct what the error names; kairon-node retries by itself.",
				"finalizer "+model.Finalizer)
		}
	} else if len(others) > 0 {
		return known(state, "Kairon has finished; it is held by finalizers that belong to something else: "+strings.Join(others, ", ")+".",
			"Check the controller that owns those finalizers.")
	}
	evidence := []string{"finalizers: " + strings.Join(f.Finalizers, ", ")}
	if since < youngFor {
		v := waiting(state, "It is being deleted and is not stuck yet.")
		v.Evidence = evidence
		return v
	}
	v := unknown(state, "it was asked to be deleted more than 5 minutes ago and no status says what is holding it.",
		"Read the kairon-node and kairon-controller logs. Do not remove the finalizer by hand: that can leave the guest running.")
	v.Evidence = evidence
	return v
}

func whyMigration(f DiagnoseFacts) *Verdict {
	msg := oneSentence(f.Message)
	check := "Check where the Machine is running (kaironctl describe machine " + f.Machine + "), correct the cause, then start a new migration."
	switch f.Phase {
	case "Succeeded", "Cancelled":
		return nil
	case "Failed":
		if msg == "" {
			return unknown("failed", "the migration failed without a message.", "Read the events and the kairon-controller and kairon-node logs.")
		}
		return known("failed", "The migration failed: "+msg+".", check)
	case "Blocked":
		if msg == "" {
			return unknown("blocked", "the migration is blocked without a message.", "Read the kairon-controller logs.")
		}
		return known("blocked", "The migration is blocked: "+msg+".", "Remove what the message names, or cancel it and start again.")
	case "NeedsRecovery":
		s := "The migration cannot tell which node owns the Machine and waits for an operator's decision."
		if msg != "" {
			s = "The migration needs an operator's decision: " + msg + "."
		}
		return known("blocked", s, "Read the diagnosis, check both hosts, then use kaironctl recover (docs/guides/live-migration.md).")
	case "", "Pending":
		switch {
		case msg != "":
			return known("pending", "The migration has not started: "+msg+".", "Remove what the message names, or cancel it.")
		case age(f, f.Created) < youngFor:
			return waiting("pending", "The migration was just requested.")
		}
		return unknown("pending", "the migration has not started and no status says why.", "Check that kairon-controller is running and read its logs.")
	}
	if age(f, f.Created) < migrationSlowAfter {
		return nil
	}
	return unknown("not running", "the migration has been in "+f.Phase+" for over 30 minutes and no status says why.", "Read the kairon-node logs on the source and target nodes, or cancel it.")
}

func whySnapshot(f DiagnoseFacts) *Verdict {
	msg := oneSentence(f.Message)
	switch {
	case f.Phase == "Succeeded" && f.DeletedAt.IsZero():
		return nil
	case !f.DeletedAt.IsZero():
		if age(f, f.DeletedAt) < youngFor {
			return waiting("deleting", "The snapshot is being deleted and is not stuck yet.")
		}
		v := unknown("deleting", "the snapshot was asked to be deleted more than 5 minutes ago and is still here.", "Read the kairon-controller logs.")
		v.Evidence = []string{"finalizers: " + strings.Join(f.Finalizers, ", ")}
		return v
	case f.Phase == "Failed" && msg != "":
		return known("failed", "The snapshot failed: "+msg+".", "Correct the cause, then take a new snapshot.")
	case f.Phase == "Failed":
		return unknown("failed", "the snapshot failed without a message.", "Read the kairon-controller logs.")
	case age(f, f.Created) < youngFor:
		return waiting("pending", "The snapshot is still being taken.")
	case msg != "":
		return known("pending", "The snapshot is not finished: "+msg+".", "Check the VolumeSnapshots and the snapshot class.")
	}
	return unknown("pending", "the snapshot has not finished and no status says why.", "Check the VolumeSnapshots, the snapshot-controller and the kairon-controller logs.")
}
