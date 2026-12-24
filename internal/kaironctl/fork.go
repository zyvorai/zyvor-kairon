// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

const maxForkCount = 32

// forkDefaultWait is above FluxVM's snapshot_save deadline floor (120 s), so the CLI never gives up before the
// server does.
const forkDefaultWait = 150 * time.Second

// forkContextTimeout is the overall deadline for `fork`: the --wait time plus room for the requests around it.
// The generic 30 s command deadline used to cut a longer --wait short with "context deadline exceeded".
func forkContextTimeout(args []string) time.Duration {
	wait, noWait := forkDefaultWait, false
	for i, a := range args {
		name, val, joined := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !strings.HasPrefix(a, "-") {
			continue
		}
		switch name {
		case "no-wait":
			noWait = !joined || val != "false"
		case "wait":
			if !joined && i+1 < len(args) {
				val = args[i+1]
			}
			if d, err := time.ParseDuration(val); err == nil && d > 0 {
				wait = d
			}
		}
	}
	if noWait {
		return 30 * time.Second
	}
	return wait + 30*time.Second
}

// cmdFork creates fork children of a running Machine and, unless
// --no-wait, waits for them to reach Running.
func cmdFork(ctx context.Context, kc *kube.Client, args []string) {
	ns, args := nsFlag(args)
	if len(args) < 1 || args[0] == "" || args[0][0] == '-' {
		fatal(fmt.Errorf("usage: kaironctl fork MACHINE [--count N] [--prefix P] [--identity unique|best-effort|preserve] [--wait 60s | --no-wait]"))
	}
	parent := args[0]
	fs := flag.NewFlagSet("fork", flag.ExitOnError)
	count := fs.Int("count", 1, "number of children (1-32)")
	prefix := fs.String("prefix", "", "child name prefix; children are PREFIX-1..N (default MACHINE-fork-XXXXXX)")
	identity := fs.String("identity", "", "fork identity mode: unique, best-effort or preserve (default: FluxVM's default, unique, which needs the FluxVM guest agent)")
	wait := fs.Duration("wait", forkDefaultWait, "how long to wait for the children to run (a fork snapshots guest RAM, so large guests need minutes)")
	noWait := fs.Bool("no-wait", false, "create the children and return immediately")
	parseFlags(fs, args[1:])
	names, err := forkMachine(ctx, kc, ns, parent, *count, *prefix, *identity)
	if err != nil {
		fatal(err)
	}
	if *noWait {
		okf("created %s", strings.Join(names, ", "))
		return
	}
	if err := waitForRunning(ctx, kc, ns, names, *wait); err != nil {
		fatal(err)
	}
	okf("forked machine/%s into %s", parent, strings.Join(names, ", "))
}

// forkMachine creates count child Machines of running Machine parent. Each
// child copies the parent's spec, is pinned to the parent's node, and
// carries AnnotationForkFrom (and AnnotationForkIdentity when identity is set); kairon-node then forks the parent's FluxVM
// runtime instead of booting the child.
func forkMachine(ctx context.Context, kc *kube.Client, ns, parent string, count int, prefix, identity string) ([]string, error) {
	if err := model.ValidateForkIdentity(identity); err != nil {
		return nil, err
	}
	if count < 1 || count > maxForkCount {
		return nil, fmt.Errorf("count must be 1-%d", maxForkCount)
	}
	src, err := kc.GetMachine(ctx, ns, parent)
	if err != nil {
		return nil, err
	}
	if src.Status.Phase != "Running" || src.Spec.NodeName == "" {
		return nil, fmt.Errorf("machine %s/%s is %q; only a Running Machine can be forked", ns, parent, src.Status.Phase)
	}
	if len(src.Spec.Volumes) > 0 || len(src.Spec.Disks) > 0 || len(src.Spec.DeviceClaims) > 0 {
		return nil, fmt.Errorf("machine %s/%s has volumes, disks or device claims; fork copies only the boot disk", ns, parent)
	}
	if b := src.UnforkableBackend(); b != "" {
		return nil, fmt.Errorf("machine %s/%s runs on the %s backend; FluxVM forks only flux-vm Machines", ns, parent, b)
	}
	if prefix == "" {
		buf := make([]byte, 3)
		_, _ = rand.Read(buf)
		prefix = parent + "-fork-" + hex.EncodeToString(buf)
	}
	names := make([]string, count)
	for i := range names {
		names[i] = fmt.Sprintf("%s-%d", prefix, i+1)
		// FluxVM names the child runtime RuntimeName()+"-1", max 63 chars.
		if n := len("kairon-"+ns+"-"+names[i]) + 2; n > 63 {
			return nil, fmt.Errorf("child name %q is too long for a FluxVM runtime name (%d > 63 chars); use a shorter --prefix", names[i], n)
		}
	}
	spec := src.Spec
	spec.PowerState = "Running"
	// The Secret is bound to the source Machine only; the copy has its disk.
	spec.CloudInit.SecretRef = nil
	annotations := map[string]string{model.AnnotationForkFrom: parent}
	if identity != "" {
		annotations[model.AnnotationForkIdentity] = identity
	}
	for _, name := range names {
		child := model.Machine{
			TypeMeta: model.TypeMeta{APIVersion: model.APIVersion, Kind: model.KindMachine},
			Metadata: model.ObjectMeta{
				Name:        name,
				Namespace:   ns,
				Labels:      map[string]string{model.LabelForkedFrom: parent, model.AssignedNodeLabel: src.Spec.NodeName},
				Annotations: maps.Clone(annotations),
			},
			Spec: spec,
		}
		if _, err := kc.CreateMachine(ctx, ns, child); err != nil {
			return nil, fmt.Errorf("create %s/%s: %w", ns, name, err)
		}
	}
	return names, nil
}

// forkPollInterval is how often waitForRunning re-reads the children.
var forkPollInterval = time.Second

// forkChildFailure is why a child is not coming up: its status.message when it is in Error or Failed, "" when it
// is still starting.
func forkChildFailure(m model.Machine) string {
	if m.Status.Phase != "Error" && m.Status.Phase != "Failed" {
		return ""
	}
	if m.Status.Message != "" {
		return shortMessage(m.Status.Message, 400)
	}
	return "phase " + m.Status.Phase + " (no message; see `kaironctl events " + m.Metadata.Name + "`)"
}

// forkFailureError names each failed child with the real reason and how to delete it: a child that failed stays
// behind in Error.
func forkFailureError(failed map[string]string, order []string) error {
	var b strings.Builder
	var del []string
	for _, name := range order {
		if why, ok := failed[name]; ok {
			fmt.Fprintf(&b, "\n  machine/%s: %s", name, why)
			del = append(del, name)
		}
	}
	return fmt.Errorf("fork failed:%s\nthe failed child Machine(s) were left in Error; remove with `kaironctl delete machine %s`", b.String(), strings.Join(del, " "))
}

func waitForRunning(ctx context.Context, kc *kube.Client, ns string, names []string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	pending := append([]string(nil), names...)
	failed := map[string]string{}
	for {
		var still []string
		for _, name := range pending {
			m, err := kc.GetMachine(ctx, ns, name)
			if err == nil {
				if why := forkChildFailure(m); why != "" {
					failed[name] = why
					continue
				}
			}
			if err != nil || m.Status.Phase != "Running" {
				still = append(still, name)
			}
		}
		pending = still
		if len(failed) > 0 && len(pending) == 0 {
			return forkFailureError(failed, names)
		}
		if len(pending) == 0 {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			if len(failed) > 0 {
				return forkFailureError(failed, names)
			}
			return fmt.Errorf("timed out waiting for %[2]s to run (after %[1]s); check `kaironctl get machines` and `kaironctl events` (the child Machine's status.message has the reason if it failed)", timeout, strings.Join(pending, ", "))
		}
		select {
		case <-ctx.Done():
		case <-time.After(forkPollInterval):
		}
	}
}
