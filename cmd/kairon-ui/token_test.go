// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The shared token reaches the server from $KAIRON_UI_TOKEN (the chart and
// deploy/ui.yaml set only that), and an explicit -token wins over it.
func TestSharedTokenFromEnvironment(t *testing.T) {
	if args := os.Getenv("KAIRON_TOKEN_HELPER"); args != "" {
		os.Args = append([]string{"kairon-ui"}, strings.Fields(args)...)
		main()
		return
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer api.Close()

	const fromEnv, fromFlag = "env-token-not-real", "flag-token-not-real"
	for _, tc := range []struct {
		name, flags, accepted, refused string
	}{
		{"environment", "", fromEnv, fromFlag},
		{"flag wins", "-token=" + fromFlag, fromFlag, fromEnv},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := l.Addr().String()
			_ = l.Close()

			var out bytes.Buffer
			cmd := exec.Command(os.Args[0], "-test.run=^TestSharedTokenFromEnvironment$")
			cmd.Env = []string{
				"KAIRON_TOKEN_HELPER=" + strings.TrimSpace("-insecure-http -listen="+addr+" "+tc.flags),
				"KAIRON_UI_TOKEN=" + fromEnv,
				"KAIRON_KUBE_URL=" + api.URL,
				"HOME=" + t.TempDir(),
			}
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan struct{})
			go func() { _ = cmd.Wait(); close(exited) }()
			defer func() { _ = cmd.Process.Kill(); <-exited }()

			status := func(token string) (int, error) {
				req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/api/v1/machines", nil)
				if err != nil {
					return 0, err
				}
				req.Header.Set("Authorization", "Bearer "+token)
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					return 0, err
				}
				_ = res.Body.Close()
				return res.StatusCode, nil
			}
			deadline := time.After(30 * time.Second)
			for {
				code, err := status(tc.accepted)
				if err == nil {
					if code != http.StatusOK {
						t.Fatalf("expected token: status %d, want 200", code)
					}
					break
				}
				select {
				case <-exited:
					t.Fatalf("kairon-ui exited:\n%s", out.String())
				case <-deadline:
					t.Fatalf("kairon-ui did not listen: %v", err)
				case <-time.After(50 * time.Millisecond):
				}
			}
			if code, err := status(tc.refused); err != nil || code != http.StatusUnauthorized {
				t.Fatalf("other token: status %d, err %v, want 401", code, err)
			}
		})
	}
}
