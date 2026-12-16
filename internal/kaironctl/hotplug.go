// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// withDisk returns spec.disks with name attached to claim (add=true) or
// removed (add=false).
func withDisk(disks []model.MachineDisk, name, claim string, add bool) ([]model.MachineDisk, error) {
	i := slices.IndexFunc(disks, func(d model.MachineDisk) bool { return d.Name == name })
	out := slices.Clone(disks)
	switch {
	case add && i >= 0:
		return nil, fmt.Errorf("disk %q is already in spec.disks", name)
	case add:
		out = append(out, model.MachineDisk{Name: name, ClaimName: claim})
		return out, model.ValidateDisks(out)
	case i < 0:
		return nil, fmt.Errorf("disk %q is not in spec.disks", name)
	default:
		return slices.Delete(out, i, i+1), nil
	}
}

// withInterface is withDisk for spec.network.extraInterfaces.
func withInterface(ns model.NetworkSpec, iface model.ExtraInterface, add bool) ([]model.ExtraInterface, error) {
	list := ns.ExtraInterfaces
	i := slices.IndexFunc(list, func(x model.ExtraInterface) bool { return x.Name == iface.Name })
	out := slices.Clone(list)
	switch {
	case add && i >= 0:
		return nil, fmt.Errorf("interface %q is already in spec.network.extraInterfaces", iface.Name)
	case add:
		out = append(out, iface)
		ns.ExtraInterfaces = out
		return out, model.ValidateExtraInterfaces(ns)
	case i < 0:
		return nil, fmt.Errorf("interface %q is not in spec.network.extraInterfaces", iface.Name)
	default:
		return slices.Delete(out, i, i+1), nil
	}
}

// requireClaim fails with a plain message when the PersistentVolumeClaim to
// attach does not exist, instead of reporting "attached" for a disk that
// kairon-node can never find.
func requireClaim(ctx context.Context, kc *kube.Client, ns, claim string) error {
	if _, err := kc.GetPersistentVolumeClaim(ctx, ns, claim); err != nil {
		if kube.IsNotFound(err) {
			return fmt.Errorf("PersistentVolumeClaim %s/%s not found", ns, claim)
		}
		return err
	}
	return nil
}

// hotplugRequested is the confirmation after the spec change was stored. The
// change is only a request: kairon-node applies it later, so the message does
// not claim the device is attached or detached yet.
func hotplugRequested(kind, machine, name, verb string) string {
	what := "disk"
	if kind == "nic" {
		what = "interface"
	}
	return fmt.Sprintf("machine/%s: %s %s %s requested; kairon-node applies it asynchronously (check `kaironctl %s list %s`, ATTACHED column)", machine, what, name, verb, kind, machine)
}

// hotplugPollInterval is how often --wait re-reads the Machine.
var hotplugPollInterval = 2 * time.Second

// hotplugSettled reports whether kairon-node has applied the change: the disk
// name is in status.attachedDisks (attach) or gone from it (detach); the NIC
// MAC is in status.attachedInterfaces (add) or gone from it (remove).
func hotplugSettled(m model.Machine, kind, name, mac string, present bool) bool {
	var has bool
	if kind == "nic" {
		has = slices.ContainsFunc(m.Status.AttachedInterfaces, func(a model.AttachedInterface) bool { return a.MAC == mac })
	} else {
		has = slices.Contains(m.Status.AttachedDisks, name)
	}
	return has == present
}

// waitHotplug polls the Machine until hotplugSettled or timeout. It returns a
// non-nil error on timeout, so the command exits non-zero.
func waitHotplug(ctx context.Context, kc *kube.Client, ns, machine, kind, name, mac, verb string, present bool, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		m, err := kc.GetMachine(ctx, ns, machine)
		if err == nil && hotplugSettled(m, kind, name, mac, present) {
			return nil
		}
		if err != nil && ctx.Err() == nil {
			return err
		}
		select {
		case <-ctx.Done():
			what := "disk"
			if kind == "nic" {
				what = "interface"
			}
			cause := hotplugTimeoutCause(kc, ns, machine, name)
			if cause != "" {
				cause = "; latest reason from the Machine: " + cause
			}
			return fmt.Errorf("machine/%s: %s %s %s was requested but status did not show it within %s%s; the Machine may not be Running, or kairon-node has not applied it yet (check `kaironctl %s list %s` and `kaironctl events`)", machine, what, name, verb, timeout, cause, kind, machine)
		case <-time.After(hotplugPollInterval):
		}
	}
}

// hotplugTimeoutCause reads the Machine's recent events and conditions after a
// --wait timeout and returns the newest one that names the device, as
// "Reason: message", or "". The wait context is already expired, so it uses its own.
func hotplugTimeoutCause(kc *kube.Client, ns, machine, name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m, err := kc.GetMachine(ctx, ns, machine)
	if err != nil {
		return ""
	}
	evs, _ := kc.ListEventsFor(ctx, ns, "Machine", machine)
	return hotplugCause(m, evs, name)
}

// hotplugCause picks the most recent Warning event that mentions the device (its name or claim) or is a
// runtime-config/attach failure, falling back to a False condition that mentions it.
func hotplugCause(m model.Machine, evs []model.Event, name string) string {
	claim := ""
	for _, d := range m.Spec.Disks {
		if d.Name == name {
			claim = d.ClaimName
		}
	}
	mentions := func(msg string) bool {
		return strings.Contains(msg, name) || (claim != "" && strings.Contains(msg, claim))
	}
	eventTime := func(e model.Event) time.Time {
		if e.LastTimestamp.IsZero() {
			return e.FirstTimestamp
		}
		return e.LastTimestamp
	}
	var best *model.Event
	for i := range evs {
		e := &evs[i]
		if e.Type != "Warning" {
			continue
		}
		related := mentions(e.Message) || strings.HasPrefix(e.Reason, "RuntimeConfig") || strings.Contains(e.Reason, "Attach") || strings.Contains(e.Reason, "Hotplug")
		if related && (best == nil || !eventTime(*e).Before(eventTime(*best))) {
			best = e
		}
	}
	if best != nil {
		return best.Reason + ": " + shortMessage(best.Message, 300)
	}
	for _, c := range m.Status.Conditions {
		if c.Status == "False" && c.Message != "" && mentions(c.Message) {
			return c.Reason + ": " + shortMessage(c.Message, 300)
		}
	}
	return ""
}

// hotplugWaitFlags validates --wait/--timeout for a hotplug verb.
func hotplugWaitFlags(fs *flag.FlagSet, wait, dryRun, list bool) error {
	timeoutSet := false
	fs.Visit(func(f *flag.Flag) { timeoutSet = timeoutSet || f.Name == "timeout" })
	switch {
	case wait && list:
		return fmt.Errorf("--wait applies to attach/detach (add/remove) only")
	case wait && dryRun:
		return fmt.Errorf("--wait cannot be combined with --dry-run: nothing is stored to wait for")
	case timeoutSet && !wait:
		return fmt.Errorf("--timeout needs --wait")
	}
	if wait {
		if f := fs.Lookup("timeout"); f != nil {
			if d, err := time.ParseDuration(f.Value.String()); err == nil && d <= 0 {
				return fmt.Errorf("--timeout must be greater than 0 (it is how long --wait polls); drop --wait to return immediately")
			}
		}
	}
	return nil
}

// hotplugNameArg takes the positional NAME of a disk or NIC. A flag in that
// position almost always means "--name X", which these verbs do not have.
func hotplugNameArg(kind, verb string, rest []string) (string, []string, error) {
	flagHint := "--claim PVC"
	if kind == "nic" {
		flagHint = "--bridge BR"
	}
	if len(rest) < 1 {
		return "", nil, fmt.Errorf("usage: kaironctl %s %s MACHINE NAME", kind, verb)
	}
	if strings.HasPrefix(rest[0], "-") {
		return "", nil, fmt.Errorf("%s %s: NAME is a positional argument before the flags, not a flag (there is no %s; for example `kaironctl %s %s MACHINE NAME %s`)", kind, verb, rest[0], kind, verb, flagHint)
	}
	return rest[0], rest[1:], nil
}

func cmdDisk(ctx context.Context, kc *kube.Client, args []string) {
	if len(args) < 2 {
		fatal(fmt.Errorf("usage: kaironctl disk attach|detach|list MACHINE [NAME] [--claim PVC] [--dry-run] [-o json|yaml]"))
	}
	verb, machine := args[0], args[1]
	fs := flag.NewFlagSet("disk", flag.ExitOnError)
	ns := fs.String("namespace", "default", "namespace")
	claim := fs.String("claim", "", "PersistentVolumeClaim to attach (attach only)")
	output := fs.String("output", "", "list only: json or yaml (default: table)")
	fs.StringVar(output, "o", "", "output (shorthand)")
	dryRun := fs.Bool("dry-run", false, "attach/detach only: send the change with dryRun=All, nothing is stored")
	wait := fs.Bool("wait", false, "attach/detach only: wait until status.attachedDisks shows the change")
	timeout := fs.Duration("timeout", 2*time.Minute, "with --wait: give up after this long (exit non-zero)")
	rest := args[2:]
	name := ""
	if verb != "list" {
		var nerr error
		if name, rest, nerr = hotplugNameArg("disk", verb, rest); nerr != nil {
			fatal(nerr)
		}
	}
	parseFlags(fs, rest)
	if err := checkListOutput(*output); err != nil {
		fatal(err)
	}
	if verb != "list" && *output != "" {
		fatal(fmt.Errorf("-o applies to disk list only"))
	}
	if verb == "list" && *dryRun {
		fatal(fmt.Errorf("--dry-run applies to disk attach|detach only"))
	}
	if err := hotplugWaitFlags(fs, *wait, *dryRun, verb == "list"); err != nil {
		fatal(err)
	}
	ctx = withDryRun(ctx, *dryRun)
	m, err := kc.GetMachine(ctx, *ns, machine)
	if err != nil {
		fatal(err)
	}
	var disks []model.MachineDisk
	switch verb {
	case "list":
		if err := writeDiskList(os.Stdout, m, *output); err != nil {
			fatal(err)
		}
		return
	case "attach":
		if *claim == "" {
			fatal(fmt.Errorf("--claim is required"))
		}
		if err = requireClaim(ctx, kc, *ns, *claim); err != nil {
			fatal(err)
		}
		disks, err = withDisk(m.Spec.Disks, name, *claim, true)
	case "detach":
		disks, err = withDisk(m.Spec.Disks, name, "", false)
	default:
		fatal(fmt.Errorf("unknown disk verb %q (attach, detach, list)", verb))
	}
	if err != nil {
		fatal(err)
	}
	if err := kc.PatchMachine(ctx, *ns, machine, map[string]any{
		"metadata": map[string]any{"resourceVersion": m.Metadata.ResourceVersion},
		"spec":     map[string]any{"disks": disks},
	}); err != nil {
		fatal(err)
	}
	past := map[string]string{"attach": "attached", "detach": "detached"}[verb]
	if *dryRun {
		doneMsg(ctx, fmt.Sprintf("machine/%s: disk %s", machine, name), past)
		return
	}
	if verb == "detach" && !slices.Contains(m.Status.AttachedDisks, name) {
		// It was in spec.disks but kairon-node never attached it (for example the Machine is not
		// Running): nothing was detached, only the request was dropped.
		okf("machine/%s: disk %s was not attached; removed it from spec.disks, nothing to detach", machine, name)
		return
	}
	if *wait {
		if err := waitHotplug(ctx, kc, *ns, machine, "disk", name, "", verb, verb == "attach", *timeout); err != nil {
			fatal(err)
		}
		okf("machine/%s: disk %s %s", machine, name, past)
		return
	}
	okf("%s", hotplugRequested("disk", machine, name, verb))
}

type diskRow struct {
	Name      string `json:"name"`
	ClaimName string `json:"claimName"`
	Attached  bool   `json:"attached"`
}

// writeDiskList prints `disk list`: the table by default, a JSON or YAML array
// for -o json|yaml.
func writeDiskList(w io.Writer, m model.Machine, format string) error {
	rows := make([]diskRow, 0, len(m.Spec.Disks))
	for _, d := range m.Spec.Disks {
		rows = append(rows, diskRow{d.Name, d.ClaimName, slices.Contains(m.Status.AttachedDisks, d.Name)})
	}
	if done, err := writeList(w, rows, format); done {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tCLAIM\tATTACHED")
	for _, r := range rows {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%v\n", r.Name, r.ClaimName, r.Attached)
	}
	return tw.Flush()
}

type nicRow struct {
	Name     string `json:"name"`
	Bridge   string `json:"bridge"`
	MAC      string `json:"mac"`
	Attached bool   `json:"attached"`
}

// writeNICList is writeDiskList for spec.network.extraInterfaces.
func writeNICList(w io.Writer, m model.Machine, format string) error {
	rows := make([]nicRow, 0, len(m.Spec.Network.ExtraInterfaces))
	for _, iface := range m.Spec.Network.ExtraInterfaces {
		mac := model.ExtraInterfaceMAC(m.Metadata.UID, iface)
		attached := slices.ContainsFunc(m.Status.AttachedInterfaces, func(a model.AttachedInterface) bool { return a.MAC == mac })
		rows = append(rows, nicRow{iface.Name, iface.Bridge, mac, attached})
	}
	if done, err := writeList(w, rows, format); done {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tBRIDGE\tMAC\tATTACHED")
	for _, r := range rows {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%v\n", r.Name, r.Bridge, r.MAC, r.Attached)
	}
	return tw.Flush()
}

func cmdNIC(ctx context.Context, kc *kube.Client, args []string) {
	if len(args) < 2 {
		fatal(fmt.Errorf("usage: kaironctl nic add|remove|list MACHINE [NAME] [--bridge BR] [--mac MAC] [--dry-run] [-o json|yaml]"))
	}
	verb, machine := args[0], args[1]
	fs := flag.NewFlagSet("nic", flag.ExitOnError)
	ns := fs.String("namespace", "default", "namespace")
	bridge := fs.String("bridge", "", "host bridge (add only)")
	mac := fs.String("mac", "", "MAC address (add only; default derived from the Machine)")
	output := fs.String("output", "", "list only: json or yaml (default: table)")
	fs.StringVar(output, "o", "", "output (shorthand)")
	dryRun := fs.Bool("dry-run", false, "add/remove only: send the change with dryRun=All, nothing is stored")
	wait := fs.Bool("wait", false, "add/remove only: wait until status.attachedInterfaces shows the change")
	timeout := fs.Duration("timeout", 2*time.Minute, "with --wait: give up after this long (exit non-zero)")
	rest := args[2:]
	name := ""
	if verb != "list" {
		var nerr error
		if name, rest, nerr = hotplugNameArg("nic", verb, rest); nerr != nil {
			fatal(nerr)
		}
	}
	parseFlags(fs, rest)
	if err := checkListOutput(*output); err != nil {
		fatal(err)
	}
	if verb != "list" && *output != "" {
		fatal(fmt.Errorf("-o applies to nic list only"))
	}
	if verb == "list" && *dryRun {
		fatal(fmt.Errorf("--dry-run applies to nic add|remove only"))
	}
	if err := hotplugWaitFlags(fs, *wait, *dryRun, verb == "list"); err != nil {
		fatal(err)
	}
	ctx = withDryRun(ctx, *dryRun)
	m, err := kc.GetMachine(ctx, *ns, machine)
	if err != nil {
		fatal(err)
	}
	var list []model.ExtraInterface
	nicMAC := ""
	switch verb {
	case "list":
		if err := writeNICList(os.Stdout, m, *output); err != nil {
			fatal(err)
		}
		return
	case "add":
		if *bridge == "" {
			fatal(fmt.Errorf("--bridge is required"))
		}
		iface := model.ExtraInterface{Name: name, Bridge: *bridge, MAC: *mac}
		nicMAC = model.ExtraInterfaceMAC(m.Metadata.UID, iface)
		list, err = withInterface(m.Spec.Network, iface, true)
	case "remove":
		for _, x := range m.Spec.Network.ExtraInterfaces {
			if x.Name == name {
				nicMAC = model.ExtraInterfaceMAC(m.Metadata.UID, x)
			}
		}
		list, err = withInterface(m.Spec.Network, model.ExtraInterface{Name: name}, false)
	default:
		fatal(fmt.Errorf("unknown nic verb %q (add, remove, list)", verb))
	}
	if err != nil {
		fatal(err)
	}
	if err := kc.PatchMachine(ctx, *ns, machine, map[string]any{
		"metadata": map[string]any{"resourceVersion": m.Metadata.ResourceVersion},
		"spec":     map[string]any{"network": map[string]any{"extraInterfaces": list}},
	}); err != nil {
		fatal(err)
	}
	past := map[string]string{"add": "added", "remove": "removed"}[verb]
	if *dryRun {
		doneMsg(ctx, fmt.Sprintf("machine/%s: interface %s", machine, name), past)
		return
	}
	if verb == "remove" && !slices.ContainsFunc(m.Status.AttachedInterfaces, func(a model.AttachedInterface) bool { return a.MAC == nicMAC }) {
		okf("machine/%s: interface %s was not attached; removed it from spec.network.extraInterfaces, nothing to detach", machine, name)
		return
	}
	if *wait {
		if err := waitHotplug(ctx, kc, *ns, machine, "nic", name, nicMAC, verb, verb == "add", *timeout); err != nil {
			fatal(err)
		}
		okf("machine/%s: interface %s %s", machine, name, past)
		return
	}
	okf("%s", hotplugRequested("nic", machine, name, verb))
}
