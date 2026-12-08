// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// spec.priority is an int32.
export const PRIORITY_MIN = -2147483648;
export const PRIORITY_MAX = 2147483647;

// Why a typed priority cannot be saved, or '' when it can.
export function priorityError(raw: string): string {
  const n = Number(raw);
  if (raw.trim() === '' || !Number.isInteger(n)) return 'Priority must be a whole number';
  if (n < PRIORITY_MIN || n > PRIORITY_MAX) return `Priority must be between ${PRIORITY_MIN} and ${PRIORITY_MAX}`;
  return '';
}
