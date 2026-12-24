// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Command kairon-runtime installs, upgrades and removes FluxVM on a node from
// inside the cluster. See docs/guides/managed-runtime.md.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/zyvorai/kairon/internal/runtimeinstall"
)

var version = "dev"

const usage = `usage: kairon-runtime <install|remove|ready|manifest|version> [flags]`

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	cmd, args := args[0], args[1:]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	hostRoot := fs.String("host-root", "/host", "where the host's /etc and /var/lib are mounted")
	payload := fs.String("payload", "/payload", "directory with manifest.json and root/")
	imageDirs := fs.String("image-dirs", "", "comma-separated extra host directories FluxVM may read and write")
	imageCache := fs.String("image-cache-dir", "", "kairon-node image cache to create on the host")
	tokenGID := fs.Int("token-gid", 65532, "group kairon-node runs as")
	dataplane := fs.Bool("dataplane-required", true, "fail VM creation when the eBPF dataplane cannot attach")
	requireKVM := fs.Bool("require-kvm", true, "refuse to install on a node without /dev/kvm")
	apparmor := fs.Bool("apparmor", true, "run FluxVM under the kairon-fluxvm AppArmor profile where the node has AppArmor")
	healthTimeout := fs.Duration("health-timeout", 90*time.Second, "how long a new runtime may take to become healthy before rollback")
	interval := fs.Duration("interval", time.Minute, "how often to re-check the node")
	once := fs.Bool("once", false, "run once and exit")
	maxAge := fs.Duration("max-age", 5*time.Minute, "ready: oldest acceptable status")
	root := fs.String("root", "", "manifest: tree to describe")
	out := fs.String("out", "", "manifest: file to write")
	fluxVersion := fs.String("fluxvm-version", "", "manifest: FluxVM version")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	switch cmd {
	case "version":
		fmt.Println(version)
		return 0
	case "ready":
		if err := runtimeinstall.CheckStatus(*hostRoot, *maxAge); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case "manifest":
		m, err := runtimeinstall.BuildManifest(*root, *fluxVersion, runtime.GOARCH)
		if err == nil {
			var b []byte
			if b, err = json.Marshal(m); err == nil {
				err = os.WriteFile(*out, b, 0o644)
			}
		}
		if err != nil {
			log.Error("build manifest", "error", err)
			return 1
		}
		return 0
	case "install", "remove":
	default:
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	in := &runtimeinstall.Installer{
		Config: runtimeinstall.Config{
			HostRoot: *hostRoot, Payload: *payload, ProcDir: "/proc",
			ImageDirs:         split(*imageDirs),
			ImageCacheDir:     *imageCache,
			TokenGID:          *tokenGID,
			DataplaneRequired: *dataplane,
			RequireKVM:        *requireKVM,
			AppArmor:          *apparmor,
			HealthTimeout:     *healthTimeout,
		},
		Run: runtimeinstall.NsenterRunner{},
		API: runtimeinstall.HTTPAPI{Base: "http://127.0.0.1:7788"},
		Log: log,
	}
	if err := in.Validate(); err != nil {
		log.Error("configuration", "error", err)
		return 2
	}
	// Stopping this pod never uninstalls anything: the signal only ends the
	// loop.
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	if err := in.ResetStatus(); err != nil {
		log.Error("reset status", "error", err)
		return 1
	}
	last := ""
	for {
		var st runtimeinstall.Status
		if cmd == "install" {
			st = in.Reconcile(ctx)
		} else {
			st = in.Remove(ctx)
		}
		if line := st.State + " " + st.Message; line != last {
			log.Info("node runtime", "state", st.State, "message", st.Message, "fluxvm", st.Version)
			last = line
		}
		if *once {
			if st.State == runtimeinstall.StateFailed || st.State == runtimeinstall.StateRefused {
				return 1
			}
			return 0
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(*interval):
		}
	}
}

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
