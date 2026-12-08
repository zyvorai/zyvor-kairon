// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agentplane

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// Every example the dashboard prefills must be accepted as it stands.
func TestDashboardSamplesAreAccepted(t *testing.T) {
	raw, err := os.ReadFile("../../web/src/lib/agentSamples.json")
	if err != nil {
		t.Fatal(err)
	}
	var samples map[string]json.RawMessage
	if err := json.Unmarshal(raw, &samples); err != nil {
		t.Fatal(err)
	}
	if len(samples) == 0 {
		t.Fatal("no samples")
	}
	h := Handler()
	for tool, body := range samples {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/agent/"+tool, bytes.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Errorf("%s: HTTP %d %s", tool, rec.Code, rec.Body.String())
		}
	}
}
