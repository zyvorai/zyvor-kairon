// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
)

// dummyPW is a placeholder, never a real credential.
const dummyPW = "dummy-pw-for-tests"

type fakeAPI struct {
	created   time.Time
	data      map[string]string // key -> plain value; nil means no Secret
	patched   map[string]any
	restarted bool
	failApps  bool
}

func (f *fakeAPI) server(t *testing.T) *kube.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/secrets/kairon-ui-session"):
			if f.data == nil {
				http.Error(w, `{"reason":"NotFound"}`, http.StatusNotFound)
				return
			}
			enc := map[string]string{}
			for k, v := range f.data {
				enc[k] = base64.StdEncoding.EncodeToString([]byte(v))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"metadata": map[string]any{"creationTimestamp": f.created.Format(time.RFC3339)},
				"data":     enc,
			})
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/secrets/kairon-ui-session"):
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &f.patched)
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/deployments/kairon-ui"):
			if f.failApps {
				http.Error(w, `{"reason":"Forbidden"}`, http.StatusForbidden)
				return
			}
			f.restarted = true
			_, _ = w.Write([]byte(`{}`))
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	return &kube.Client{BaseURL: srv.URL, HTTP: srv.Client()}
}

func TestRandomPasswordShapeAndUniqueness(t *testing.T) {
	a, err := randomPassword()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := randomPassword()
	if len(a) != passwordLength || a == b {
		t.Fatalf("length %d or repeated value", len(a))
	}
	if strings.ContainsAny(a, "0O1lI") {
		t.Fatalf("look-alike character in %q", a)
	}
}

func TestResetUIPasswordPatchesSecretAndRestarts(t *testing.T) {
	f := &fakeAPI{created: time.Now(), data: map[string]string{uiAdminPasswordKey: dummyPW, "sessionSecret": "s"}}
	kc := f.server(t)
	pw, err := resetUIPassword(context.Background(), kc, "kairon-system", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if pw == dummyPW || len(pw) != passwordLength {
		t.Fatalf("password not regenerated: %d chars", len(pw))
	}
	got := f.patched["data"].(map[string]any)
	if len(got) != 1 {
		t.Fatalf("patch must touch only the password key, got %v", got)
	}
	dec, _ := base64.StdEncoding.DecodeString(got[uiAdminPasswordKey].(string))
	if string(dec) != pw || !f.restarted {
		t.Fatalf("secret not updated to the returned value or no restart (restarted=%v)", f.restarted)
	}
}

func TestResetUIPasswordRefusals(t *testing.T) {
	missing := &fakeAPI{}
	if _, err := resetUIPassword(context.Background(), missing.server(t), "ns1", time.Now()); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing secret: %v", err)
	}
	named := &fakeAPI{created: time.Now(), data: map[string]string{"sessionSecret": "s"}}
	if _, err := resetUIPassword(context.Background(), named.server(t), "kairon-system", time.Now()); err == nil || named.patched != nil {
		t.Fatalf("an install without the built-in admin must be refused untouched: %v", err)
	}
	denied := &fakeAPI{created: time.Now(), data: map[string]string{uiAdminPasswordKey: dummyPW}, failApps: true}
	_, err := resetUIPassword(context.Background(), denied.server(t), "kairon-system", time.Now())
	if err == nil || !strings.Contains(err.Error(), "restart it yourself") {
		t.Fatalf("restart failure must say how to finish: %v", err)
	}
}

func TestAnnounceFirstInstallPrintsOnceAndSaves(t *testing.T) {
	f := &fakeAPI{created: time.Now().Add(-time.Minute), data: map[string]string{uiAdminPasswordKey: dummyPW}}
	kc := f.server(t)
	path := filepath.Join(t.TempDir(), credentialsFileName)

	var out bytes.Buffer
	announceDashboardCredentials(context.Background(), kc, &out, "kairon-system", path, time.Now())
	if !strings.Contains(out.String(), dummyPW) || !strings.Contains(out.String(), "Save this now") {
		t.Fatalf("first install must show the password once:\n%s", out.String())
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("credentials file: %v mode %v", err, st)
	}
	body, _ := os.ReadFile(path)
	if !strings.Contains(string(body), dummyPW) || !strings.Contains(string(body), "admin") {
		t.Fatal("saved file lacks the sign-in")
	}

	out.Reset()
	announceDashboardCredentials(context.Background(), kc, &out, "kairon-system", path, time.Now())
	if strings.Contains(out.String(), dummyPW) || !strings.Contains(out.String(), path) || !strings.Contains(out.String(), "reset-password") {
		t.Fatalf("a re-run must not reprint, only point at the file and the reset:\n%s", out.String())
	}
}

func TestAnnounceOldSecretNeverPrints(t *testing.T) {
	f := &fakeAPI{created: time.Now().Add(-48 * time.Hour), data: map[string]string{uiAdminPasswordKey: dummyPW}}
	var out bytes.Buffer
	path := filepath.Join(t.TempDir(), credentialsFileName)
	announceDashboardCredentials(context.Background(), f.server(t), &out, "kairon-system", path, time.Now())
	if strings.Contains(out.String(), dummyPW) || !strings.Contains(out.String(), "reset-password") {
		t.Fatalf("unexpected output:\n%s", out.String())
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("must not write a credentials file for an old secret")
	}
}

func TestAnnounceSilentWithoutBuiltInAdmin(t *testing.T) {
	f := &fakeAPI{created: time.Now(), data: map[string]string{"sessionSecret": "s"}}
	var out bytes.Buffer
	announceDashboardCredentials(context.Background(), f.server(t), &out, "kairon-system", "", time.Now())
	if out.Len() != 0 {
		t.Fatalf("expected no output, got %q", out.String())
	}
}

func TestWriteCredentialsFileReplaceKeepsMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), credentialsFileName)
	if _, err := writeCredentialsFile(path, "old", false); err != nil {
		t.Fatal(err)
	}
	if ok, _ := writeCredentialsFile(path, "ignored", false); ok {
		t.Fatal("create-only must not overwrite")
	}
	if _, err := writeCredentialsFile(path, "new", true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	st, _ := os.Stat(path)
	if string(b) != "new" || st.Mode().Perm() != 0o600 {
		t.Fatalf("content %q mode %v", b, st.Mode())
	}
}
