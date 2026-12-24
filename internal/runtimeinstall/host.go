// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package runtimeinstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Runner runs a command in the host's namespaces and returns its combined
// output.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
}

// NsenterRunner enters PID 1's namespaces, so systemctl, modprobe and paths
// are the host's. It needs hostPID and a privileged container.
type NsenterRunner struct{}

// Run implements Runner.
func (NsenterRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	all := append([]string{"-t", "1", "-m", "-u", "-i", "-n", "-p", "--", name}, args...)
	out, err := exec.CommandContext(ctx, "nsenter", all...).CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		return s, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, s)
	}
	return s, nil
}

// API is the part of FluxVM's HTTP API the installer checks.
type API interface {
	// Ready reports /readyz answering ok.
	Ready(ctx context.Context) error
	// Probe reads /v1/vms with the given token (empty for none) and returns
	// the HTTP status.
	Probe(ctx context.Context, token string) (int, error)
}

// HTTPAPI talks to the daemon on the node's loopback.
type HTTPAPI struct{ Base string }

func (a HTTPAPI) get(ctx context.Context, path, token string) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.Base+path, nil)
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return res.StatusCode, body, err
}

// Ready implements API.
func (a HTTPAPI) Ready(ctx context.Context) error {
	code, body, err := a.get(ctx, "/readyz", "")
	if err != nil {
		return err
	}
	var r struct {
		OK bool `json:"ok"`
	}
	if code != http.StatusOK || json.Unmarshal(body, &r) != nil || !r.OK {
		return fmt.Errorf("/readyz answered %d: %.500s", code, body)
	}
	return nil
}

// Probe implements API.
func (a HTTPAPI) Probe(ctx context.Context, token string) (int, error) {
	code, _, err := a.get(ctx, "/v1/vms", token)
	return code, err
}

// vmRecord is the part of an entry of FluxVM's vms.json that matters here.
type vmRecord struct {
	PID   int    `json:"pid"`
	NetNS string `json:"netns"`
}

// readRecords returns FluxVM's VM records. A missing store is empty; an
// unreadable one is an error, never "no VMs".
func readRecords(file string) (map[string]vmRecord, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil, nil
	}
	m := map[string]vmRecord{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", file, err)
	}
	return m, nil
}

// pidAlive reports whether the process exists and is not a zombie.
func pidAlive(proc string, pid int) bool {
	b, err := os.ReadFile(filepath.Join(proc, strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	i := strings.LastIndexByte(string(b), ')')
	return i >= 0 && i+2 < len(b) && b[i+2] != 'Z' && b[i+2] != 'X'
}

// processesRootedAt lists processes whose root directory is dir, however their
// mount namespace names it. A root that cannot be examined for a reason other
// than the process being gone is an error: the caller must then keep the tree.
func processesRootedAt(proc, dir string) ([]int, error) {
	want, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(proc)
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		got, err := os.Stat(filepath.Join(proc, e.Name(), "root"))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("inspect process %d: %w", pid, err)
		}
		if os.SameFile(want, got) {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}
