// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"fmt"
	"github.com/zyvorai/kairon/internal/crddrift"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/zyvorai/kairon/internal/model"
)

type accessOptions struct {
	SSH, RDP, Off, AutoForward bool
	Hostname                   string
	SSHListener, RDPListener   string
}

// accessPatch builds the merge patch for spec.access. With --off the whole
// block is removed (null), which makes kairon-controller delete the routes.
func accessPatch(o accessOptions, cur *model.GatewayAccessSpec) (map[string]any, error) {
	if o.Off {
		return map[string]any{"spec": map[string]any{"access": nil}}, nil
	}
	g := model.GatewayAccessSpec{}
	if cur != nil {
		g = *cur
	}
	if o.SSH {
		g.SSH = true
	}
	if o.RDP {
		g.RDP = true
	}
	if o.AutoForward {
		g.AutoForward = true
	}
	if o.Hostname != "" {
		g.Hostname = o.Hostname
	}
	if o.SSHListener != "" {
		g.SSHListener = o.SSHListener
	}
	if o.RDPListener != "" {
		g.RDPListener = o.RDPListener
	}
	if !g.Requested() {
		return nil, fmt.Errorf("nothing requested: pass --ssh and/or --rdp (or --off to remove)")
	}
	if err := model.ValidateGatewayAccess(&model.AccessSpec{Gateway: &g}); err != nil {
		return nil, err
	}
	return map[string]any{"spec": map[string]any{"access": map[string]any{"gateway": g}}}, nil
}

// checkAccessPersisted catches an API server whose Machine CRD predates
// spec.access: it prunes the unknown field, the patch "succeeds" and nothing
// is requested. Without this the command would print "no gateway access
// requested" right after being asked to request it.
func checkAccessPersisted(o accessOptions, m model.Machine, clientVersion string) error {
	if o.Off {
		return nil
	}
	if m.Spec.Access == nil || !m.Spec.Access.Gateway.Requested() {
		return fmt.Errorf("machine/%s: %s", m.Metadata.Name, crddrift.OlderThanClient("spec.access", clientVersion))
	}
	return nil
}

func writeAccess(w io.Writer, m model.Machine) {
	g := (*model.GatewayAccessSpec)(nil)
	if m.Spec.Access != nil {
		g = m.Spec.Access.Gateway
	}
	if !g.Requested() {
		_, _ = fmt.Fprintf(w, "machine/%s: no gateway access requested (kaironctl access %s --ssh)\n", m.Metadata.Name, m.Metadata.Name)
		return
	}
	if c, ok := model.FindCondition(m.Status.Conditions, model.ConditionGatewayReady); ok {
		_, _ = fmt.Fprintf(w, "GatewayReady: %s (%s) %s\n", c.Status, c.Reason, c.Message)
	} else {
		_, _ = fmt.Fprintln(w, "GatewayReady: not reported yet (is the controller running with machineGateway.enabled?)")
	}
	if c, ok := model.FindCondition(m.Status.Conditions, model.ConditionForwardsPending); ok && c.Status == "True" {
		_, _ = fmt.Fprintf(w, "ForwardsPending: %s\n", c.Message)
	}
	if m.Status.Access == nil {
		return
	}
	for _, e := range m.Status.Access.Gateway {
		host := e.Hostname
		if host == "" {
			host = e.Address
		}
		_, _ = fmt.Fprintf(w, "%-4s %s:%d  via %s/%s -> node %s:%d\n", e.Protocol, host, e.Port, e.RouteKind, e.Route, e.NodeIP, e.HostPort)
	}
}

func newAccessCmd(opts *Options) *cobra.Command {
	var o accessOptions
	cmd := &cobra.Command{
		Use:   "access MACHINE [--ssh] [--rdp] [--hostname NAME] [--auto-forward] [--off]",
		Short: "Request or show Gateway API access (SSH/RDP) for a Machine",
		Long: `Sets spec.access.gateway so kairon-controller publishes the Machine's forwarded
SSH and/or RDP port through a Gateway API route (see
docs/guides/machine-gateway-access.md). Off by default cluster-wide: the
controller must run with machineGateway.enabled, and the Machine needs a
spec.network.forwards entry for each port (or --auto-forward). With no flags it
shows the current request and the resulting address.`,
		Example: `  $ kaironctl access web-1 --ssh --auto-forward
  $ kaironctl access web-1 --ssh --rdp --hostname web-1.example.com
  $ kaironctl access web-1
  $ kaironctl access web-1 --off`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeMachineNames(&opts.Namespace),
		RunE: func(cmd *cobra.Command, args []string) error {
			kc, err := newKubeClient()
			if err != nil {
				return err
			}
			ns := opts.Namespace
			m, err := kc.GetMachine(cmd.Context(), ns, args[0])
			if err != nil {
				return fmt.Errorf("machine/%s: %w", args[0], err)
			}
			f := cmd.Flags()
			changing := o.SSH || o.RDP || o.Off || o.AutoForward || f.Changed("hostname") || f.Changed("ssh-listener") || f.Changed("rdp-listener")
			if changing {
				var cur *model.GatewayAccessSpec
				if m.Spec.Access != nil {
					cur = m.Spec.Access.Gateway
				}
				patch, err := accessPatch(o, cur)
				if err != nil {
					return err
				}
				if err := kc.PatchMachine(cmd.Context(), ns, args[0], patch); err != nil {
					return err
				}
				if m, err = kc.GetMachine(cmd.Context(), ns, args[0]); err != nil {
					return err
				}
				if err := checkAccessPersisted(o, m, opts.Version); err != nil {
					return err
				}
			}
			writeAccess(os.Stdout, m)
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.SSH, "ssh", false, "publish the guest's SSH port (22)")
	f.BoolVar(&o.RDP, "rdp", false, "publish the guest's RDP port (3389)")
	f.StringVar(&o.Hostname, "hostname", "", "hostname to dial (TLSRoute SNI)")
	f.StringVar(&o.SSHListener, "ssh-listener", "", "parent Gateway listener for SSH (default from the chart)")
	f.StringVar(&o.RDPListener, "rdp-listener", "", "parent Gateway listener for RDP (default from the chart)")
	f.BoolVar(&o.AutoForward, "auto-forward", false, "let the controller add the missing hostPort forward (applies when the VM runtime is next created)")
	f.BoolVar(&o.Off, "off", false, "remove the gateway access request")
	return cmd
}
