// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// What the guest-agent controls need, checked before a request can be refused.

import { Machine } from '../types';

// qgaBlock mirrors requireQGAAccess (internal/uiapi/qgadiag.go), or is ''.
export function qgaBlock(m: Machine): string {
  if (!m.spec.guestAgent?.enabled) return 'The guest agent is not turned on for this Machine (spec.guestAgent.enabled).';
  if (m.status?.phase !== 'Running') return 'The Machine must be Running.';
  return '';
}

// agentExecBlock mirrors requireGuestFileAccess (internal/uiapi/agentfile.go).
// The phase is not checked: that route wakes a sleeping Machine itself.
export function agentExecBlock(m: Machine): string {
  return m.spec.guestAgent?.console ? '' : 'The guest agent console is not turned on for this Machine (spec.guestAgent.console).';
}

// guestFamily is what the Machine's image names say about its guest OS. A
// Machine does not record its OS, so this only answers 'windows' or 'linux'
// when an image name, path or URL says so, and 'unknown' otherwise.
export function guestFamily(m: Machine): 'windows' | 'linux' | 'unknown' {
  const i = m.spec.image;
  const text = [i?.imageRef, i?.catalogName, i?.path, i?.source?.oci, i?.source?.httpURL]
    .filter(Boolean)
    .join(' ')
    .toLowerCase();
  if (/windows|\bwin(dows)?[-_ .]?\d|\bwin(10|11|2k\d+)|server[-_]?20\d\d/.test(text)) return 'windows';
  if (/ubuntu|debian|fedora|alma|rocky|centos|rhel|alpine|suse|arch|linux|flatcar|talos|nixos|cirros/.test(text)) return 'linux';
  return 'unknown';
}

// Same rules as firewallRuleNameRE and the port check on the server.
const RULE_NAME = /^[A-Za-z0-9][A-Za-z0-9 ._()-]{0,63}$/;

export function ruleNameError(name: string): string {
  return !name || RULE_NAME.test(name) ? '' : 'Use 1-64 letters, digits, spaces or . _ - ( ), starting with a letter or digit.';
}

export function portError(port: string): string {
  if (!port) return '';
  const n = Number(port);
  return /^\d+$/.test(port) && n >= 1 && n <= 65535 ? '' : 'Port must be a whole number from 1 to 65535.';
}
