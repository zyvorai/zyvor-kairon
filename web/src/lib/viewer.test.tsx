// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ReactElement } from 'react';
import { isViewer } from '../api';
import MachineActions from '../components/MachineActions';
import { HeaderPower, RowPower } from '../components/PowerControls';
import Assistant from '../pages/Assistant';
import Exports from '../pages/Exports';
import Machines from '../pages/Machines';
import Restores from '../pages/Restores';
import Snapshots from '../pages/Snapshots';
import type { Machine } from '../types';

const vm: Machine = {
  metadata: { name: 'web', namespace: 'default' },
  spec: { image: { path: '' }, resources: { cpu: '1', memory: '1Gi' }, nodeName: 'n1' },
  status: { phase: 'Running', runtimeID: 'rt' },
};
const noop = () => {};

function render(role: string, el: ReactElement, admin = false) {
  const values: Record<string, string> = { 'kairon-role': role, ...(admin ? { 'kairon-is-admin': 'true' } : {}) };
  vi.stubGlobal('localStorage', { getItem: (k: string) => values[k] ?? null, setItem: noop, removeItem: noop });
  vi.stubGlobal('window', { location: { hash: '' } });
  return renderToStaticMarkup(el);
}
afterEach(() => vi.unstubAllGlobals());

const writes: [string, ReactElement, string][] = [
  ['Machines', <Machines onMigrate={noop} onSnapshot={noop} />, 'New machine</button>'],
  ['Snapshots', <Snapshots prefillMachine="" onRestore={noop} />, 'Create snapshot'],
  ['Restores', <Restores prefillSnapshot="" />, 'Create restore'],
  ['Exports', <Exports />, 'Create export'],
  ['Assistant', <Assistant />, '>Ask</button>'],
  ['row power', <RowPower m={vm} onPower={noop} />, '<button'],
  ['header power', <HeaderPower m={vm} onPower={noop} />, '<button'],
  ['fork', <MachineActions namespace="default" name="web" running part="fork" />, '<button'],
];

describe('a viewer account', () => {
  it.each(writes)('gets no write control on %s', (_, el, control) => {
    expect(render('operator', el)).toContain(control);
    expect(render('viewer', el)).not.toContain(control);
  });
  it('is not one when the account is an admin, which the server does not limit', () => {
    render('viewer', <div />, true);
    expect(isViewer()).toBe(false);
  });
});
