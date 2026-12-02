// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// auditJSON follows guestkit's `image-audit -o json` (guestkit.offline-audit/1).
const auditJSON = `{
  "schema": "guestkit.offline-audit/1",
  "image": "disk.qcow2",
  "checks_run": 9,
  "findings": [
    {"id": "SSH-001", "category": "hardening", "severity": "high", "confidence": "confirmed", "title": "Root login permitted", "detail": "PermitRootLogin yes", "location": "/etc/ssh/sshd_config:12", "remediation": "set PermitRootLogin no"},
    {"id": "IDENT-001", "category": "identity", "severity": "medium", "confidence": "likely", "title": "Baked-in SSH host keys", "detail": "", "location": "/etc/ssh/ssh_host_ed25519_key", "remediation": "delete host keys"},
    {"id": "BOOT-900", "category": "boot", "severity": "info", "confidence": "confirmed", "title": "Note", "detail": "", "remediation": ""}
  ],
  "notes": [],
  "counts": {"critical": 0, "high": 1, "medium": 1, "low": 0, "info": 1},
  "waived": [{"id": "IDENT-003", "reason": "lab"}]
}`

func auditTestImage(t *testing.T) string {
	t.Helper()
	img := filepath.Join(t.TempDir(), "disk.qcow2")
	if err := os.WriteFile(img, []byte("qcow"), 0o644); err != nil {
		t.Fatal(err)
	}
	return img
}

func auditTestEnv(run func(context.Context, string, guestkitAuditArgs) ([]byte, error)) importPreflightEnv {
	return importPreflightEnv{
		lookPath:  func(string) (string, error) { return "/usr/bin/guestkit", nil },
		runDoctor: func(context.Context, string, string) ([]byte, error) { return []byte(doctorJSON), nil },
		runAudit:  run,
	}
}

func TestParseImportPreflightAuditFlags(t *testing.T) {
	opts, err := parseImportPreflightArgs([]string{"d.qcow2", "--audit-scope", "telecom"})
	if err != nil || !opts.audit || opts.auditScope != "telecom" {
		t.Fatalf("scope implies audit: %+v %v", opts, err)
	}
	opts, err = parseImportPreflightArgs([]string{"d.qcow2", "--audit"})
	if err != nil || !opts.audit || opts.auditScope != "" {
		t.Fatalf("--audit: %+v %v", opts, err)
	}
	if _, err := parseImportPreflightArgs([]string{"--audit", "--from-json", "r.json"}); err == nil {
		t.Fatal("--audit with --from-json must fail")
	}
	opts, _ = parseImportPreflightArgs([]string{"d.qcow2"})
	if opts.audit {
		t.Fatal("audit must be opt-in")
	}
}

func TestGuestkitAuditArgs(t *testing.T) {
	got := guestkitAuditArgs{Image: "-x.qcow2", Scope: "telecom", Rules: "r.yaml", Waivers: "w.yaml"}.argv()
	want := "image-audit --scope telecom -o json --rules r.yaml --waivers w.yaml -- -x.qcow2"
	if strings.Join(got, " ") != want {
		t.Fatalf("argv = %q", got)
	}
	if got := (guestkitAuditArgs{Image: "d"}).argv(); strings.Join(got, " ") != "image-audit -o json -- d" {
		t.Fatalf("default argv = %q", got)
	}
}

func TestImportPreflightAuditMergesFindings(t *testing.T) {
	img := auditTestImage(t)
	var gotArgs guestkitAuditArgs
	env := auditTestEnv(func(_ context.Context, _ string, a guestkitAuditArgs) ([]byte, error) {
		gotArgs = a
		return []byte(auditJSON), nil
	})
	rep, err := runImportPreflight(context.Background(), importPreflightOpts{source: img, audit: true, auditScope: "telecom"}, nil, env)
	if err != nil {
		t.Fatal(err)
	}
	if gotArgs.Scope != "telecom" || gotArgs.Image != img {
		t.Fatalf("audit args = %+v", gotArgs)
	}
	byID := map[string]importPreflightCheck{}
	summaryFound := false
	for _, c := range rep.Checks {
		if c.ID != "" {
			byID[c.ID] = c
		}
		if c.Check == "audit" && strings.Contains(c.Message, "scope telecom") && strings.Contains(c.Message, "1 waived") {
			summaryFound = true
		}
	}
	if c := byID["SSH-001"]; c.Status != pfFail || c.Check != "audit-hardening" || c.Source != "image-audit" || !strings.Contains(c.Message, "/etc/ssh/sshd_config:12") {
		t.Fatalf("SSH-001 = %+v", c)
	}
	if byID["IDENT-001"].Status != pfWarn || byID["BOOT-900"].Status != pfPass {
		t.Fatalf("severity map: %+v", byID)
	}
	if checkMap(rep)["virtio"] != pfWarn {
		t.Fatal("doctor findings lost")
	}
	if !summaryFound {
		t.Fatalf("no audit summary: %+v", rep.Checks)
	}
	if rep.Summary.Fail != 1 {
		t.Fatalf("summary = %+v", rep.Summary)
	}
	var buf bytes.Buffer
	if err := writeImportPreflight(&buf, rep, "json"); err != nil || !strings.Contains(buf.String(), `"SSH-001"`) {
		t.Fatalf("json: %v %s", err, buf.String())
	}
}

func TestImportPreflightAuditNotRunByDefault(t *testing.T) {
	img := auditTestImage(t)
	env := auditTestEnv(func(context.Context, string, guestkitAuditArgs) ([]byte, error) {
		t.Fatal("audit must not run without --audit")
		return nil, nil
	})
	if _, err := runImportPreflight(context.Background(), importPreflightOpts{source: img}, nil, env); err != nil {
		t.Fatal(err)
	}
}

func TestImportPreflightAuditOldGuestkitDegrades(t *testing.T) {
	img := auditTestImage(t)
	cases := map[string]struct{ stderr, scope, want string }{
		"no subcommand": {"error: unrecognized subcommand 'image-audit'", "", "no image-audit command"},
		"no scope":      {"Error: unknown audit scope telecom (hardening, boot, identity, all)", "telecom", `scope "telecom"`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			env := auditTestEnv(func(context.Context, string, guestkitAuditArgs) ([]byte, error) {
				// A real *exec.ExitError carrying stderr, as exec.Cmd.Output returns.
				return exec.Command("sh", "-c", "echo \"$MSG\" >&2; exit 2").Output()
			})
			t.Setenv("MSG", tc.stderr)
			rep, err := runImportPreflight(context.Background(), importPreflightOpts{source: img, audit: true, auditScope: tc.scope}, nil, env)
			if err != nil {
				t.Fatal(err)
			}
			last := rep.Checks[len(rep.Checks)-1]
			if last.Check != "audit" || last.Status != pfWarn || !strings.Contains(last.Message, tc.want) {
				t.Fatalf("check = %+v", last)
			}
			if rep.Summary.Fail != 0 {
				t.Fatalf("degrade must not fail: %+v", rep.Summary)
			}
		})
	}
}

func TestImportPreflightAuditFailureAndBadJSON(t *testing.T) {
	img := auditTestImage(t)
	runs := map[string]func(context.Context, string, guestkitAuditArgs) ([]byte, error){
		"error":    func(context.Context, string, guestkitAuditArgs) ([]byte, error) { return nil, errors.New("boom") },
		"bad json": func(context.Context, string, guestkitAuditArgs) ([]byte, error) { return []byte("not json"), nil },
	}
	for name, run := range runs {
		t.Run(name, func(t *testing.T) {
			rep, err := runImportPreflight(context.Background(), importPreflightOpts{source: img, audit: true}, nil, auditTestEnv(run))
			if err != nil {
				t.Fatal(err)
			}
			if last := rep.Checks[len(rep.Checks)-1]; last.Check != "audit" || last.Status != pfFail {
				t.Fatalf("check = %+v", last)
			}
		})
	}
}
