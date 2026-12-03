// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { withLoadError } from './loadErrors';

describe('withLoadError', () => {
  it('records and clears each source on its own', () => {
    let e = withLoadError({}, 'pools', 'boom');
    e = withLoadError(e, 'claims', 'bang');
    expect(withLoadError(e, 'pools', '')).toEqual({ claims: 'bang' });
  });
  it('keeps the same object when nothing changes', () => {
    const e = { list: 'boom' };
    expect(withLoadError(e, 'list', 'boom')).toBe(e);
    const none = {};
    expect(withLoadError(none, 'list', '')).toBe(none);
  });
});
