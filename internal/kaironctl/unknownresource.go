// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"fmt"
	"sort"
	"strings"
)

// knownKinds are the canonical resource names `get` accepts (plural and short
// forms are aliases of these). Sorted, so ties resolve alphabetically.
var knownKinds = sortedKinds(append(rawKindNames(), []string{
	"acceleratorprofile", "agentsession", "backup", "backuppolicy", "backuprestore",
	"budget", "clusterinstancetype", "clusterpreference", "export", "instancetype",
	"machine", "machineclaim", "machinepool", "machineset", "macnetwork", "migration",
	"migrationpolicy", "networkpolicy", "node", "nodetopology", "preference",
	"protectionplan", "quota", "restore", "securitygroup", "snapshot",
	"snapshotschedule", "virtualnetwork",
}...))

func sortedKinds(k []string) []string { sort.Strings(k); return k }

// readOnlyKinds can be read but not deleted, so `delete` never suggests them.
var readOnlyKinds = func() map[string]bool {
	m := map[string]bool{
		"acceleratorprofile": true, "macnetwork": true, "node": true,
		"nodetopology": true, "protectionplan": true,
	}
	for _, k := range rawKinds {
		if !rawKindDeletable(k) {
			m[k.name] = true
		}
	}
	return m
}()

// unknownResource is the error for a RESOURCE argument `get` or `describe`
// does not recognise. It names the likeliest intended kind and where to list
// the rest, instead of leaving the operator to guess the spelling.
func unknownResource(kind string) error {
	return resourceError(kind, nil)
}

// undeletableResource is the same error for `delete`.
func undeletableResource(kind string) error {
	return resourceError(kind, readOnlyKinds)
}

func resourceError(kind string, exclude map[string]bool) error {
	msg := fmt.Sprintf("unknown resource %q", kind)
	suggestion := ""
	if c := canonicalName(kind); c != "" {
		// A real resource: say what this verb wants instead of guessing a typo.
		switch {
		case exclude[c]:
			return fmt.Errorf("%s: %s can be read with `kaironctl get %s` but not deleted", msg, c, c)
		case c == strings.ToLower(kind):
			return fmt.Errorf("%s for this command; read it with `kaironctl get %s`", msg, c)
		}
		suggestion = c
	} else {
		suggestion = suggestKind(kind, exclude)
	}
	if suggestion != "" {
		msg += fmt.Sprintf(" (did you mean %q?)", suggestion)
	}
	return fmt.Errorf("%s; run `kaironctl explain` to list resource kinds", msg)
}

// normalizeKind lets every verb take the names the CLI itself prints. `kaironctl snapshot` says
// "machinesnapshot/x created", but get, describe and delete listed only the plural
// "machinesnapshots"; the singular CRD kind ("machinesnapshot", "machinebackup") was rejected.
func normalizeKind(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	if strings.HasPrefix(k, "machine") {
		if c := canonicalName(k); c != "" {
			return c
		}
	}
	return k
}

// canonicalName is the entry of knownKinds naming the same resource as kind,
// which may be a spelling (a singular CRD name) that some verbs do not take.
func canonicalName(kind string) string {
	plural, _, ok := resourcePlural(kind)
	if !ok {
		return ""
	}
	for _, c := range knownKinds {
		if p, _, _ := resourcePlural(c); p == plural {
			return c
		}
	}
	return ""
}

func suggestKind(kind string, exclude map[string]bool) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		return ""
	}
	k = strings.TrimSuffix(k, "s") // plural forms
	best, bestD := "", 3
	for _, c := range knownKinds {
		if exclude[c] {
			continue
		}
		if d := editDistance(k, c); d < bestD {
			best, bestD = c, d
		}
	}
	return best
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
