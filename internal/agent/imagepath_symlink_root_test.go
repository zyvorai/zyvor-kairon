// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

// An image root reached through a symlink (/var/lib/images -> /data/images)
// must still accept an image that does not exist yet, and still reject a
// path that leaves the root.
func TestValidateImagePathThroughSymlinkedRoot(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(real, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	a := &Agent{ImageRoot: link}
	mk := func(p string) model.Machine {
		return model.Machine{Spec: model.MachineSpec{Image: model.ImageSpec{Path: p}}}
	}
	for _, p := range []string{
		filepath.Join(link, "new.qcow2"),
		filepath.Join(link, "sub", "deeper", "new.qcow2"),
		filepath.Join(real, "new.qcow2"),
	} {
		if err := a.validateImagePath(mk(p)); err != nil {
			t.Errorf("%s must be allowed: %v", p, err)
		}
	}
	for _, p := range []string{
		filepath.Join(base, "elsewhere.qcow2"),
		filepath.Join(link, "..", "elsewhere.qcow2"),
	} {
		if err := a.validateImagePath(mk(p)); err == nil {
			t.Errorf("%s must be refused", p)
		}
	}
}
