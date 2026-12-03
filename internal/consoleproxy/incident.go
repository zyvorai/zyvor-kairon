// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package consoleproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
)

const (
	// maxDiagnosticsRequest bounds a bundle request body, maxDiagnosticsJob
	// a job document.
	maxDiagnosticsRequest = 64 << 10
	maxDiagnosticsJob     = 4 << 20

	diagnosticsWatchInterval = 2 * time.Second
	diagnosticsPollTimeout   = 30 * time.Second
	// diagnosticsWatchTimeout is past FluxVM's 30 minute memory dump
	// deadline.
	diagnosticsWatchTimeout = 35 * time.Minute
)

// handleStartDiagnostics starts a FluxVM incident bundle.
// POST /v1/vms/{id}/diagnostics.
func (s *Server) handleStartDiagnostics(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(w, r) {
		return
	}
	s.startDiagnostics(w, r)
}

// startDiagnostics relays a start like relayDiagnostics, counts its result
// and watches an accepted job, so the metrics do not depend on the client
// polling it to the end.
func (s *Server) startDiagnostics(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("runtimeID")
	resp, err := s.Flux.Diagnostics(r.Context(), http.MethodPost, id, "", io.LimitReader(r.Body, maxDiagnosticsRequest))
	if err != nil {
		s.Metrics.ObserveIncidentStart("error")
		http.Error(w, fmt.Sprintf("diagnostics: %v", err), http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode >= 500:
		s.Metrics.ObserveIncidentStart("error")
	case resp.StatusCode >= 400:
		s.Metrics.ObserveIncidentStart("refused")
	default:
		s.Metrics.ObserveIncidentStart("started")
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxDiagnosticsJob))
		if err != nil {
			http.Error(w, fmt.Sprintf("diagnostics: %v", err), http.StatusBadGateway)
			return
		}
		var job fluxvm.DiagnosticsBundle
		if s.Metrics != nil && json.Unmarshal(body, &job) == nil && job.Token != "" {
			go s.watchDiagnostics(id, job.Token)
		}
		resp.Body = struct {
			io.Reader
			io.Closer
		}{bytes.NewReader(body), resp.Body}
	}
	copyDiagnosticsResponse(w, resp)
}

// watchDiagnostics polls a started job until it is no longer running and
// records its outcome. FluxVM runs one job per VM at a time, which bounds
// the watchers. A job in flight when kairon-node stops is not recorded.
func (s *Server) watchDiagnostics(runtimeID, token string) {
	base := s.Context
	if base == nil {
		base = context.Background()
	}
	interval, timeout := s.watchInterval, s.watchTimeout
	if interval <= 0 {
		interval = diagnosticsWatchInterval
	}
	if timeout <= 0 {
		timeout = diagnosticsWatchTimeout
	}
	ctx, cancel := context.WithTimeout(base, timeout)
	defer cancel()
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			if base.Err() == nil {
				s.Metrics.ObserveIncidentJob("lost", 0, 0, 0)
			}
			return
		case <-tick.C:
		}
		job, status, err := s.diagnosticsJob(ctx, runtimeID, token)
		switch {
		case status == http.StatusNotFound:
			s.Metrics.ObserveIncidentJob("lost", 0, 0, 0)
			return
		case err != nil || job.State == "running":
			continue
		}
		result := "failed"
		var bundle, dump int64
		if job.State == "done" {
			result, bundle = "done", job.SizeBytes
			if job.MemoryDump != nil {
				dump = job.MemoryDump.SizeBytes
			}
		}
		took := time.Duration(-1)
		if job.FinishedAt != nil && !job.CreatedAt.IsZero() {
			took = job.FinishedAt.Sub(job.CreatedAt)
		}
		for _, section := range job.Sections {
			if !section.OK {
				s.Metrics.ObserveIncidentSectionError(section.Name)
			}
		}
		s.Metrics.ObserveIncidentJob(result, took, bundle, dump)
		return
	}
}

// diagnosticsJob reads one job. status is FluxVM's HTTP status, 0 when it
// could not be reached.
func (s *Server) diagnosticsJob(ctx context.Context, runtimeID, token string) (*fluxvm.DiagnosticsBundle, int, error) {
	ctx, cancel := context.WithTimeout(ctx, diagnosticsPollTimeout)
	defer cancel()
	resp, err := s.Flux.Diagnostics(ctx, http.MethodGet, runtimeID, "/"+url.PathEscape(token), nil)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("diagnostics job %s: HTTP %d", token, resp.StatusCode)
	}
	var job fluxvm.DiagnosticsBundle
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxDiagnosticsJob)).Decode(&job); err != nil {
		return nil, resp.StatusCode, err
	}
	return &job, resp.StatusCode, nil
}

// handleGetDiagnostics reports one bundle job.
// GET /v1/vms/{id}/diagnostics/{token}.
func (s *Server) handleGetDiagnostics(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(w, r) {
		return
	}
	s.relayDiagnostics(w, r, http.MethodGet, "/"+url.PathEscape(r.PathValue("token")), nil)
}

// handleDeleteDiagnostics removes a bundle and its memory dump from the
// node. DELETE /v1/vms/{id}/diagnostics/{token}.
func (s *Server) handleDeleteDiagnostics(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(w, r) {
		return
	}
	s.relayDiagnostics(w, r, http.MethodDelete, "/"+url.PathEscape(r.PathValue("token")), nil)
}

// handleDiagnosticsFile streams a finished bundle or its memory dump.
// GET /v1/vms/{id}/diagnostics/{token}/{bundle|memory-dump}.
func (s *Server) handleDiagnosticsFile(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(w, r) {
		return
	}
	file := r.PathValue("file")
	if file != "bundle" && file != "memory-dump" {
		http.Error(w, "unknown diagnostics file", http.StatusNotFound)
		return
	}
	s.relayDiagnostics(w, r, http.MethodGet, "/"+url.PathEscape(r.PathValue("token"))+"/"+file, nil)
}

// relayDiagnostics passes FluxVM's status, headers and body through
// unchanged, so 404/409 and FluxVM's refusal messages reach the caller.
func (s *Server) relayDiagnostics(w http.ResponseWriter, r *http.Request, method, suffix string, body io.Reader) {
	resp, err := s.Flux.Diagnostics(r.Context(), method, r.PathValue("runtimeID"), suffix, body)
	if err != nil {
		http.Error(w, fmt.Sprintf("diagnostics: %v", err), http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	copyDiagnosticsResponse(w, resp)
}

func copyDiagnosticsResponse(w http.ResponseWriter, resp *http.Response) {
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Disposition"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
