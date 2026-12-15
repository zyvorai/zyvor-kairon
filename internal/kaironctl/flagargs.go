// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"flag"
	"fmt"
	"io"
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
	// Report errors ourselves: ExitOnError would print flag's own message and
	// usage and exit 2 before the caller could rephrase it.
	fs.Init(fs.Name(), flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(joinBoolValues(fs, args)); err != nil {
		return unknownFlagError(fs.Name(), err)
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

// unknownFlagError rewrites the standard library's and cobra's unknown-flag
// errors into `unknown flag "--x" for VERB`; any other error is returned as is.
func unknownFlagError(verb string, err error) error {
	msg := err.Error()
	name := ""
	switch {
	case strings.HasPrefix(msg, "flag provided but not defined: -"):
		name = strings.TrimPrefix(msg, "flag provided but not defined: -")
	case strings.HasPrefix(msg, "unknown flag: --"):
		name = strings.TrimPrefix(msg, "unknown flag: --")
	case strings.HasPrefix(msg, "unknown shorthand flag: "):
		if i := strings.Index(msg, " in -"); i >= 0 {
			name = strings.TrimPrefix(msg[i+len(" in -"):], "-")
		}
	default:
		return err
	}
	name, _, _ = strings.Cut(name, "=")
	dashes := "--"
	if len(name) == 1 {
		dashes = "-"
	}
	return fmt.Errorf("unknown flag %q for %s", dashes+name, verb)
}

// rejectUnknownFlags checks the arguments of a hand-parsed verb: any flag not
// in known (names without dashes; -n/--namespace always is) is an error, so a
// typo is not taken for a Machine name. Arguments after "--" are not checked.
func rejectUnknownFlags(verb string, args []string, known ...string) error {
	ok := map[string]bool{"n": true, "namespace": true}
	for _, k := range known {
		ok[k] = true
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return nil
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		name, _, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !ok[name] {
			dashes := "--"
			if len(name) == 1 {
				dashes = "-"
			}
			return fmt.Errorf("unknown flag %q for %s", dashes+name, verb)
		}
		if (name == "n" || name == "namespace") && !hasValue {
			i++ // its value
		}
	}
	return nil
}
