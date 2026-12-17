// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// --help must never print the value of an environment variable that holds a
// secret as the flag's "default".
func TestHelpDoesNotPrintSecretEnvironmentDefaults(t *testing.T) {
	if os.Getenv("KAIRON_HELP_HELPER") == "1" {
		os.Args = []string{"kairon-node", "-h"}
		main()
		return
	}
	const secret = "help-leak-canary-not-real"
	cmd := exec.Command(os.Args[0], "-test.run=TestHelpDoesNotPrintSecretEnvironmentDefaults")
	cmd.Env = append(os.Environ(), "KAIRON_HELP_HELPER=1",
		"KAIRON_NODE_CONSOLE_TOKEN="+secret, "KAIRON_FLUXVM_TOKEN="+secret, "FLUXVM_TOKEN="+secret)
	out, _ := cmd.CombinedOutput() // -h exits non-zero in some Go versions; the text is what matters
	text := string(out)
	if !strings.Contains(text, "-fluxvm-token-file") || !strings.Contains(text, "-console-token") {
		t.Fatalf("help did not render:\n%s", text)
	}
	if strings.Contains(text, secret) {
		t.Fatalf("--help leaked a secret from the environment:\n%s", text)
	}
	if strings.Contains(text, "-fluxvm-token ") || strings.Contains(text, "-fluxvm-token\n") {
		t.Fatal("the token must not be accepted as a flag value")
	}
}
