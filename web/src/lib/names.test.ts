// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { namesOf } from './names';

describe('namesOf', () => {
  it('returns distinct names in order', () => {
    expect(namesOf([{ metadata: { name: 'web-2' } }, { metadata: { name: 'db' } }, { metadata: { name: 'web-2' } }])).toEqual(['db', 'web-2']);
  });
  it('tolerates a missing list and items without a name', () => {
    expect(namesOf(null)).toEqual([]);
    expect(namesOf(undefined)).toEqual([]);
    expect(namesOf([{}, { metadata: {} }, { metadata: { name: '' } }, { metadata: { name: 'a' } }])).toEqual(['a']);
  });
});
