// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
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
	msg := ae.StatusMessage()
	if msg == ae.Body {
		return err.Error()
	}
	out := strings.Replace(err.Error(), ae.Error(), fmt.Sprintf("%s (HTTP %d)", msg, ae.StatusCode), 1)
	if h := apiErrorHint(ae.StatusCode, msg); h != "" {
		out += "\n  " + h
	}
	return out
}

// apiErrorHint is the next step for the API errors a newcomer hits most, or "".
func apiErrorHint(code int, msg string) string {
	switch code {
	case 401:
		return "The cluster rejected your credentials. Check your kubeconfig (KUBECONFIG, --kubeconfig, --context)."
	case 403:
		return "Your kubeconfig user is not allowed to do that. Ask a cluster admin for access."
	case 404:
		kind := notFoundKind(msg)
		if kind == "nodes" {
			return "Check the name: `kaironctl get nodes` lists what exists."
		}
		return "Check the name and the namespace: `kaironctl get " + kind + "` lists what exists (add -n NAMESPACE for another namespace)."
	case 409:
		if strings.Contains(msg, "already exists") {
			return "Pick another name, or delete the existing one first."
		}
	}
	return ""
}

// notFoundKind is the `kaironctl get` kind for the resource a 404 message names
// (`machinesnapshots.kairon.zyvor.dev "x" not found` -> machinesnapshots, `nodes "x" not found` -> nodes),
// machines when it is not recognisable.
func notFoundKind(msg string) string {
	first, _, _ := strings.Cut(msg, " ")
	if first == "nodes" {
		return "nodes"
	}
	res, group, ok := strings.Cut(first, ".")
	if !ok || res == "" || !strings.HasPrefix(group, "kairon.zyvor.dev") {
		return "machines"
	}
	return res
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// shortMessage is s on one line, cut to max runes with an ellipsis, for table cells.
func shortMessage(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

// uiURLHint follows every "KAIRON_UI_URL is not set" error: the value to set, and the two companions
// a newcomer otherwise has to find in the docs.
const uiURLHint = " (set it to the address of kairon-ui, for example `kubectl -n kairon-system port-forward svc/kairon-ui 18082:18082` " +
	"and KAIRON_UI_URL=https://127.0.0.1:18082, or the dashboard URL your administrator gave you; " +
	"add KAIRON_UI_CA for a self-signed certificate, and KAIRON_UI_TOKEN when kairon-ui requires sign-in: " +
	"ask your administrator for a token, kaironctl never prints it; see docs/CLI.md, \"Through kairon-ui\")"
