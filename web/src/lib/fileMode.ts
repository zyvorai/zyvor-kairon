// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

/** An octal file mode as typed: undefined when empty, null when invalid. */
export function parseFileMode(raw: string): number | undefined | null {
  const s = raw.trim();
  if (!s) return undefined;
  return /^[0-7]{3,4}$/.test(s) ? parseInt(s, 8) : null;
}
