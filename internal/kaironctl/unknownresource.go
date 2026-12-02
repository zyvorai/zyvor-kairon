// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"fmt"
	"strings"
)

// knownKinds are the canonical resource names the verbs accept (plural and
// short forms are aliases of these).
var knownKinds = []string{
	"agentsession", "backup", "backuppolicy", "backuprestore", "budget",
	"clusterinstancetype", "clusterpreference", "export", "instancetype",
	"machine", "machineclaim", "machinepool", "machineset", "migration",
	"migrationpolicy", "networkpolicy", "node", "preference", "quota",
	"restore", "securitygroup", "snapshot", "snapshotschedule", "virtualnetwork",
}

// unknownResource is the error for a RESOURCE argument no verb recognises. It
// names the likeliest intended kind and where to list the rest, instead of
// leaving the operator to guess the spelling.
func unknownResource(kind string) error {
	msg := fmt.Sprintf("unknown resource %q", kind)
	if s := suggestKind(kind); s != "" {
		msg += fmt.Sprintf(" (did you mean %q?)", s)
	}
	return fmt.Errorf("%s; run `kaironctl explain` to list resource kinds", msg)
}

func suggestKind(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		return ""
	}
	k = strings.TrimSuffix(k, "s") // plural forms
	best, bestD := "", 3
	for _, c := range knownKinds { // knownKinds is sorted, so ties resolve alphabetically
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
