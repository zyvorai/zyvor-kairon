// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// status.resourceUsage.memoryBytes is the VM cgroup's memory.current on the
// node: hypervisor overhead and reclaimable page cache included, so it can
// exceed the guest's size. It says nothing about use inside the guest.
export const HOST_MEMORY_NOTE = "Host memory charged to the VM, including hypervisor overhead and page cache. Not the guest's own usage, and it can exceed the guest's size.";
