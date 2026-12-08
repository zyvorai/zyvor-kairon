// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import type { Machine } from '../types';
import { DangerPower, HeaderPower, RowPower } from '../components/PowerControls';
import { badgeClass } from './phase';
import { expire, isBusy, latestOnly, PendingPower, pendingLabel, POWER_TIMEOUT_MS, settle, shownPhase, slowNote } from './powerPending';

const vm = (phase: string, desired = 'Running', deleting = false): Machine => ({
  metadata: { name: 'a', deletionTimestamp: deleting ? '2026-01-01T00:00:00Z' : undefined },
  spec: { image: { path: '' }, resources: { cpu: '1', memory: '1Gi' }, powerState: desired },
  status: { phase },
});
const pause: PendingPower = { action: 'pause', from: 'Running', since: 0, after: 3 };
const list = (m?: Machine) => new Map(m ? [['ns/a', m]] : []);
const after = (m: Machine | undefined, request = 4, p = pause) => settle({ 'ns/a': p }, list(m), request);

describe('power transitions', () => {
  it('names each action', () => {
    const label = (action: PendingPower['action'], from = '') => pendingLabel({ action, from, since: 0 });
    expect([label('pause'), label('resume'), label('stop'), label('start'), label('halt'), label('hibernate')]).toEqual([
      'Pausing…', 'Resuming…', 'Stopping…', 'Starting…', 'Halting…', 'Hibernating…',
    ]);
    expect(label('start', 'Hibernated')).toBe('Resuming…');
    expect(badgeClass('Pausing…')).toBe('badge badge-progress');
  });
  it('shows the transition until the target phase, then reports it done', () => {
    expect(shownPhase(vm('Running'), pause)).toBe('Pausing…');
    expect(after(vm('Running', 'Paused')).next['ns/a']).toBe(pause);
    const r = after(vm('Paused', 'Paused'));
    expect(r.next).toEqual({});
    expect(r.done).toHaveLength(1);
  });
  it('ignores lists requested before the API accepted the action', () => {
    // Resume right after pause: the old list already says Running.
    const resume: PendingPower = { action: 'resume', from: 'Paused', since: 0, after: 3 };
    expect(after(vm('Running'), 3, resume).next['ns/a']).toBe(resume);
    expect(after(undefined, 2).next['ns/a']).toBe(pause);
    const inFlight: PendingPower = { action: 'pause', from: 'Running', since: 0 };
    expect(after(vm('Paused', 'Paused'), 99, inFlight).next['ns/a']).toBe(inFlight);
  });
  it('drops an action overtaken by failure, deletion or another request', () => {
    for (const m of [vm('Failed', 'Paused'), vm('Running', 'Paused', true), vm('Running', 'Stopped'), undefined]) {
      const r = after(m);
      expect(r.next).toEqual({});
      expect(r.done).toEqual([]);
    }
    // Starting a Failed machine: still Failed is not a new failure.
    const start: PendingPower = { action: 'start', from: 'Failed', since: 0, after: 3 };
    expect(after(vm('Failed'), 4, start).next['ns/a']).toBe(start);
  });
  it('gives the buttons back after the timeout and says why', () => {
    const all = { 'ns/a': pause };
    expect(expire(all, POWER_TIMEOUT_MS - 1)).toBe(all);
    const slow = expire(all, POWER_TIMEOUT_MS)['ns/a'];
    expect(isBusy(slow)).toBe(false);
    expect(slowNote(slow)).toContain('Pausing is taking longer than expected');
    expect(shownPhase(vm('Running'), slow)).toBe('Running');
    // Late success is still picked up.
    expect(after(vm('Paused', 'Paused'), 4, slow).done).toHaveLength(1);
  });
  it('discards a list response older than one already applied', () => {
    const l = latestOnly();
    const first = l.next();
    const second = l.next();
    expect(l.accept(second)).toBe(true);
    expect(l.accept(first)).toBe(false);
    expect(l.accept(l.next())).toBe(true);
  });
  it('lets Deleting win over a transition', () => {
    expect(shownPhase(vm('Running', 'Paused', true), pause)).toBe('Deleting…');
  });
});

describe('power controls', () => {
  const none = () => undefined;
  const html = (el: Parameters<typeof renderToStaticMarkup>[0]) => renderToStaticMarkup(el);

  it('disables the row, header and danger-zone actions while one is in progress', () => {
    const m = vm('Running', 'Paused');
    expect(html(<RowPower m={m} pending={pause} onPower={none} />)).toBe('<button class="sm" disabled="">Pausing…</button>');
    expect(html(<HeaderPower m={m} pending={pause} onPower={none} />)).toBe('<button disabled="">Pausing…</button>');
    const danger = html(<DangerPower m={m} pending={pause} onPower={none} />);
    expect(danger.match(/<button disabled="">/g)).toHaveLength(2);
    expect(danger).toContain('Pausing…');
  });
  it('offers the usual actions when idle or timed out', () => {
    for (const pending of [undefined, { ...pause, slow: true }]) {
      expect(html(<RowPower m={vm('Running')} pending={pending} onPower={none} />)).toBe('<button class="sm">Stop</button>');
      expect(html(<HeaderPower m={vm('Running')} pending={pending} onPower={none} />)).toBe('<button>Pause</button>');
      expect(html(<DangerPower m={vm('Running')} pending={pending} onPower={none} />)).toBe('<button>Halt</button><button>Hibernate</button>');
    }
    expect(html(<HeaderPower m={vm('Halted', 'Halted')} onPower={none} />)).toBe('<button>Resume</button>');
  });
  it('keeps the Deleting row button', () => {
    expect(html(<RowPower m={vm('Running', 'Running', true)} pending={pause} onPower={none} />)).toContain('Deleting…');
  });
});

describe('never-started Machine controls', () => {
  it('has Start in the row and the inspector header, not Resume', () => {
    for (const desired of ['Stopped', 'Halted', 'Hibernated']) {
      const props = { m: { ...vm('', desired), status: undefined }, onPower: () => {} };
      expect(renderToStaticMarkup(<RowPower {...props} />)).toContain('>Start<');
      expect(renderToStaticMarkup(<HeaderPower {...props} />)).toBe('<button>Start</button>');
    }
    expect(renderToStaticMarkup(<HeaderPower m={vm('Stopped', 'Stopped')} onPower={() => {}} />)).toBe('<button>Start</button>');
    expect(renderToStaticMarkup(<HeaderPower m={vm('Pending')} onPower={() => {}} />)).toBe('');
  });
});
