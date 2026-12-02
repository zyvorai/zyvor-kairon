// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// confirmReady says whether the text typed into a typed-name confirmation
// matches the resource name. Surrounding whitespace is forgiven (a pasted
// name often carries it); case is not.
export function confirmReady(typed: string, expected?: string): boolean {
  if (expected === undefined || expected === '') return true;
  return typed.trim() === expected;
}
