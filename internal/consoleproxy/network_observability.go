// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package consoleproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/zyvorai/kairon/internal/ebpfedge"
	"github.com/zyvorai/kairon/internal/fluxvm"
)

// relayStatus keeps a FluxVM status that is a verdict on the request itself.
// Anything else, 401 and 403 included (those judge kairon-node's own
// credential), is a failure upstream of the caller: 502.
func relayStatus(status int) int {
	switch status {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusRequestEntityTooLarge,
		http.StatusUnprocessableEntity, http.StatusTooManyRequests, http.StatusNotImplemented, http.StatusServiceUnavailable:
		return status
	}
	return http.StatusBadGateway
}

// writeFluxError answers a failed FluxVM call with FluxVM's own reason.
func writeFluxError(w http.ResponseWriter, what string, err error) {
	var refused *fluxvm.StatusError
	if errors.As(err, &refused) {
		http.Error(w, fmt.Sprintf("%s: FluxVM: %s", what, refused.Reason()), relayStatus(refused.StatusCode))
		return
	}
	http.Error(w, fmt.Sprintf("%s: %v", what, err), http.StatusBadGateway)
}

// handleNetworkEffective forwards to FluxVM's own
// GET /v1/vms/{id}/network/effective -- raw JSON passthrough, like every
// handler in this file, since FluxVM's own handlers return a dynamic
// serde_json::Value here, not a fixed struct.
func (s *Server) handleNetworkEffective(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(w, r) {
		return
	}
	data, err := s.Flux.GetVMNetworkEffective(r.Context(), r.PathValue("runtimeID"))
	if err != nil {
		writeFluxError(w, "network effective", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// handleNetworkStats forwards to FluxVM's own
// GET /v1/vms/{id}/network/stats.
func (s *Server) handleNetworkStats(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(w, r) {
		return
	}
	data, err := s.Flux.GetVMNetworkStats(r.Context(), r.PathValue("runtimeID"))
	if err != nil {
		writeFluxError(w, "network stats", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func parseLimit(r *http.Request) int {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	return limit
}

// handleNetworkFlows forwards to FluxVM's own
// GET /v1/vms/{id}/network/flows?limit=N.
func (s *Server) handleNetworkFlows(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(w, r) {
		return
	}
	data, err := s.Flux.GetVMNetworkFlows(r.Context(), r.PathValue("runtimeID"), parseLimit(r))
	if err != nil {
		writeFluxError(w, "network flows", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// handleNetworkDropReasons forwards to FluxVM's own
// GET /v1/vms/{id}/network/drop-reasons?limit=N.
func (s *Server) handleNetworkDropReasons(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(w, r) {
		return
	}
	data, err := s.Flux.GetVMNetworkDropReasons(r.Context(), r.PathValue("runtimeID"), parseLimit(r))
	if err != nil {
		writeFluxError(w, "network drop-reasons", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// handleNetworkDrops forwards attributed eBPF drops.
// GET /v1/vms/{id}/network/drops?limit=N.
func (s *Server) handleNetworkDrops(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(w, r) {
		return
	}
	data, err := s.Flux.AttributedDrops(r.Context(), r.PathValue("runtimeID"), parseLimit(r))
	if err != nil {
		writeFluxError(w, "network drops", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// handleNetworkCaptures lists capture sessions.
// GET /v1/vms/{id}/network/capture.
func (s *Server) handleNetworkCaptures(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(w, r) {
		return
	}
	data, err := s.Flux.CaptureSessions(r.Context(), r.PathValue("runtimeID"))
	if err != nil {
		writeFluxError(w, "network captures", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// handleNetworkCaptureFile streams a finished capture's pcap, passing on
// FluxVM's refusal (404 unknown, 409 still running). GET /v1/vms/{id}/network/capture/{token}.
func (s *Server) handleNetworkCaptureFile(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(w, r) {
		return
	}
	resp, err := s.Flux.CaptureFile(r.Context(), r.PathValue("runtimeID"), r.PathValue("token"))
	if err != nil {
		writeFluxError(w, "network capture", err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	copyCaptureResponse(w, resp)
}

// copyCaptureResponse relays a pcap download and FluxVM's error body with it.
func copyCaptureResponse(w http.ResponseWriter, resp *http.Response) {
	status := resp.StatusCode
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		http.Error(w, fluxStatusMessage("network capture", status, nil), http.StatusBadGateway)
		return
	}
	if status != http.StatusOK {
		status = relayStatus(status)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	w.WriteHeader(status)
	_, _ = io.Copy(w, resp.Body)
}

// handleNetworkCapture starts a bounded packet capture.
// POST /v1/vms/{id}/network/capture.
func (s *Server) handleNetworkCapture(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(w, r) {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var session ebpfedge.CaptureSession
	if err := json.Unmarshal(body, &session); err != nil {
		http.Error(w, "invalid capture session", http.StatusBadRequest)
		return
	}
	data, err := s.Flux.StartCapture(r.Context(), r.PathValue("runtimeID"), session)
	if err != nil {
		writeFluxError(w, "network capture", err)
		return
	}
	if len(data) == 0 {
		data = body
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
