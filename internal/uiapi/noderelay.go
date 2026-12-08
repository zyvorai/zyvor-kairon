// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"net/http"
	"strings"
	"unicode"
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
