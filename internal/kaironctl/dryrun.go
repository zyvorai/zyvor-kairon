// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/zyvorai/kairon/internal/kube"
)

// dryRunNote is appended to the confirmation of a mutation that was sent with
// dryRun=All.
const dryRunNote = "(server dry run: admission accepted it, nothing changed)"

// stripDryRun removes --dry-run, --dry-run=true|false|server from the
// arguments of a verb whose flag sets are defined per sub-kind (edit), so one
// parse covers them all. A bad value is an error.
func stripDryRun(args []string) (dryRun bool, rest []string, err error) {
	rest = make([]string, 0, len(args))
	for _, a := range args {
		switch {
		case a == "--dry-run" || a == "--dry-run=true" || a == "--dry-run=server":
			dryRun = true
		case a == "--dry-run=false":
			dryRun = false
		case strings.HasPrefix(a, "--dry-run="):
			return false, nil, fmt.Errorf("bad value for --dry-run: %q (want true, false or server)", strings.TrimPrefix(a, "--dry-run="))
		default:
			rest = append(rest, a)
		}
	}
	return dryRun, rest, nil
}

// withDryRun returns ctx marked for dryRun=All when dryRun is set.
func withDryRun(ctx context.Context, dryRun bool) context.Context {
	if dryRun {
		return kube.WithDryRun(ctx)
	}
	return ctx
}

// doneMsg prints "<what> <past>" or, under a dry-run context, "<what> would
// be <past> <dryRunNote>".
func doneMsg(ctx context.Context, what, past string) {
	if kube.IsDryRun(ctx) {
		okf("%s would be %s %s", what, past, dryRunNote)
		return
	}
	okf("%s %s", what, past)
}

// checkListOutput validates -o for a list verb: "" (table), json or yaml.
func checkListOutput(format string) error {
	switch format {
	case "", "table", "json", "yaml":
		return nil
	}
	return fmt.Errorf("unknown output %q (want json or yaml; default is a table)", format)
}

// writeList writes v as json or yaml; it reports false for the table format so
// the caller prints its own table.
func writeList(w io.Writer, v any, format string) (bool, error) {
	if format == "" || format == "table" {
		return false, nil
	}
	return true, writeStructured(w, v, format)
}

// outputFlag registers -o/--output on a legacy flag set. The value is checked
// with checkListOutput; "" keeps the default table.
func outputFlag(fs *flag.FlagSet) *string {
	v := fs.String("output", "", "json or yaml (default: table)")
	fs.StringVar(v, "o", "", "output (shorthand)")
	return v
}
