// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/objectgraph"
)

// The relations live in internal/objectgraph, shared with the blast radius
// preview.
type (
	graphNode      = objectgraph.Node
	machineRelated = objectgraph.Related
)

var buildObjectGraph = objectgraph.Build

func writeGraphTree(w io.Writer, root graphNode) {
	_, _ = fmt.Fprintln(w, root.Label())
	for i, c := range root.Children {
		branch := "├── "
		if i == len(root.Children)-1 {
			branch = "└── "
		}
		_, _ = fmt.Fprintf(w, "%s%s  [%s]\n", branch, c.Label(), c.Relation)
	}
}

func dotQuote(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}

func writeGraphDot(w io.Writer, root graphNode) {
	_, _ = fmt.Fprintln(w, "digraph objectgraph {")
	_, _ = fmt.Fprintln(w, "  rankdir=LR;")
	_, _ = fmt.Fprintln(w, "  node [shape=box];")
	id := func(n graphNode) string { return dotQuote(n.Kind + "/" + n.Namespace + "/" + n.Name) }
	_, _ = fmt.Fprintf(w, "  %s [label=%s, style=bold];\n", id(root), dotQuote(root.Label()))
	for _, c := range root.Children {
		_, _ = fmt.Fprintf(w, "  %s [label=%s];\n", id(c), dotQuote(c.Label()))
		_, _ = fmt.Fprintf(w, "  %s -> %s [label=%s];\n", id(root), id(c), dotQuote(c.Relation))
	}
	_, _ = fmt.Fprintln(w, "}")
}

func writeObjectGraph(w io.Writer, root graphNode, format string) error {
	switch format {
	case "", "tree":
		writeGraphTree(w, root)
	case "dot":
		writeGraphDot(w, root)
	case "json":
		b, err := json.MarshalIndent(root, "", "  ")
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(w, string(b))
	case "yaml":
		b, err := yaml.Marshal(root)
		if err != nil {
			return err
		}
		_, _ = w.Write(b)
	default:
		return fmt.Errorf("unknown --output %q (tree|json|yaml|dot)", format)
	}
	return nil
}

// collectRelated lists every related kind; a list the caller may not read
// is reported and skipped so the graph still shows what is visible.
func collectRelated(ctx context.Context, kc *kube.Client, ns string) (machineRelated, []string) {
	var rel machineRelated
	var warns []string
	note := func(kind string, err error) {
		if err != nil {
			warns = append(warns, fmt.Sprintf("%s: %v", kind, err))
		}
	}
	var err error
	rel.Claims, err = kc.ListMachineClaimsNamespace(ctx, ns)
	note("machineclaims", err)
	rel.Snapshots, err = kc.ListMachineSnapshotsNamespace(ctx, ns)
	note("machinesnapshots", err)
	rel.Backups, err = kc.ListMachineBackupsNamespace(ctx, ns)
	note("machinebackups", err)
	rel.Exports, err = kc.ListMachineExportsNamespace(ctx, ns)
	note("machineexports", err)
	rel.Migrations, err = kc.ListMachineMigrationsNamespace(ctx, ns)
	note("machinemigrations", err)
	rel.NetPolicies, err = kc.ListMachineNetworkPoliciesNamespace(ctx, ns)
	note("machinenetworkpolicies", err)
	rel.Budgets, err = kc.ListMachineDisruptionBudgetsNamespace(ctx, ns)
	note("machinedisruptionbudgets", err)
	rel.Services, err = kc.ListExposedServices(ctx)
	note("services", err)
	return rel, warns
}

func newObjectGraphCmd(opts *Options) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "objectgraph MACHINE",
		Short: "Show the objects a Machine references or is referenced by",
		Long: `List every Kubernetes object tied to a Machine -- node, owning MachineSet,
pool and claim, instance type and preference, PVCs, device claims,
snapshots, backups, exports, migrations, network policies, disruption
budgets and exposed Services -- like virtctl objectgraph. Use -o dot and
pipe into Graphviz for a picture.`,
		Example: `  $ kaironctl objectgraph web-1
  $ kaironctl objectgraph web-1 -o json
  $ kaironctl objectgraph web-1 -o dot | dot -Tsvg > web-1.svg`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeMachineNames(&opts.Namespace),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := writeObjectGraph(io.Discard, graphNode{}, output); err != nil {
				return err
			}
			kc, err := newKubeClient()
			if err != nil {
				return err
			}
			m, err := kc.GetMachine(cmd.Context(), opts.Namespace, args[0])
			if err != nil {
				return err
			}
			rel, warns := collectRelated(cmd.Context(), kc, opts.Namespace)
			for _, w := range warns {
				_, _ = fmt.Fprintf(os.Stderr, "warning: skipped %s\n", w)
			}
			return writeObjectGraph(cmd.OutOrStdout(), buildObjectGraph(m, rel), output)
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "tree", "output format: tree|json|yaml|dot")
	return cmd
}
