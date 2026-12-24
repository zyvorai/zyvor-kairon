// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"fmt"
	"slices"
	"strings"

	"github.com/zyvorai/kairon/internal/model"
)

// ContainerMountAllowlist is which host paths Machines of each namespace may
// bind into a native container on this node (spec.sandbox.oci.mounts). The
// key "*" applies to every namespace. Nil or empty refuses every bind mount.
//
// A source must equal a listed path, not merely lie under one: a container
// with a writable mount can put a symbolic link below it, and FluxVM follows
// links before checking its own, node-wide mount_roots, so a later mount of a
// sub-path could reach another namespace's directory. For the same reason no
// listed path may lie inside another.
type ContainerMountAllowlist map[string][]string

// ParseContainerMountAllowlist reads "namespace=/path[,namespace=/path...]".
func ParseContainerMountAllowlist(raw string) (ContainerMountAllowlist, error) {
	out := ContainerMountAllowlist{}
	var all []string
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		ns, p, ok := strings.Cut(entry, "=")
		if !ok || ns == "" || !model.CleanHostPath(p) {
			return nil, fmt.Errorf("container mount entry %q must be NAMESPACE=/absolute/path (or *=/absolute/path), below / and without .. or a trailing slash", entry)
		}
		for _, other := range all {
			if strings.HasPrefix(p, other+"/") || strings.HasPrefix(other, p+"/") {
				return nil, fmt.Errorf("container mount paths %q and %q are nested: a writable mount of the outer one could redirect the inner one", other, p)
			}
		}
		all = append(all, p)
		out[ns] = append(out[ns], p)
	}
	return out, nil
}

// checkContainerMounts refuses bind mounts this node does not allow for the
// Machine's namespace. It runs on the node because the admission webhook is
// optional and does not know a node's list.
func (a *Agent) checkContainerMounts(m model.Machine) error {
	if m.Spec.Sandbox == nil || m.Spec.Sandbox.OCI == nil || len(m.Spec.Sandbox.OCI.Mounts) == 0 {
		return nil
	}
	if err := model.ValidateSandboxOCI(m.Spec); err != nil {
		return err
	}
	ns := m.Namespace()
	for _, mount := range m.Spec.Sandbox.OCI.Mounts {
		if !slices.Contains(a.ContainerMounts[ns], mount.Source) && !slices.Contains(a.ContainerMounts["*"], mount.Source) {
			return fmt.Errorf("spec.sandbox.oci.mounts: node %s does not allow namespace %s to mount %q (kairon-node --container-mount-allow; Helm node.containerMountAllow)", a.NodeName, ns, mount.Source)
		}
	}
	return nil
}
