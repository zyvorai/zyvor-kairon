// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { expect, it } from 'vitest';
import { parseFileMode } from './fileMode';

it('rejects what parseInt would silently accept', () => {
  expect([parseFileMode(''), parseFileMode('644'), parseFileMode('0755')]).toEqual([undefined, 0o644, 0o755]);
  expect([parseFileMode('rw'), parseFileMode('648'), parseFileMode('6'), parseFileMode('644x')]).toEqual([null, null, null, null]);
});
