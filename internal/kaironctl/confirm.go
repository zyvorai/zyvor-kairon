// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// Replaced in tests.
var (
	confirmIn    io.Reader = os.Stdin
	confirmOut   io.Writer = os.Stderr
	confirmIsTTY           = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
)

// confirmAction asks the operator to confirm a destructive action, described
// by what ("delete machine/web-1"). yes (--yes) skips the question. Without a
// terminal on stdin it refuses instead of waiting for input that never comes,
// so a script must say --yes explicitly.
func confirmAction(yes bool, what string) error {
	if yes {
		return nil
	}
	if !confirmIsTTY() {
		return fmt.Errorf("refusing to %s: stdin is not a terminal, so it cannot be confirmed; pass --yes to proceed (or --dry-run to preview)", what)
	}
	_, _ = fmt.Fprintf(confirmOut, "%s? [y/N] ", what)
	line, _ := bufio.NewReader(confirmIn).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	}
	return fmt.Errorf("aborted: did not %s", what)
}

// yesFlag registers --yes and -y on a flag.FlagSet.
func yesFlag(fs *flag.FlagSet) *bool {
	y := fs.Bool("yes", false, "do not ask for confirmation (required when stdin is not a terminal)")
	fs.BoolVar(y, "y", false, "shorthand for --yes")
	return y
}

// stripBoolFlag removes --name, -n-style short forms and --name=true|false
// from args and returns the value (last one wins). Used by verbs whose
// positionals are free-form and parsed by hand.
func stripBoolFlag(args []string, names ...string) (val bool, rest []string) {
	rest = make([]string, 0, len(args))
	for _, a := range args {
		matched := false
		for _, n := range names {
			switch a {
			case n:
				val, matched = true, true
			case n + "=true":
				val, matched = true, true
			case n + "=false":
				val, matched = false, true
			}
			if matched {
				break
			}
		}
		if !matched {
			rest = append(rest, a)
		}
	}
	return val, rest
}

// guardFlags adds --yes and --dry-run to a cobra command that calls a
// kairon-ui route with no server-side dry-run.
func guardFlags(c *cobra.Command, yes, dry *bool) {
	c.Flags().BoolVarP(yes, "yes", "y", false, "do not ask for confirmation (required when stdin is not a terminal)")
	c.Flags().BoolVar(dry, "dry-run", false, "print what would be done and change nothing (no server-side check)")
}
