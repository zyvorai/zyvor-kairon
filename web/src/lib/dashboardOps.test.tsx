// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Machine } from '../types';
import GuestFreeze from '../components/GuestFreeze';
import { DangerPower, HeaderPower, RowPower } from '../components/PowerControls';
import PowerCycle from '../components/PowerCycle';
import { suspendQuestion, SuspendedNotice } from '../components/ProcessSuspend';
import { forwardRows, forwardsBlock, portForwardQuestion } from './forwards';
import { freezeState, FS_FREEZE_UNTIL, FS_FROZEN } from './guestFreeze';
import { settle } from './powerPending';
import { controlBlock, hibernationBlock, machineProblems } from './problems';
import { markRestartSent, RESTART_REQUESTED, restartState } from './restartPending';

type Status = NonNullable<Machine['status']>;
const vm = (over: { name?: string; annotations?: Record<string, string>; spec?: Partial<Machine['spec']>; status?: Partial<Status> } = {}): Machine => ({
  metadata: { name: over.name ?? 'web', namespace: 'default', annotations: over.annotations },
  spec: { image: { path: '' }, resources: { cpu: '1', memory: '1Gi' }, nodeName: 'n1', ...over.spec },
  status: { phase: 'Running', runtimeID: 'rt', ...over.status },
});
const html = renderToStaticMarkup;
const noop = () => {};

// Node has no sessionStorage; these render as an administrator.
beforeEach(() => vi.stubGlobal('sessionStorage', { getItem: (k: string) => (k === 'kairon-is-admin' ? 'true' : null) }));
afterEach(() => vi.unstubAllGlobals());

describe('guest filesystem freeze', () => {
  const now = Date.parse('2026-01-01T00:00:00Z');
  const later = '2026-01-01T00:05:00Z';
  const state = (a: Record<string, string>) => freezeState(vm({ annotations: a }), now).state;
  it('is frozen only once the node confirms it', () => {
    expect(state({})).toBe('thawed');
    expect(state({ [FS_FREEZE_UNTIL]: later })).toBe('requested');
    expect(state({ [FS_FREEZE_UNTIL]: later, [FS_FROZEN]: 'x' })).toBe('frozen');
    expect(state({ [FS_FROZEN]: 'x' })).toBe('thawing');
    expect(state({ 'kairon.zyvor.dev/quiesce-request': 'snap' })).toBe('snapshot');
  });
  it('says nothing about a process suspend and explains why it is unavailable', () => {
    const out = html(<GuestFreeze machine={vm()} />);
    expect(out).toContain('<button disabled="">Freeze</button>');
    expect(out).toContain('The guest agent is not turned on');
  });
});

describe('VM process suspend', () => {
  it('warns that the VM stops responding and offers a thaw', () => {
    expect(suspendQuestion('web').body).toContain('stops responding');
    const out = html(<SuspendedNotice busy={false} error="" onThaw={noop} />);
    expect(out).toContain('The VM process is suspended');
    expect(out).toContain('>Thaw</button>');
  });
});

describe('a lost control channel', () => {
  const lost = vm({ status: { conditions: [{ type: 'RuntimeControllable', status: 'False', reason: 'ControlSocketMissing' }] } });
  it('disables what cannot work and keeps halt', () => {
    expect(controlBlock(lost)).toContain('power-cycled');
    expect(html(<HeaderPower m={lost} onPower={noop} />)).toMatch(/<button disabled="" title="[^"]*">Pause/);
    const danger = html(<DangerPower m={lost} onPower={noop} />);
    expect(danger).toContain('<button>Halt</button>');
    expect(danger).toMatch(/<button disabled="" title="[^"]*">Hibernate/);
    expect(html(<RowPower m={{ ...lost, status: { ...lost.status, phase: 'Paused' } }} onPower={noop} />)).toContain('disabled=""');
  });
  it('blocks nothing for another runtime error or a healthy VM', () => {
    expect(controlBlock(vm({ status: { conditions: [{ type: 'RuntimeControllable', status: 'False', reason: 'RuntimeError' }] } }))).toBe('');
    expect(html(<HeaderPower m={vm()} onPower={noop} />)).toBe('<button>Pause</button>');
  });
});

describe('failed hibernate', () => {
  const failed = vm({
    spec: { powerState: 'Hibernated' },
    status: { conditions: [{ type: 'Hibernated', status: 'False', reason: 'HibernateFailed', message: 'hibernate failed: VM has hot-plugged CPUs' }] },
  });
  it('ends the pending action', () => {
    const r = settle({ 'default/web': { action: 'hibernate', from: 'Running', since: 0, after: 1 } }, new Map([['default/web', failed]]), 2);
    expect(r).toEqual({ next: {}, done: [] });
  });
  it('offers cancel, power-cycle and halt, and says what a restart will not fix', () => {
    const p = machineProblems(failed).find((x) => x.key === 'hibernate')!;
    expect(p.fixes).toEqual(['cancel-hibernate', 'cancel-power-cycle', 'halt']);
    expect(p.plain).toContain('adds them again after the restart');
    expect(html(<DangerPower m={failed} onPower={noop} />)).toContain('<button>Halt</button>');
    expect(hibernationBlock(failed)).toContain('Cancel it first');
  });
  it('disappears once cancelled', () => {
    expect(machineProblems({ ...failed, spec: { ...failed.spec, powerState: 'Running' } }).map((p) => p.key)).not.toContain('hibernate');
  });
  it('is refused up front for a hot-plugged VM', () => {
    const hot = vm({ status: { conditions: [{ type: 'HibernationSupported', status: 'False', reason: 'HotPlugged' }] } });
    expect(hibernationBlock(hot)).toContain('hot-added');
    expect(html(<DangerPower m={hot} onPower={noop} />)).toMatch(/<button disabled="" title="[^"]*">Hibernate/);
  });
});

describe('power-cycle pending', () => {
  const asked = '2026-01-01T00:00:00.123456789Z';
  const at = Date.parse('2026-01-01T00:00:10Z');
  const m = (last?: string) => vm({ name: 'p', annotations: { [RESTART_REQUESTED]: asked }, status: { lastRestartRequest: last } });
  it('lasts until the node records the request', () => {
    expect(restartState(m(), at)).toBe('pending');
    expect(restartState(m('older'), at)).toBe('pending');
    expect(restartState(m(asked), at)).toBe('');
    expect(restartState(m(), at + 600_000)).toBe('slow');
  });
  it('covers the gap before the list shows the request', () => {
    const before = vm({ name: 'q' });
    markRestartSent(before, at);
    expect(restartState(before, at + 1000)).toBe('pending');
    expect(restartState(before, at + 60_000)).toBe('');
  });
  it('disables the button without claiming completion', () => {
    const now = vm({ name: 'r', annotations: { [RESTART_REQUESTED]: new Date().toISOString() } });
    const out = html(<PowerCycle machine={now} consoleEnabled onChanged={noop} />);
    expect(out).toMatch(/<button disabled="">Power-cycle requested…/);
    expect(out).toContain('has not restarted the VM yet');
  });
});

describe('port forwards', () => {
  const f = (hostPort: number) => ({ hostPort, guestPort: 22 });
  it('compares spec with what the node has open', () => {
    const rows = forwardRows(vm({ spec: { network: { forwards: [f(2222), f(2300)] } }, status: { appliedForwardsRecorded: true, appliedForwards: [f(2222), f(2400)] } }));
    expect(rows.map((r) => [r.hostPort, r.requested, r.state])).toEqual([
      [2222, true, 'open on the node'],
      [2300, true, 'requested, not open yet'],
      [2400, false, 'removal requested, still open'],
    ]);
  });
  it('says where the port opens', () => {
    expect(portForwardQuestion('add', 'web', { hostPort: 2222, guestPort: 22, protocol: 'tcp' }).body).toContain('all of its network interfaces');
    expect(forwardsBlock(vm({ spec: { network: { mode: 'tap' } } }))).toContain('user-mode');
    expect(forwardsBlock(vm())).toBe('');
  });
});
