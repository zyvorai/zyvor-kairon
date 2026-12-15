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
	"text/tabwriter"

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
	rest := args[2:]
	name := ""
	if verb != "list" {
		if len(rest) < 1 {
			fatal(fmt.Errorf("usage: kaironctl disk %s MACHINE NAME", verb))
		}
		name, rest = rest[0], rest[1:]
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
	rest := args[2:]
	name := ""
	if verb != "list" {
		if len(rest) < 1 {
			fatal(fmt.Errorf("usage: kaironctl nic %s MACHINE NAME", verb))
		}
		name, rest = rest[0], rest[1:]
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
	ctx = withDryRun(ctx, *dryRun)
	m, err := kc.GetMachine(ctx, *ns, machine)
	if err != nil {
		fatal(err)
	}
	var list []model.ExtraInterface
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
		list, err = withInterface(m.Spec.Network, model.ExtraInterface{Name: name, Bridge: *bridge, MAC: *mac}, true)
	case "remove":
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
	okf("%s", hotplugRequested("nic", machine, name, verb))
}
