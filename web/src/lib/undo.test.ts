// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, it, expect } from 'vitest';
import { losesDisk, stopBody, undoFor } from './undo';

describe('undoFor', () => {
  it('reverses pause, resume and stop', () => {
    expect(undoFor('pause')).toBe('resume');
    expect(undoFor('resume')).toBe('pause');
    expect(undoFor('stop')).toBe('start');
  });
  it('has no one-click reverse for start or halt', () => {
    expect(undoFor('start')).toBeUndefined();
    expect(undoFor('halt')).toBeUndefined();
  });
});

describe('stop warning', () => {
  it('knows which machines lose their disk', () => {
    expect(losesDisk({ spec: {} })).toBe(false);
    expect(losesDisk({ spec: { volumes: [], image: { onStop: 'Discard' } } })).toBe(true);
    expect(losesDisk({ spec: { ttlSeconds: 60 } })).toBe(true);
    expect(losesDisk({ spec: { volumes: [{}] } })).toBe(false);
    expect(losesDisk(undefined)).toBe(false);
  });
  it('mentions the disk only when something is lost', () => {
    expect(stopBody(0)).toBe('The guest is shut down.');
    expect(stopBody(1)).toContain('Use Halt to keep the disk.');
    expect(stopBody(2)).toContain('2 machines that discard their disk');
  });
});
