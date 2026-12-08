// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { CaptureList } from '../components/PacketCapture';
import { Capture, captureList, captureOutcome, captureSummary, captureSupport, captureToken, filterError, followCapture, secondsError } from './capture';

describe('capture form', () => {
  it('accepts 1 to 30 whole seconds', () => {
    for (const ok of ['1', '15', '30']) expect(secondsError(ok)).toBe('');
    for (const bad of ['', '0', '31', '2.5', '-1', 'x']) expect(secondsError(bad)).toMatch(/1 to 30/);
    expect(secondsError('0', 0)).toBe('');
  });
  it('limits the filter like FluxVM does', () => {
    expect(filterError('tcp port 443')).toBe('');
    expect(filterError('x'.repeat(513))).toMatch(/512 bytes/);
    expect(filterError('tcp\nport 1')).toMatch(/control/);
  });
  it('makes tokens FluxVM accepts', () => {
    expect(captureToken()).toMatch(/^[0-9a-f]{32}$/);
    expect(captureToken()).not.toBe(captureToken());
  });
});

describe('capture sessions', () => {
  const done: Capture = { token: 'aaaaaaaaaa', seconds: 5, state: 'done', startedUnix: 1 };
  const running: Capture = { token: 'bbbbbbbbbb', seconds: 5, filter: 'udp', state: 'running', startedUnix: 2 };
  it('lists newest first and describes each', () => {
    expect(captureList({ items: [done, running] }).map((c) => c.token)).toEqual([running.token, done.token]);
    expect(captureSummary(done)).toBe('5s, no filter: done, 0 packets');
    expect(captureSummary({ ...done, state: 'failed', error: 'syntax error' })).toContain('failed (syntax error)');
  });
  it('disables the download only while capturing', () => {
    const html = renderToStaticMarkup(<CaptureList captures={[running, done]} onDownload={() => {}} />);
    expect(html.match(/disabled=""/g)).toHaveLength(1);
  });
  it('never calls a failed capture started', () => {
    expect(captureOutcome({ ...done, state: 'failed', error: 'no such device' })).toEqual({ text: 'Capture failed: no such device', failed: true });
    expect(captureOutcome(undefined).failed).toBe(true);
    expect(captureOutcome({ ...done, state: 'interrupted' }).failed).toBe(true);
    expect(captureOutcome({ ...done, packets: 7 }).text).toContain('7 packets');
  });
});

describe('capture support', () => {
  it('reads FluxVM\'s report and treats its absence as unknown', () => {
    const support = { supported: false, filter: false, reason: 'VM is Stopped' };
    expect(captureSupport({ items: [], support })).toEqual(support);
    for (const answer of [undefined, [], { items: [] }, { support: {} }]) expect(captureSupport(answer)).toBeUndefined();
  });
  it('describes method, note and the newer states', () => {
    const c: Capture = { token: 'c', seconds: 5, state: 'interrupted', method: 'qemu-filter-dump', note: 'FluxVM restarted during the capture' };
    expect(captureSummary(c)).toBe('5s, no filter: interrupted, via qemu-filter-dump. Note: FluxVM restarted during the capture');
    expect(captureOutcome(c)).toEqual({ text: 'Capture was interrupted. Note: FluxVM restarted during the capture', failed: true });
    expect(captureOutcome({ ...c, state: 'done', packets: 2, note: 'cut at 20000 packets' }).text).toContain('cut at 20000');
    expect(captureOutcome({ ...c, state: 'expired' }).text).toContain('expired');
  });
  it('offers no download of an expired capture', () => {
    const html = renderToStaticMarkup(<CaptureList captures={[{ token: 'eeeeeeeeee', state: 'expired' }]} onDownload={() => {}} />);
    expect(html).toContain('disabled=""');
    expect(html).toContain('FluxVM deleted the file');
  });
});

describe('followCapture', () => {
  const clock = () => {
    let t = 0;
    return { now: () => t, sleep: async (ms: number) => void (t += ms) };
  };
  const session = (state: string): Capture => ({ token: 't', state });
  it('polls until the session stops running, riding out a failed list', async () => {
    const answers: (Capture[] | Error)[] = [[session('running')], new Error('blip'), [session('done')]];
    const left: number[] = [];
    const out = await followCapture({
      token: 't', seconds: 3, ...clock(), stopped: () => false, onTick: (_, s) => left.push(s),
      list: async () => {
        const a = answers.shift()!;
        if (a instanceof Error) throw a;
        return a;
      },
    });
    expect(out?.state).toBe('done');
    expect(left).toEqual([2, 1, 0]);
  });
  it('gives up on a session that never ends, and reports a list that never answers', async () => {
    const opts = { token: 't', seconds: 1, stopped: () => false, onTick: () => {} };
    expect((await followCapture({ ...opts, ...clock(), list: async () => [session('running')] }))?.state).toBe('running');
    await expect(followCapture({ ...opts, ...clock(), list: async () => Promise.reject(new Error('down')) })).rejects.toThrow('down');
  });
});
