// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"flag"
	"fmt"
	"strings"
)

// parseFlags parses a verb's flags and refuses anything left over.
func parseFlags(fs *flag.FlagSet, args []string) {
	if err := parseAllFlags(fs, args); err != nil {
		fatal(err)
	}
}

// parseAllFlags parses args, which must consist of flags only. flag.Parse
// stops at the first non-flag argument, so without this check every later
// flag (--dry-run included) would be dropped without a word.
func parseAllFlags(fs *flag.FlagSet, args []string) error {
	// The root -n/--namespace is forwarded to every legacy verb. Cluster-wide
	// verbs (evacuate, top) define no namespace flag; accept and ignore it
	// instead of failing with "flag provided but not defined".
	if fs.Lookup("namespace") == nil {
		fs.String("namespace", "", "accepted for consistency; this command is not namespaced")
	}
	if err := fs.Parse(joinBoolValues(fs, args)); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%s: unexpected argument %q (any flags after it would be ignored)", fs.Name(), fs.Arg(0))
	}
	return nil
}

// joinBoolValues rewrites "--flag true|false" to "--flag=true|false" for
// boolean flags. The flag package reads the two-word form as "--flag" (true)
// followed by a positional argument, so "--suspend false" would suspend.
func joinBoolValues(fs *flag.FlagSet, args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		out = append(out, a)
		if a == "--" || !strings.HasPrefix(a, "-") || strings.Contains(a, "=") || i+1 >= len(args) {
			continue
		}
		f := fs.Lookup(strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-"))
		if f == nil {
			continue
		}
		next := args[i+1]
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			if next == "true" || next == "false" {
				out[len(out)-1] = a + "=" + next
				i++
			}
			continue
		}
		out = append(out, next) // this flag's value, whatever it looks like
		i++
	}
	return out
}
