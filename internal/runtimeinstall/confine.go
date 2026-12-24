// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package runtimeinstall

import (
	"context"
	_ "embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

//go:embed apparmor.profile
var apparmorProfile string

const apparmorName = "kairon-fluxvm"

// confinement is what to do about AppArmor on this node.
type confinement struct {
	profile string // to write and load; "" = the installer writes nothing
	confine bool   // the unit runs under apparmorName
	note    string // why FluxVM is unconfined, or whose profile it is
}

func (c confinement) String() string {
	switch {
	case !c.confine:
		return "unconfined: " + c.note
	case c.note != "":
		return "enforced: " + c.note
	}
	return "enforced"
}

// apparmor never overwrites a profile file without the Marker: an operator
// who removes the line owns the file from then on.
func (i *Installer) apparmor(ctx context.Context) (confinement, error) {
	if !i.AppArmor {
		return confinement{note: "disabled by configuration"}, nil
	}
	// Succeeds either way, so an unreachable host is an error and not "no
	// AppArmor".
	out, err := i.Run.Run(ctx, "sh", "-c", `if [ "$(cat /sys/module/apparmor/parameters/enabled 2>/dev/null)" = Y ] && command -v apparmor_parser >/dev/null; then echo yes; fi`)
	if err != nil {
		return confinement{}, err
	}
	if out != "yes" {
		return confinement{note: "AppArmor is not available on this node"}, nil
	}
	owned, exists, err := readOwned(i.host(profilePath))
	if err != nil {
		return confinement{}, err
	}
	if exists && !owned {
		loaded, err := i.profileLoaded(ctx)
		if err != nil {
			return confinement{}, err
		}
		if !loaded {
			return confinement{note: profilePath + " is not managed by kairon-runtime and does not load " + apparmorName}, nil
		}
		return confinement{confine: true, note: "using the operator's " + profilePath}, nil
	}
	return confinement{profile: apparmorProfile, confine: true}, nil
}

func (i *Installer) profileLoaded(ctx context.Context) (bool, error) {
	out, err := i.Run.Run(ctx, "sh", "-c", `if grep -q "^$1 " /sys/kernel/security/apparmor/profiles; then echo yes; fi`, "sh", apparmorName)
	return out == "yes", err
}

func (i *Installer) loadProfile(ctx context.Context, body string) error {
	if body == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(i.host(profilePath)), 0o755); err != nil {
		return err
	}
	if err := writeAtomic(i.host(profilePath), body, 0o644); err != nil {
		return err
	}
	_, err := i.Run.Run(ctx, "apparmor_parser", "--replace", "--write-cache", profilePath)
	return err
}

// removeProfile unloads and deletes the profile if it is ours.
func (i *Installer) removeProfile(ctx context.Context) error {
	owned, _, err := readOwned(i.host(profilePath))
	if err != nil || !owned {
		return err
	}
	if _, err := i.Run.Run(ctx, "apparmor_parser", "--remove", profilePath); err != nil {
		// Not loaded (rebooted without AppArmor, or never loaded).
		i.Log.Warn("unload AppArmor profile", "error", err)
	}
	return removeOwned(i.host(profilePath))
}

// launcherBody returns the native container launcher of a tree, or "" when the
// tree has none. dir is a host path to the tree's root.
func launcherBody(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "usr/local/bin/fluxvm-container-run"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

// installLauncher puts the launcher of tree where systemd on the host can
// execute it. The path does not change between versions: transient container
// units keep it, and must still start after old trees are removed.
func (i *Installer) installLauncher(tree string) error {
	body, err := launcherBody(i.host(runtimeDir + "/" + tree + "/root"))
	if err != nil || body == "" {
		return err
	}
	if err := os.MkdirAll(i.host(binDir), 0o755); err != nil {
		return err
	}
	if sameContent(i.host(launcherPath), body) {
		return nil
	}
	return writeAtomic(i.host(launcherPath), body, 0o755)
}
