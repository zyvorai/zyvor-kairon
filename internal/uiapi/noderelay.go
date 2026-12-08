// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/coder/websocket"
)

// nodeClient is the client for every request to kairon-node's relay. The
// console token opens all of the relay's routes, so a redirect is never
// followed: the caller's checks were made for the path it asked for only.
func nodeClient(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// nodeDialOptions is nodeClient for the relay's websocket routes.
func (s *Server) nodeDialOptions() *websocket.DialOptions {
	return &websocket.DialOptions{
		HTTPClient: nodeClient(s.nodeTransport()),
		HTTPHeader: http.Header{"Authorization": {"Bearer " + s.ConsoleToken}},
	}
}

// guestTarget reports whether port and rest, taken from the request URL, name a
// guest port and a path under it: no dot segment can climb out of the sandbox.
func guestTarget(port, rest string) bool {
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0 && !slices.ContainsFunc(strings.Split(rest, "/"), func(s string) bool { return s == "." || s == ".." })
}

// relaySegment reports whether s, taken from the request URL, is safe as one
// segment of a relay path: it cannot add segments, a query or a fragment.
func relaySegment(s string) bool {
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, `/\?#%`) {
		return false
	}
	return strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) < 0
}

// requireRelayName answers 400 for a {name} that relaySegment refuses.
func requireRelayName(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !relaySegment(r.PathValue("name")) {
			writeError(w, http.StatusBadRequest, "name must not contain spaces or / \\ ? # %")
			return
		}
		next(w, r)
	}
}
