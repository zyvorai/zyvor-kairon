// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/zyvorai/kairon/internal/kube"
)

type eventsOpts struct {
	Namespace string
	All       bool
	Warnings  bool
	Watch     bool
	Output    string
	Interval  time.Duration
	Limit     int
	Name      string // only events whose involved object has this name
}

func newEventsCmd(opts *Options) *cobra.Command {
	o := &eventsOpts{Interval: 2 * time.Second}
	cmd := &cobra.Command{
		Use:   "events [NAME]",
		Short: "Show Kubernetes events (current namespace; -n NS or -A to change)",
		Long: `List core/v1 events, oldest first, from the namespace selected by -n (default
"default", where Machines usually live). Use -n kairon-system for the controller's
own events, -A for every namespace, --warnings to hide Normal events and -w to keep
printing new events as they arrive.

NAME (optional) keeps only events about the object with that name, for example a Machine,
MachineMigration or MachineSnapshot. Without it every event in the namespace is shown.`,
		Example: `  $ kaironctl events web-1
  $ kaironctl events --warnings
  $ kaironctl events -n default -w
  $ kaironctl events -A -o json
  $ kaironctl events --limit 20`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.Namespace = opts.Namespace
			o.Name = ""
			if len(args) == 1 {
				o.Name = args[0]
			}
			if o.Limit < 0 {
				return fmt.Errorf("--limit must be 0 or greater, got %d", o.Limit)
			}
			kc, err := newKubeClient()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			return runEvents(ctx, kc, cmd.OutOrStdout(), o)
		},
	}
	cmd.Flags().BoolVarP(&o.All, "all-namespaces", "A", false, "events from every namespace")
	cmd.Flags().BoolVar(&o.Warnings, "warnings", false, "only Warning events")
	cmd.Flags().BoolVarP(&o.Watch, "watch", "w", false, "keep printing new events")
	cmd.Flags().IntVar(&o.Limit, "limit", 0, "show only the newest N events (0 = all)")
	cmd.Flags().StringVarP(&o.Output, "output", "o", "", "output format: json|yaml (default: table)")
	return cmd
}

func eventKey(e eventSummary) string {
	return fmt.Sprintf("%s|%s|%s|%s|%d|%d", e.Namespace, e.Object, e.Reason, e.Message, e.Count, e.Last.UnixNano())
}

func runEvents(ctx context.Context, kc *kube.Client, out io.Writer, o *eventsOpts) error {
	ns := o.Namespace
	if o.All {
		ns = ""
	}
	seen := map[string]bool{}
	first := true
	for {
		evs, err := listNamespaceEvents(ctx, kc, ns)
		if err != nil {
			return err
		}
		evs = filterEventsByName(evs, o.Name)
		if o.Warnings {
			warn := evs[:0:0]
			for _, e := range evs {
				if e.Type == "Warning" {
					warn = append(warn, e)
				}
			}
			evs = warn
		}
		evs = lastEvents(evs, o.Limit)
		fresh := []eventSummary{}
		for _, e := range evs {
			k := eventKey(e)
			if seen[k] {
				continue
			}
			seen[k] = true
			fresh = append(fresh, e)
		}
		if o.Output != "" {
			if !o.Watch {
				return writeStructured(out, fresh, o.Output)
			}
			for _, e := range fresh {
				if err := writeStructured(out, e, o.Output); err != nil {
					return err
				}
			}
		} else {
			writeEvents(out, fresh, o.All || o.Namespace == "", first)
			if first && len(fresh) == 0 && o.Name != "" {
				_, _ = fmt.Fprintf(out, "No events about %q in namespace %q (names are matched exactly; `kaironctl events` lists them all).\n", o.Name, ns)
			} else if first && len(fresh) == 0 && !o.All {
				_, _ = fmt.Fprintf(out, "No events in namespace %q (set with -n <namespace>; -A for every namespace; controller events are in kairon-system).\n", ns)
			}
		}
		first = false
		if !o.Watch {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(o.Interval):
		}
	}
}

// filterEventsByName keeps the events whose involved object is called name; "" keeps all.
func filterEventsByName(evs []eventSummary, name string) []eventSummary {
	if name == "" {
		return evs
	}
	out := evs[:0:0]
	for _, e := range evs {
		if strings.HasSuffix(e.Object, "/"+name) {
			out = append(out, e)
		}
	}
	return out
}

// lastEvents keeps the newest n of evs (oldest first, as listed); n <= 0 keeps all.
func lastEvents(evs []eventSummary, n int) []eventSummary {
	if n > 0 && len(evs) > n {
		return evs[len(evs)-n:]
	}
	return evs
}

func writeEvents(w io.Writer, evs []eventSummary, withNS, header bool) {
	if len(evs) == 0 && !header {
		return
	}
	tw := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
	if header {
		if withNS {
			_, _ = fmt.Fprintln(tw, "LAST SEEN\tNAMESPACE\tTYPE\tREASON\tOBJECT\tMESSAGE")
		} else {
			_, _ = fmt.Fprintln(tw, "LAST SEEN\tTYPE\tREASON\tOBJECT\tMESSAGE")
		}
	}
	for _, e := range evs {
		ts := "-"
		if !e.Last.IsZero() {
			ts = e.Last.Local().Format("15:04:05")
		}
		if withNS {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", ts, e.Namespace, e.Type, e.Reason, e.Object, e.Message)
		} else {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", ts, e.Type, e.Reason, e.Object, e.Message)
		}
	}
	_ = tw.Flush()
}
