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
