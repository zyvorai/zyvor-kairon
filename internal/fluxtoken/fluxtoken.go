// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package fluxtoken loads the bearer token Kairon presents to a FluxVM
// daemon that requires authentication.
//
// The token comes from a file (--fluxvm-token-file, preferred: a mounted
// Secret rotates without a restart) or from the KAIRON_FLUXVM_TOKEN
// environment variable. It is never accepted as a plain flag value, so it
// cannot show up in `ps`, --help or a process listing. Nothing in this
// package returns or logs the token inside an error.
package fluxtoken

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	// EnvVar is the fallback when no token file is configured.
	EnvVar = "KAIRON_FLUXVM_TOKEN"
	// LegacyEnvVar is what kairon-node and the migration adapter read before
	// --fluxvm-token-file existed. It is still honoured, after EnvVar.
	LegacyEnvVar = "FLUXVM_TOKEN"
	// Guide is the operator document that explains FluxVM authentication.
	Guide = "docs/guides/fluxvm-authentication.md"

	// recheckEvery bounds how often the file is stat'ed, so a request path
	// can ask for the token on every call.
	recheckEvery = time.Second
)

// Source hands out the current token. The zero value and a nil *Source both
// mean "no token".
type Source struct {
	path string

	mu       sync.Mutex
	token    string
	gen      uint64
	modTime  time.Time
	size     int64
	checked  time.Time
	nowFn    func() time.Time
	fileInfo os.FileInfo
	fallback *Source // used while path has never yielded a token
}

// New builds a Source. A non-empty file wins and must be readable and
// non-empty (a typo in the flag fails at start, not at the first 401).
// Without a file it falls back to KAIRON_FLUXVM_TOKEN, then FLUXVM_TOKEN;
// when none is set the Source is empty and requests go out anonymous.
func New(file string) (*Source, error) {
	s := &Source{path: file, nowFn: time.Now}
	if file == "" {
		for _, k := range []string{EnvVar, LegacyEnvVar} {
			if v := strings.TrimSpace(os.Getenv(k)); v != "" {
				s.token = v
				break
			}
		}
		return s, nil
	}
	tok, info, err := readFile(file)
	if err != nil {
		return nil, err
	}
	if tok == "" {
		return nil, fmt.Errorf("FluxVM token file %s is empty", file)
	}
	s.token, s.fileInfo = tok, info
	s.modTime, s.size = info.ModTime(), info.Size()
	s.checked = s.nowFn()
	return s, nil
}

// Prefer returns a Source that reads file once it exists and uses fallback
// until then. Unlike New, a missing file is not an error: one DaemonSet serves
// nodes with and without a managed FluxVM.
func Prefer(file string, fallback *Source) *Source {
	s := &Source{path: file, nowFn: time.Now, fallback: fallback}
	s.refreshLocked(true)
	return s
}

// Static is a Source with a fixed token (tests, callers that already hold one).
func Static(token string) *Source {
	return &Source{token: strings.TrimSpace(token), nowFn: time.Now}
}

// readFile never puts the contents in an error.
func readFile(path string) (string, os.FileInfo, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", nil, fmt.Errorf("read FluxVM token file: %w", pathErr(err))
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", nil, fmt.Errorf("stat FluxVM token file: %w", pathErr(err))
	}
	return strings.TrimSpace(string(b)), info, nil
}

func pathErr(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return fmt.Errorf("%s %s: %w", pe.Op, pe.Path, pe.Err)
	}
	return err
}

// Token returns the current token, re-reading the file when it changed (at
// most once a second). A read that fails or yields an empty file keeps the
// previous token: a Secret being swapped must not blank a working token.
func (s *Source) Token() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path != "" {
		s.refreshLocked(false)
	}
	if s.token == "" {
		return s.fallback.Token()
	}
	return s.token
}

// Generation increases each time the token value changes. Callers use it to
// drop failure state the moment an operator rotates the token.
func (s *Source) Generation() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path != "" {
		s.refreshLocked(false)
	}
	return s.gen + s.fallback.Generation()
}

// Refresh forces a re-read now, ignoring the once-a-second throttle.
func (s *Source) Refresh() {
	if s == nil || s.path == "" {
		return
	}
	s.fallback.Refresh()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked(true)
}

func (s *Source) refreshLocked(force bool) {
	now := s.nowFn()
	if !force && now.Sub(s.checked) < recheckEvery {
		return
	}
	s.checked = now
	info, err := os.Stat(s.path)
	if err != nil {
		return
	}
	if !force && s.fileInfo != nil && os.SameFile(info, s.fileInfo) && info.ModTime().Equal(s.modTime) && info.Size() == s.size {
		return
	}
	tok, info, err := readFile(s.path)
	if err != nil || tok == "" {
		return
	}
	s.fileInfo, s.modTime, s.size = info, info.ModTime(), info.Size()
	if tok != s.token {
		s.token = tok
		s.gen++
	}
}

// Configured reports whether any token is available.
func (s *Source) Configured() bool { return s.Token() != "" }

// Describe says where the token comes from, never what it is.
func (s *Source) Describe() string {
	switch {
	case s == nil:
		return "none"
	case s.path != "" && s.fallback != nil:
		return "file " + s.path + " when present, else " + s.fallback.Describe()
	case s.path != "":
		return "file " + s.path
	case s.Token() != "":
		return "environment"
	}
	return "none"
}
