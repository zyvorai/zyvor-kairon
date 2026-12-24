// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package runtimeinstall puts FluxVM on a node as a host systemd service from
// a self-contained runtime tree carried in an OCI image. It backs the opt-in
// kairon-runtime DaemonSet; see docs/guides/managed-runtime.md.
package runtimeinstall

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

// Entry kinds in a Manifest.
const (
	kindDir  = "d"
	kindFile = "f"
	kindLink = "l"
)

// Manifest lists every path of a runtime tree. It is written when the image is
// built and checked while the tree is copied to the host, so a truncated or
// altered copy is never run.
type Manifest struct {
	Version string  `json:"version"` // FluxVM version
	Arch    string  `json:"arch"`    // GOARCH
	Files   []Entry `json:"files"`
}

// Entry is one directory, regular file or symbolic link. Path is relative,
// slash-separated, and every parent directory is listed before its children.
type Entry struct {
	Path   string `json:"p"`
	Kind   string `json:"t"`
	Mode   uint32 `json:"m,omitempty"` // permission, setuid, setgid and sticky bits
	UID    int    `json:"u,omitempty"`
	GID    int    `json:"g,omitempty"`
	Size   int64  `json:"s,omitempty"`
	SHA256 string `json:"h,omitempty"`
	Link   string `json:"l,omitempty"`
}

// Bytes is the total size of the regular files.
func (m *Manifest) Bytes() int64 {
	var n int64
	for _, e := range m.Files {
		n += e.Size
	}
	return n
}

func unixMode(m fs.FileMode) uint32 {
	u := uint32(m.Perm())
	if m&fs.ModeSetuid != 0 {
		u |= 0o4000
	}
	if m&fs.ModeSetgid != 0 {
		u |= 0o2000
	}
	if m&fs.ModeSticky != 0 {
		u |= 0o1000
	}
	return u
}

func fileMode(u uint32) fs.FileMode {
	m := fs.FileMode(u & 0o777)
	if u&0o4000 != 0 {
		m |= fs.ModeSetuid
	}
	if u&0o2000 != 0 {
		m |= fs.ModeSetgid
	}
	if u&0o1000 != 0 {
		m |= fs.ModeSticky
	}
	return m
}

// BuildManifest walks root. Device nodes, sockets and FIFOs are left out: the
// unit mounts the host's /dev and /run over the tree.
func BuildManifest(root, version, arch string) (*Manifest, error) {
	m := &Manifest{Version: version, Arch: arch}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		e := Entry{Path: filepath.ToSlash(rel), Mode: unixMode(info.Mode())}
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			e.UID, e.GID = int(st.Uid), int(st.Gid)
		}
		switch {
		case info.IsDir():
			e.Kind = kindDir
		case info.Mode().IsRegular():
			e.Kind, e.Size = kindFile, info.Size()
			if e.SHA256, err = hashFile(p); err != nil {
				return err
			}
		case info.Mode()&fs.ModeSymlink != 0:
			e.Kind, e.Mode = kindLink, 0
			if e.Link, err = os.Readlink(p); err != nil {
				return err
			}
		default:
			return nil
		}
		m.Files = append(m.Files, e)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return m, m.validate()
}

// validate refuses any entry that could be written outside the tree.
func (m *Manifest) validate() error {
	if m.Version == "" || strings.ContainsAny(m.Version, "/\\ \n") || strings.HasPrefix(m.Version, ".") {
		return fmt.Errorf("manifest has an unusable version %q", m.Version)
	}
	dirs := map[string]bool{".": true}
	seen := map[string]bool{}
	for _, e := range m.Files {
		if e.Path == "" || e.Path == "." || path.IsAbs(e.Path) || path.Clean(e.Path) != e.Path || e.Path == ".." || strings.HasPrefix(e.Path, "../") {
			return fmt.Errorf("manifest has an unsafe path %q", e.Path)
		}
		if seen[e.Path] {
			return fmt.Errorf("manifest lists %q twice", e.Path)
		}
		seen[e.Path] = true
		// A child is only accepted under a listed directory, never under a
		// listed symlink, so no write can be redirected.
		if !dirs[path.Dir(e.Path)] {
			return fmt.Errorf("manifest lists %q before its directory", e.Path)
		}
		switch e.Kind {
		case kindDir:
			dirs[e.Path] = true
		case kindFile, kindLink:
		default:
			return fmt.Errorf("manifest entry %q has unknown kind %q", e.Path, e.Kind)
		}
	}
	return nil
}

// LoadManifest reads a manifest and returns it with its SHA-256, which names
// the staged tree.
func LoadManifest(file string) (*Manifest, string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, "", fmt.Errorf("read runtime manifest: %w", err)
	}
	m := &Manifest{}
	if err := json.Unmarshal(b, m); err != nil {
		return nil, "", fmt.Errorf("parse runtime manifest: %w", err)
	}
	if err := m.validate(); err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(b)
	return m, hex.EncodeToString(sum[:]), nil
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// copyTree writes the entries of m from src into dst, which must not exist.
// chown is false in tests that do not run as root.
func copyTree(m *Manifest, src, dst string, chown bool) error {
	if err := os.Mkdir(dst, 0o755); err != nil {
		return err
	}
	for _, e := range m.Files {
		from, to := filepath.Join(src, filepath.FromSlash(e.Path)), filepath.Join(dst, filepath.FromSlash(e.Path))
		var err error
		switch e.Kind {
		case kindDir:
			err = os.Mkdir(to, 0o755)
		case kindFile:
			err = copyFile(from, to, e)
		case kindLink:
			err = os.Symlink(e.Link, to)
		}
		if err == nil && chown {
			err = os.Lchown(to, e.UID, e.GID)
		}
		if err == nil && e.Kind != kindLink {
			// After chown, which clears setuid and setgid.
			err = os.Chmod(to, fileMode(e.Mode))
		}
		if err != nil {
			return fmt.Errorf("stage %s: %w", e.Path, err)
		}
	}
	return nil
}

func copyFile(from, to string, e Entry) error {
	in, err := os.OpenFile(from, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h), in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != e.SHA256 {
		return errors.New("checksum does not match the manifest")
	}
	return nil
}
