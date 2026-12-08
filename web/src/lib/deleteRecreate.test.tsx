// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it, vi } from 'vitest';
import MachineProblems from '../components/MachineProblems';
import type { Machine } from '../types';
import { markDoomed } from './deletion';
import { PATH_CHOICE } from './imageChoices';
import { machineProblems } from './problems';
import { neverGotRuntime, recreateBlock, recreatePlan } from './recreate';

// Node 22 has no sessionStorage.
vi.stubGlobal('sessionStorage', { getItem: () => null, setItem: () => {}, removeItem: () => {} });

const failed = (status: object = {}, spec: object = {}, metadata: object = {}): Machine =>
  ({
    metadata: { name: 'db', namespace: 'default', creationTimestamp: 't1', ...metadata },
    spec: { image: { path: '/images/missing.qcow2' }, resources: { cpu: '2', memory: '2Gi' }, runtime: { backend: 'qemu' }, network: { mode: 'user' }, powerState: 'Running', ...spec },
    status: { phase: 'Error', message: 'fluxvm POST /v1/vms: HTTP 400: base image does not exist', ...status },
  }) as Machine;

const html = (m: Machine) => renderToStaticMarkup(<MachineProblems machine={m} onChanged={() => {}} />);

describe('deleting', () => {
  it('marks an accepted delete on a list that predates it, but not a newer namesake', () => {
    const doomed = { 'default/db': { created: 't1', since: 'now' } };
    const key = (m: Machine) => `default/${m.metadata.name}`;
    expect(markDoomed([failed()], doomed, key)[0].metadata.deletionTimestamp).toBe('now');
    expect(markDoomed([failed({}, {}, { creationTimestamp: 't2' })], doomed, key)[0].metadata.deletionTimestamp).toBeUndefined();
  });

  it('says so in place of the old problem, keeping the last message', () => {
    const out = html(failed({}, {}, { deletionTimestamp: '2026-01-01T00:00:00Z' }));
    expect(out).toContain('Deleting…');
    expect(out).toContain('base image does not exist');
    expect(out).not.toContain('<button');
  });
});

describe('a Machine that could not be created', () => {
  it('offers recreate and delete', () => {
    expect(machineProblems(failed())[0].fixes).toEqual(['recreate', 'delete']);
    expect(html(failed())).toContain('Delete and recreate…');
  });

  it('offers neither once there has been a VM', () => {
    for (const status of [{ runtimeID: 'vm-1' }, { backend: 'qemu' }, { appliedVCPUs: 2 }, { hibernation: { runtimeID: 'x' } }]) {
      expect(neverGotRuntime(failed(status))).toBe(false);
      expect(machineProblems(failed(status))[0].fixes).toEqual([]);
    }
    expect(neverGotRuntime(failed({}, { serviceFabric: { services: [{ name: 'a', port: 1 }] } }))).toBe(false);
  });

  it('offers only delete for one something else owns', () => {
    const owned = failed({}, {}, { labels: { 'kairon.zyvor.dev/machineset': 'web' } });
    expect(recreateBlock(owned)).toContain('MachineSet web');
    expect(machineProblems(owned)[0].fixes).toEqual(['delete']);
  });

  it('prefills the form and loses nothing silently', () => {
    const plain = recreatePlan(failed({}, { nodeName: 'n1', guestAgent: {}, placement: {} }, { labels: { 'kairon.zyvor.dev/assigned-node': 'n1' } }));
    expect(plain.lost).toEqual([]);
    expect(plain.image).toEqual({ choice: PATH_CHOICE, path: '/images/missing.qcow2' });
    expect(plain.form).toMatchObject({ name: 'db', cpu: '2', memory: '2Gi', backend: 'qemu', network: 'user' });

    const rich = recreatePlan(
      failed(
        {},
        {
          volumes: [{ name: 'root', claimName: 'c' }],
          priority: 5,
          cloudInit: { sshAuthorizedKeys: ['a', 'b'], packages: ['nginx'] },
          network: { mode: 'bridge', bridge: 'br0', forwards: [{ hostPort: 2222, guestPort: 22 }, { hostPort: 8080, guestPort: 80 }] },
        },
        { labels: { app: 'db' } },
      ),
    );
    expect(rich.form).toMatchObject({ forward: '2222:22', sshAuthorizedKey: 'a', network: 'user' });
    for (const want of ['spec.volumes', 'spec.priority', 'spec.cloudInit.packages', 'spec.network.bridge', 'spec.network.mode (bridge)', '8080:80', '1 more SSH', 'labels app']) {
      expect(rich.lost.join('; ')).toContain(want);
    }
  });

  it('leaves an image it cannot express unpicked and says so', () => {
    const p = recreatePlan(failed({}, { image: { source: { httpURL: 'https://x/y' }, digest: 'sha256:1' } }));
    expect(p.image.choice).toBe('');
    expect(p.lost).toContain('spec.image.source');
  });
});
