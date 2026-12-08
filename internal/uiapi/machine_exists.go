// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"fmt"
	"net/http"

	"github.com/zyvorai/kairon/internal/kube"
)

// writeMissingMachine refuses a create that names a Machine that does not
// exist, which would only leave a resource that fails. It reports whether it
// answered; any other lookup error is the caller's to handle.
func writeMissingMachine(w http.ResponseWriter, ns, name string, err error) bool {
	if !kube.IsNotFound(err) {
		return false
	}
	writeError(w, http.StatusNotFound, fmt.Sprintf("machine %s does not exist in namespace %s; nothing was created", name, ns))
	return true
}
