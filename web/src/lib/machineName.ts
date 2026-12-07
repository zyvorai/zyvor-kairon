// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

const DNS_LABEL = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/;

// machineNameError mirrors the rule kaironctl create applies to a Machine name.
// An empty name is left to the field's own "required".
export function machineNameError(name: string): string {
  if (!name || (name.length <= 63 && DNS_LABEL.test(name))) return '';
  return "Use lowercase letters, digits and '-', start and end with a letter or digit, at most 63 characters.";
}
