// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Telecom fields of the Machine create form: spec.topology, spec.resources.
// hugepages/cpuPinning and spec.devices. validateTelecom mirrors
// model.ValidateTopology (internal/model/nodetopology.go) for the fields the
// form offers, so mistakes show inline instead of as a webhook rejection.

export const TOPOLOGY_POLICIES = ['none', 'best-effort', 'restricted', 'single-numa-node'] as const;
export const HUGEPAGE_SIZES = ['2Mi', '1Gi'] as const;
export const DEVICE_CLASSES = ['gpu', 'nic', 'nvme', 'accelerator'] as const;

export interface DeviceRow {
  class: string;
  count: string;
  vendor: string;
  model: string;
  virtualFunction: boolean;
  sameNuma: boolean;
  samePcieRoot: boolean;
}

export interface TelecomForm {
  policy: string; // '' = unset (same as none)
  hugepages: boolean;
  hugepageSize: string; // '' = node default
  cpuPinning: boolean;
  devices: DeviceRow[];
}

export const EMPTY_TELECOM: TelecomForm = { policy: '', hugepages: false, hugepageSize: '', cpuPinning: false, devices: [] };

export const emptyDevice = (): DeviceRow => ({ class: 'nic', count: '1', vendor: '', model: '', virtualFunction: false, sameNuma: false, samePcieRoot: false });

const PCI_ID = /^[0-9a-f]{4}$/;
const VENDOR_IDS: Record<string, string> = { nvidia: '10de', amd: '1002', intel: '8086', mellanox: '15b3' };

export interface DeviceErrors {
  class?: string;
  count?: string;
  vendor?: string;
  model?: string;
}

export interface TelecomErrors {
  policy?: string;
  hugepageSize?: string;
  cpuPinning?: string;
  backend?: string;
  devices: Record<number, DeviceErrors>;
}

// isTelecomSet is true once any advanced field differs from the default, so
// the default form posts exactly what it did before.
export function isTelecomSet(t: TelecomForm): boolean {
  return !!t.policy || t.hugepages || !!t.hugepageSize || t.cpuPinning || t.devices.length > 0;
}

const deviceCount = (d: DeviceRow) => (d.count.trim() === '' ? 1 : Number(d.count));

export function validateTelecom(t: TelecomForm, backend: string): TelecomErrors {
  const e: TelecomErrors = { devices: {} };
  if (t.policy && !(TOPOLOGY_POLICIES as readonly string[]).includes(t.policy)) {
    e.policy = 'Policy must be none, best-effort, restricted or single-numa-node';
  }
  if (t.hugepageSize) {
    if (!(HUGEPAGE_SIZES as readonly string[]).includes(t.hugepageSize)) e.hugepageSize = 'Hugepage size must be 2Mi or 1Gi';
    else if (!t.hugepages) e.hugepageSize = 'Hugepage size needs hugepages enabled';
  }
  if (t.policy && t.policy !== 'none' && !t.cpuPinning) {
    e.cpuPinning = `Topology policy ${t.policy} needs CPU pinning`;
  }
  if (t.devices.length > 0 && backend !== '' && backend !== 'auto' && backend !== 'qemu') {
    e.backend = `Devices need the qemu backend, not ${backend}`;
  }
  t.devices.forEach((d, i) => {
    const de: DeviceErrors = {};
    if (!(DEVICE_CLASSES as readonly string[]).includes(d.class)) de.class = 'Class must be gpu, nic, nvme or accelerator';
    const n = deviceCount(d);
    if (!Number.isInteger(n) || n < 1 || n > 16) de.count = 'Count must be a whole number from 1 to 16';
    if (d.vendor && !PCI_ID.test(VENDOR_IDS[d.vendor] ?? d.vendor)) de.vendor = 'Vendor must be 4 hex digits or nvidia, amd, intel, mellanox';
    if (d.model && !PCI_ID.test(d.model)) de.model = 'Model must be a 4 hex digit PCI device ID';
    if (Object.keys(de).length) e.devices[i] = de;
  });
  return e;
}

export function hasTelecomErrors(e: TelecomErrors): boolean {
  return !!(e.policy || e.hugepageSize || e.cpuPinning || e.backend || Object.keys(e.devices).length);
}

// telecomBody is the part of the create request for the advanced fields; it
// is empty unless something was set. Devices are named after their class,
// with -N appended on repeats (as kaironctl create --device does).
export function telecomBody(t: TelecomForm): Record<string, unknown> {
  const body: Record<string, unknown> = {};
  if (t.policy || t.hugepageSize) {
    const topology: Record<string, string> = {};
    if (t.policy) topology.policy = t.policy;
    if (t.hugepageSize) topology.hugepageSize = t.hugepageSize;
    body.topology = topology;
  }
  if (t.hugepages) body.hugepages = true;
  if (t.cpuPinning) body.cpuPinning = true;
  if (t.devices.length) {
    const used: Record<string, number> = {};
    body.devices = t.devices.map((d) => {
      used[d.class] = (used[d.class] ?? 0) + 1;
      const out: Record<string, unknown> = { name: used[d.class] === 1 ? d.class : `${d.class}-${used[d.class]}`, class: d.class };
      const n = deviceCount(d);
      if (n !== 1) out.count = n;
      if (d.vendor) out.vendor = d.vendor;
      if (d.model) out.model = d.model;
      if (d.virtualFunction) out.virtualFunction = true;
      const alignment = [d.sameNuma && 'sameNuma', d.samePcieRoot && 'samePcieRoot'].filter(Boolean);
      if (alignment.length) out.alignment = alignment;
      return out;
    });
  }
  return body;
}
