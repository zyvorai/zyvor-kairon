// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/zyvorai/kairon/internal/kaironctl/style"
	"github.com/zyvorai/kairon/internal/kube"
)

func resourceName(s string) string {
	s = strings.ToLower(s)
	s = invalidResourceName.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 63 {
		s = strings.TrimRight(s[:63], "-")
	}
	return s
}

func okf(format string, args ...any) {
	fmt.Println(style.Success(os.Stdout, format, args...))
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "Error:", friendlyError(err))
	os.Exit(1)
}

// friendlyError replaces the raw API-server JSON in an APIError with the
// Status message it carries, so `Error: machine/x: kubernetes GET /apis/...:
// HTTP 404: {"kind":"Status",...}` reads `Error: machine/x: machines.kairon.zyvor.dev
// "x" not found (HTTP 404)`. Anything else is returned unchanged.
func friendlyError(err error) string {
	var ae *kube.APIError
	if !errors.As(err, &ae) {
		return err.Error()
	}
	var st struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(ae.Body), &st) != nil || st.Message == "" {
		return err.Error()
	}
	return strings.Replace(err.Error(), ae.Error(), fmt.Sprintf("%s (HTTP %d)", st.Message, ae.StatusCode), 1)
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
