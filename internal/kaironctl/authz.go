// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// requireMachineAction applies the per-action permissions kairon-ui enforces
// with ui.auth.rbacActions to verbs that write to the Kubernetes API
// directly. Opt-in with KAIRON_RBAC_ACTIONS=true. It is a guard rail, not a
// boundary: whoever may patch machines can do the same with kubectl.
// Any one of the subresources is enough; a failed review refuses.
func requireMachineAction(ctx context.Context, kc *kube.Client, namespace, name string, subresources ...string) error {
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("KAIRON_RBAC_ACTIONS")), "true") {
		return nil
	}
	for _, sub := range subresources {
		st, err := kc.SelfSubjectAccessReview(ctx, model.ResourceAttributes{
			Group: "kairon.zyvor.dev", Resource: "machines", Subresource: sub,
			Verb: "update", Namespace: namespace, Name: name,
		})
		if err != nil {
			return fmt.Errorf("permission check for machines/%s failed: %w", sub, err)
		}
		if st.Allowed && !st.Denied {
			return nil
		}
	}
	return fmt.Errorf("you may not update machines/%s.kairon.zyvor.dev %s in namespace %s (KAIRON_RBAC_ACTIONS=true)",
		strings.Join(subresources, " or machines/"), name, namespace)
}

// powerSubresources names the permissions that allow asking for a powerState.
func powerSubresources(state string) []string {
	switch state {
	case "Running":
		return []string{"start", "resume"}
	case "Stopped":
		return []string{"stop"}
	case "Paused":
		return []string{"pause"}
	case "Halted":
		return []string{"halt"}
	case model.PowerStateHibernated:
		return []string{"hibernate"}
	}
	return []string{strings.ToLower(state)}
}
