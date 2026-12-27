// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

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
	for i, ns := range namespaces {
		var buf bytes.Buffer
		table(&buf, ns)
		for j, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
			switch {
			case j == 0 && i == 0:
				_, _ = fmt.Fprintf(w, "NAMESPACE\t%s\n", line)
			case j > 0:
				_, _ = fmt.Fprintf(w, "%s\t%s\n", ns, line)
			}
		}
	}
	return nil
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
