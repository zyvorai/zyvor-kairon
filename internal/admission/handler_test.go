// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package admission

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func allowAll(*http.Request, *Request) Decision { return Decision{Allowed: true} }

func TestHandlerRejectsOversizedBody(t *testing.T) {
	h := Handler(nil, allowAll, nil)
	body := `{"request":{"uid":"u","pad":"` + strings.Repeat("a", MaxRequestBytes) + `"}}`
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/validate", strings.NewReader(body)))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("code=%d want 413", w.Code)
	}
}

func TestHandlerAdmitsNormalReview(t *testing.T) {
	h := Handler(nil, allowAll, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/validate", strings.NewReader(`{"request":{"uid":"u1"}}`)))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"allowed":true`) || !strings.Contains(w.Body.String(), `"u1"`) {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
}

func TestHandlerMalformedBodyStillDenied(t *testing.T) {
	h := Handler(nil, allowAll, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/validate", strings.NewReader(`{`)))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"allowed":false`) {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
}
