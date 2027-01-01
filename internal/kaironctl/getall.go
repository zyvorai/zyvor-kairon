// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zyvorai/kairon/internal/kube"
)

// stripAllNamespaces removes -A / --all-namespaces from args.
func stripAllNamespaces(args []string) ([]string, bool) {
	rest := make([]string, 0, len(args))
	all := false
	for _, a := range args {
		switch a {
		case "-A", "--all-namespaces", "--all-namespaces=true":
			all = true
		case "--all-namespaces=false":
		default:
			rest = append(rest, a)
		}
	}
	return rest, all
}

// clusterListPath is the path listing a kind in every namespace; namespaced
// is false for cluster-scoped kinds, which -A leaves as they are.
func clusterListPath(resource string) (path string, namespaced bool, err error) {
	plural, core, ok := resourcePlural(resource)
	if !ok {
		return "", false, unknownResource(resource)
	}
	if core {
		return listPath(plural, core, ""), false, nil
	}
	if k, ok := rawKindByPlural(plural); ok {
		return fmt.Sprintf("/apis/%s/%s/%s", k.group, k.version, k.plural), !k.cluster, nil
	}
	namespaced = strings.Contains(listPath(plural, core, "x"), "/namespaces/")
	return fmt.Sprintf("/apis/%s/v1/%s", crdGroup, plural), namespaced, nil
}

// getAllNamespaces writes the table of `get -A`: the per-namespace table of
// every namespace that holds the kind, under one header with a NAMESPACE column.
func getAllNamespaces(ctx context.Context, kc *kube.Client, w io.Writer, resource string, selector map[string]string, table func(io.Writer, string)) error {
	path, namespaced, err := clusterListPath(resource)
	if err != nil {
		return err
	}
	if !namespaced {
		table(w, "default")
		return nil
	}
	raw, err := kubeGetObject(ctx, kc, path+labelSelectorQuery(selector))
	if err != nil {
		return err
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Namespace string `json:"namespace"`
			} `json:"metadata"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	var namespaces []string
	for _, it := range list.Items {
		namespaces = append(namespaces, it.Metadata.Namespace)
	}
	slices.Sort(namespaces)
	namespaces = slices.Compact(namespaces)
	if len(namespaces) == 0 {
		namespaces = []string{"default"} // for the header alone
	}
	var rows [][]string
	for i, ns := range namespaces {
		var buf bytes.Buffer
		table(&buf, ns)
		for j, cells := range tableCells(buf.String()) {
			switch {
			case j == 0 && i == 0:
				rows = append(rows, append([]string{"NAMESPACE"}, cells...))
			case j > 0:
				rows = append(rows, append([]string{ns}, cells...))
			}
		}
	}
	writeAligned(w, rows)
	return nil
}

var (
	headerColumn = regexp.MustCompile(`\S+(?: \S+)*`)
	ansiEscape   = regexp.MustCompile("\x1b\\[[0-9;]*m")
)

// tableCells splits one namespace's table into cells. A table is either
// tab-separated or already space-aligned by a tabwriter; then every column
// starts where its header does.
func tableCells(table string) [][]string {
	lines := strings.Split(strings.TrimSuffix(table, "\n"), "\n")
	var rows [][]string
	if strings.Contains(lines[0], "\t") {
		for _, line := range lines {
			rows = append(rows, strings.Split(line, "\t"))
		}
		return rows
	}
	var starts []int
	for _, m := range headerColumn.FindAllStringIndex(lines[0], -1) {
		starts = append(starts, utf8.RuneCountInString(lines[0][:m[0]]))
	}
	for _, line := range lines {
		r := []rune(line)
		cells := make([]string, len(starts))
		for i, from := range starts {
			to := len(r)
			if i+1 < len(starts) {
				to = min(starts[i+1], len(r))
			}
			if from < to {
				cells[i] = strings.TrimRight(string(r[from:to]), " ")
			}
		}
		rows = append(rows, cells)
	}
	return rows
}

// writeAligned pads every column to its widest cell across all rows. Color
// escapes take no width.
func writeAligned(w io.Writer, rows [][]string) {
	width := func(s string) int { return utf8.RuneCountInString(ansiEscape.ReplaceAllString(s, "")) }
	var widths []int
	for _, row := range rows {
		for i, c := range row {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], width(c))
		}
	}
	for _, row := range rows {
		var line strings.Builder
		for i, c := range row {
			line.WriteString(c)
			if i+1 < len(row) {
				line.WriteString(strings.Repeat(" ", widths[i]-width(c)+2))
			}
		}
		_, _ = fmt.Fprintln(w, strings.TrimRight(line.String(), " "))
	}
}

// getStructuredAllNamespaces is `get -A -o json|yaml|name`.
func getStructuredAllNamespaces(ctx context.Context, kc *kube.Client, w io.Writer, resource string, selector map[string]string, format string) error {
	path, namespaced, err := clusterListPath(resource)
	if err != nil {
		return err
	}
	if !namespaced || format == "name" {
		if namespaced {
			return fmt.Errorf("get: -o name does not say which namespace each object is in; use -o json or -n NAMESPACE")
		}
		return getStructured(ctx, kc, w, resource, "default", selector, format)
	}
	raw, err := kubeGetObject(ctx, kc, path+labelSelectorQuery(selector))
	if err != nil {
		return err
	}
	return printRawStructured(w, raw, format)
}
