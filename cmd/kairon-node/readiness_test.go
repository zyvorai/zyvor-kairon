// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestReadinessReporterLogsOnlyChanges(t *testing.T) {
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, nil))
	var r readinessReporter
	down := errors.New("HTTP 503: missing BPF object")
	for _, err := range []error{down, down, nil, nil, down} {
		r.observe(log, "http://127.0.0.1:7788", err)
	}
	if got := strings.Count(out.String(), "is not ready"); got != 2 {
		t.Fatalf("not-ready lines = %d, want 2:\n%s", got, out.String())
	}
	if got := strings.Count(out.String(), `msg="FluxVM is ready"`); got != 1 {
		t.Fatalf("ready lines = %d, want 1:\n%s", got, out.String())
	}
	if !strings.Contains(out.String(), "missing BPF object") {
		t.Fatalf("the cause is not logged:\n%s", out.String())
	}
}
