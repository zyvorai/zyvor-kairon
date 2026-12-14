// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import MachineOps from '../components/MachineOps';
import type { Machine } from '../types';
import { agentExecBlock, guestFamily, portError, qgaBlock, ruleNameError } from './guestAgent';

const vm = (guestAgent?: Machine['spec']['guestAgent'], phase = 'Running'): Machine => ({
  metadata: { name: 'a' },
  spec: { image: { path: '' }, resources: { cpu: '1', memory: '1Gi' }, guestAgent },
  status: { phase },
});

describe('guest agent gates', () => {
  it('says why in plain words', () => {
    expect(qgaBlock(vm())).toContain('not turned on');
    expect(qgaBlock(vm({ enabled: true }, 'Stopped'))).toContain('Running');
    expect(qgaBlock(vm({ enabled: true }))).toBe('');
    expect(agentExecBlock(vm({ enabled: true }))).toContain('spec.guestAgent.console');
    expect(agentExecBlock(vm({ console: true }, 'Hibernated'))).toBe('');
  });
});

describe('firewall rule input', () => {
  it('bounds the port', () => {
    expect(['', '1', '443', '65535'].map(portError)).toEqual(['', '', '', '']);
    for (const p of ['0', '65536', '99999', '-1', '1.5', '1e3']) expect(portError(p)).not.toBe('');
  });
  it('bounds the rule name like the server', () => {
    for (const n of ['', 'ssh', 'Remote Desktop (TCP-In)', 'a'.repeat(64)]) expect(ruleNameError(n)).toBe('');
    for (const n of [' ssh', "a'; x", '*', 'a’b', 'a'.repeat(65)]) expect(ruleNameError(n)).not.toBe('');
  });
});

describe('guest firewall form', () => {
  beforeEach(() => vi.stubGlobal('localStorage', { getItem: (k: string) => (k === 'kairon-is-admin' ? 'true' : null) }));
  afterEach(() => vi.unstubAllGlobals());
  const render = (qga: string) => renderToStaticMarkup(createElement(MachineOps, { namespace: 'd', name: 'a', part: 'network', qga }));
  it('is disabled with the reason when the agent cannot be reached', () => {
    const html = render(qgaBlock(vm()));
    expect(html).toContain('not turned on');
    expect(html).toContain('<fieldset class="plainfieldset" disabled="">');
    expect(render('')).toContain('<fieldset class="plainfieldset">');
  });
});

describe('guestFamily', () => {
  const img = (image: Partial<Machine['spec']['image']>) => ({ ...vm(), spec: { ...vm().spec, image: { path: '', ...image } } });
  it('reads the OS from the image names, and says unknown otherwise', () => {
    expect(guestFamily(img({ catalogName: 'ubuntu-24.04' }))).toBe('linux');
    expect(guestFamily(img({ path: '/images/ubuntu-noble.qcow2' }))).toBe('linux');
    expect(guestFamily(img({ imageRef: 'windows-server-2022' }))).toBe('windows');
    expect(guestFamily(img({ path: '/images/win11.qcow2' }))).toBe('windows');
    expect(guestFamily(img({ path: '/images/disk1.img' }))).toBe('unknown');
  });
});
