// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package fluxtoken

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const secretA, secretB = "tok-AAAA-not-a-real-secret", "tok-BBBB-not-a-real-secret"

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestFileIsTrimmedAndWinsOverEnvironment(t *testing.T) {
	t.Setenv(EnvVar, "from-env")
	p := filepath.Join(t.TempDir(), "token")
	write(t, p, "  "+secretA+"\n\n")
	s, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Token(); got != secretA {
		t.Fatalf("token = %q", got)
	}
	if !strings.Contains(s.Describe(), p) || strings.Contains(s.Describe(), secretA) {
		t.Fatalf("Describe must name the file and never the token: %q", s.Describe())
	}
}

func TestEnvironmentFallbackOrder(t *testing.T) {
	t.Setenv(EnvVar, "")
	t.Setenv(LegacyEnvVar, " legacy \n")
	s, _ := New("")
	if s.Token() != "legacy" {
		t.Fatalf("legacy env: %q", s.Token())
	}
	t.Setenv(EnvVar, "primary")
	s, _ = New("")
	if s.Token() != "primary" {
		t.Fatalf("primary env: %q", s.Token())
	}
	t.Setenv(EnvVar, "")
	t.Setenv(LegacyEnvVar, "")
	s, _ = New("")
	if s.Configured() || s.Describe() != "none" {
		t.Fatal("no token configured must mean anonymous")
	}
}

func TestBadFileFailsAtStartWithoutLeakingContents(t *testing.T) {
	dir := t.TempDir()
	if _, err := New(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("a missing file must be an error")
	}
	empty := filepath.Join(dir, "empty")
	write(t, empty, " \n")
	if _, err := New(empty); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty file: %v", err)
	}
}

func TestRotationIsPickedUpAndABrokenReplacementKeepsTheOldToken(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token")
	write(t, p, secretA)
	s, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.nowFn = func() time.Time { return now }
	g0 := s.Generation()

	write(t, p, secretB+"\n")
	if s.Token() != secretA {
		t.Fatal("re-read is throttled to once a second")
	}
	now = now.Add(2 * time.Second)
	if s.Token() != secretB || s.Generation() == g0 {
		t.Fatalf("rotation not seen: %q gen %d", s.Token(), s.Generation())
	}

	write(t, p, "")
	now = now.Add(2 * time.Second)
	s.Refresh()
	if s.Token() != secretB {
		t.Fatal("an empty replacement must not blank a working token")
	}
	_ = os.Remove(p)
	now = now.Add(2 * time.Second)
	if s.Token() != secretB {
		t.Fatal("a vanished file (Secret being swapped) must keep the last token")
	}
}

func TestNilSourceIsAnonymous(t *testing.T) {
	var s *Source
	if s.Token() != "" || s.Generation() != 0 || s.Configured() {
		t.Fatal("nil source")
	}
	s.Refresh()
}

func TestPreferFallsBackUntilTheFileAppears(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	s := Prefer(file, Static("shared"))
	if got := s.Token(); got != "shared" {
		t.Fatalf("token = %q", got)
	}
	gen := s.Generation()
	if err := os.WriteFile(file, []byte("node\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Refresh()
	if got := s.Token(); got != "node" || s.Generation() == gen {
		t.Fatalf("token = %q, generation %d", got, s.Generation())
	}
}
