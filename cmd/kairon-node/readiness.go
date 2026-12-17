// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import (
	"log/slog"

	"github.com/zyvorai/kairon/internal/fluxvm"
)

// readinessReporter says why the node is not ready. The readiness endpoint
// only answers true or false, so without this a FluxVM that is down or not
// ready leaves the pod NotReady with nothing in its log. It logs on change,
// not on every probe.
type readinessReporter struct{ last string }

func (r *readinessReporter) observe(log *slog.Logger, fluxURL string, err error) {
	var now string
	if err != nil {
		now = err.Error()
	}
	if now == r.last {
		return
	}
	r.last = now
	if err == nil {
		log.Info("FluxVM is ready", "url", fluxURL)
		return
	}
	if fluxvm.IsAuthError(err) {
		log.Warn("FluxVM rejected this node's credentials, so it reports NotReady; set --fluxvm-token-file to the token of an [[auth.tokens]] admin entry",
			"url", fluxURL, "error", err)
		return
	}
	log.Warn("FluxVM is not ready, so this node reports NotReady; check that the FluxVM service is running and that its /readyz answers 200",
		"url", fluxURL, "error", err)
}
