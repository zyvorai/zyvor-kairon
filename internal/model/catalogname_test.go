// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package model

import (
	"strings"
	"testing"
)

func TestValidateRootImageCatalogName(t *testing.T) {
	for _, ok := range []string{"", "ubuntu-24.04", "debian_13", "A1", strings.Repeat("a", 128)} {
		if err := ValidateRootImage(ImageSpec{CatalogName: ok}); err != nil {
			t.Errorf("%q: unexpected error: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"/srv/other/disk.img", "../disk.img", "./disk.img", "dir/disk.img", "disk.img/",
		".", "..", ".hidden", "-x", "https://example.invalid/disk.img", `a\b`, "a b", "a\n",
		strings.Repeat("a", 129),
	} {
		if err := ValidateRootImage(ImageSpec{CatalogName: bad}); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}
