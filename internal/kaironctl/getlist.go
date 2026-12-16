// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"flag"
	"io"
	"os"
	"strings"
)

// runGetList is the shared body of `get|list [NAME] [-o json|yaml]` for the
// legacy verbs that print one object or all objects in the namespace.
func runGetList[T any](fs *flag.FlagSet, rest []string, get func(name string) (T, error), list func() ([]T, error), printTable func(io.Writer, []T)) {
	name := ""
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		name, rest = rest[0], rest[1:]
	}
	output := outputFlag(fs)
	parseFlags(fs, rest)
	if err := checkListOutput(*output); err != nil {
		fatal(err)
	}
	var items []T
	if name != "" {
		p, err := get(name)
		if err != nil {
			fatal(err)
		}
		items = []T{p}
	} else {
		l, err := list()
		if err != nil {
			fatal(err)
		}
		items = l
	}
	if items == nil {
		items = []T{}
	}
	if done, err := writeList(os.Stdout, map[string]any{"apiVersion": "v1", "kind": "List", "items": items}, *output); done || err != nil {
		if err != nil {
			fatal(err)
		}
		return
	}
	printTable(os.Stdout, items)
}
