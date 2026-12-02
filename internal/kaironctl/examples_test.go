// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"strings"
	"testing"
)

// Commands that read-only report on a machine or the release must carry an
// Example: block whose lines name the command, so --help is self-explanatory.
func TestReportingCommandsHaveExamples(t *testing.T) {
	root := NewRootCmd(&Options{})
	for _, path := range [][]string{{"guest", "osinfo"}, {"guest", "fslist"}, {"guest", "userlist"}, {"history"}} {
		c, _, err := root.Find(path)
		if err != nil || c == nil || c.Name() != path[len(path)-1] {
			t.Fatalf("command %v not found: %v", path, err)
		}
		if !strings.Contains(c.Example, "kaironctl "+strings.Join(path, " ")) {
			t.Errorf("%v: Example missing or does not show the command: %q", path, c.Example)
		}
	}
}
