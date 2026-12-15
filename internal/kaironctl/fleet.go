// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zyvorai/kairon/internal/fleet"
	"github.com/zyvorai/kairon/internal/model"
)

// fleetKindsHelp lists the accepted RESOURCE names, built from the same table
// fleet.ResourceForKind reads, so it cannot drift.
var fleetKindsHelp = func() string {
	var b strings.Builder
	b.WriteString("RESOURCE is a kind (case-insensitive) or its plural, one of:\n")
	for _, r := range fleet.SortedResources() {
		fmt.Fprintf(&b, "  %s (%s)\n", model.FleetKinds[r], r)
	}
	return strings.TrimRight(b.String(), "\n")
}()

func newFleetCmd(opts *Options) *cobra.Command {
	cmd := &cobra.Command{Use: "fleet", Short: "Operate enterprise fleet policies, plans, templates and usage ledgers"}
	cmd.AddCommand(&cobra.Command{Use: "resources", Short: "List the fleet resource names accepted by get, create and delete", Long: "List the fleet resource names accepted by get and delete.\n\n" + fleetKindsHelp, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		for _, r := range fleet.SortedResources() {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), r)
		}
		return nil
	}})
	var getOut string
	getCmd := &cobra.Command{Use: "get RESOURCE", Short: "List fleet objects of one kind as JSON", Long: "List fleet objects of one kind as JSON (compact; -o json indents it, -o yaml prints YAML).\n\n" + fleetKindsHelp, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := checkListOutput(getOut); err != nil {
			return err
		}
		r, err := fleet.ResourceForKind(args[0])
		if err != nil {
			return err
		}
		client, err := newKubeClient()
		if err != nil {
			return err
		}
		items, err := client.ListFleet(cmd.Context(), opts.Namespace, r)
		if err != nil {
			return err
		}
		if done, err := writeList(cmd.OutOrStdout(), items, getOut); done || err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(items)
	}}
	getCmd.Flags().StringVarP(&getOut, "output", "o", "", "output format: json (indented) or yaml (default: compact JSON)")
	cmd.AddCommand(getCmd)
	var createDry bool
	create := &cobra.Command{Use: "create FILE.json", Short: "Create a fleet object from a JSON file", Long: "Create a fleet object from a JSON file; its \"kind\" must be one of the fleet kinds.\nMachineActionApproval cannot be created this way: use approve-action.\n\n" + fleetKindsHelp, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		b, err := os.ReadFile(args[0])
		if err != nil {
			return err
		}
		var o model.FleetResource
		if err := json.Unmarshal(b, &o); err != nil {
			return err
		}
		o.Metadata.Namespace = opts.Namespace
		o.APIVersion = model.FleetAPIVersion
		if err := fleet.Validate(o); err != nil {
			return err
		}
		if o.Kind == "MachineActionApproval" {
			return fmt.Errorf("use approve-action for authenticated approval")
		}
		r, err := fleet.ResourceForKind(o.Kind)
		if err != nil {
			return err
		}
		client, err := newKubeClient()
		if err != nil {
			return err
		}
		out, err := client.CreateFleet(withDryRun(cmd.Context(), createDry), opts.Namespace, r, o)
		if err != nil {
			return err
		}
		if createDry {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "dry run: admission accepted it, nothing was stored")
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
	}}
	create.Flags().BoolVar(&createDry, "dry-run", false, "send the object with dryRun=All: validation and admission run, nothing is stored")
	cmd.AddCommand(create)
	var delYes, delDry bool
	del := &cobra.Command{Use: "delete RESOURCE NAME", Short: "Delete a fleet object (asks first; --yes in scripts)", Long: "Delete a fleet object. It asks for confirmation; without a terminal pass --yes.\n--dry-run sends the delete with dryRun=All and stores nothing.\n\n" + fleetKindsHelp, Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		r, err := fleet.ResourceForKind(args[0])
		if err != nil {
			return err
		}
		if !delDry {
			if err := confirmAction(delYes, fmt.Sprintf("delete %s/%s in namespace %s", r, args[1], opts.Namespace)); err != nil {
				return err
			}
		}
		client, err := newKubeClient()
		if err != nil {
			return err
		}
		ctx := withDryRun(cmd.Context(), delDry)
		if err := client.DeleteFleet(ctx, opts.Namespace, r, args[1]); err != nil {
			return err
		}
		doneMsg(ctx, r+"/"+args[1], "deleted")
		return nil
	}}
	del.Flags().BoolVarP(&delYes, "yes", "y", false, "do not ask for confirmation (required when stdin is not a terminal)")
	del.Flags().BoolVar(&delDry, "dry-run", false, "send the delete with dryRun=All: admission runs, nothing is deleted")
	cmd.AddCommand(del)
	cmd.AddCommand(&cobra.Command{Use: "approve-action REQUEST.json", Short: "Approve an exact MCP action using your Kubernetes identity", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		b, err := os.ReadFile(args[0])
		if err != nil {
			return err
		}
		var spec fleet.ApprovalSpec
		if err := json.Unmarshal(b, &spec); err != nil {
			return err
		}
		client, err := newKubeClient()
		if err != nil {
			return err
		}
		spec.Approver, err = client.AuthenticatedUsername(cmd.Context())
		if err != nil {
			return err
		}
		spec.ExpiresAt = time.Now().Add(5 * time.Minute).UTC()
		payload, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		obj := model.FleetResource{TypeMeta: model.TypeMeta{APIVersion: model.FleetAPIVersion, Kind: "MachineActionApproval"}, Metadata: model.ObjectMeta{Name: fleet.ApprovalName(spec), Namespace: opts.Namespace}, Spec: payload}
		if err := fleet.Validate(obj); err != nil {
			return err
		}
		out, err := client.CreateFleet(cmd.Context(), opts.Namespace, "machineactionapprovals", obj)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
	}})
	var relYes, relDry bool
	rel := &cobra.Command{Use: "release-address NETWORK CLAIM-UID", Short: "Release an IP allocation held by a MachineNetworkClaim UID (asks first; --yes in scripts)", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		if !relDry {
			if err := confirmAction(relYes, fmt.Sprintf("release the address held by claim %s on network %s (a Machine still using it may collide with the next holder)", args[1], args[0])); err != nil {
				return err
			}
		}
		client, err := newKubeClient()
		if err != nil {
			return err
		}
		ctx := withDryRun(cmd.Context(), relDry)
		e := fleet.Engine{Kube: client}
		if err := e.ReleaseAddress(ctx, opts.Namespace, args[0], args[1]); err != nil {
			return err
		}
		doneMsg(ctx, "address of claim "+args[1]+" on network "+args[0], "released")
		return nil
	}}
	rel.Flags().BoolVarP(&relYes, "yes", "y", false, "do not ask for confirmation (required when stdin is not a terminal)")
	rel.Flags().BoolVar(&relDry, "dry-run", false, "send the change with dryRun=All: nothing is released")
	cmd.AddCommand(rel)
	return cmd
}
