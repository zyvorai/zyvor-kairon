// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { checkpointUnavailable } from '../components/CheckpointInstead';
import MachineProblems, { fixConfirm } from '../components/MachineProblems';
import { softRebootBlock } from '../components/PowerCycle';
import { podCommands } from '../pages/System';
import type { Machine, MachineMigration } from '../types';
import type { Backup } from './backup';
import { parseSelector, policyRequest, EMPTY_POLICY } from './backupPolicy';
import { machineProblems, migrationAdvice, rowWarning } from './problems';
import { backupRetry } from './retry';

const machine = (status: Machine['status'], spec: Partial<Machine['spec']> = {}, annotations?: Record<string, string>): Machine => ({
  metadata: { name: 'db', namespace: 'prod', annotations },
  spec: { image: { path: '/i' }, resources: { cpu: '1', memory: '1Gi' }, nodeName: 'n1', ...spec },
  status: { nodeName: 'n1', runtimeID: 'r', ...status },
});
const socket = { type: 'RuntimeControllable', status: 'False', reason: 'ControlSocketMissing', message: 'QEMU control socket is missing: x' };

describe('machineProblems', () => {
  it('says nothing about a healthy Machine', () => {
    expect(machineProblems(machine({ phase: 'Running' }))).toEqual([]);
  });

  it('surfaces a lost control socket on a Running Machine and offers a power-cycle', () => {
    const m = machine({ phase: 'Running', conditions: [socket] });
    expect(rowWarning(m)).toBe('Needs a power-cycle');
    expect(machineProblems(m)[0].fixes).toEqual(['power-cycle']);
    const html = renderToStaticMarkup(<MachineProblems machine={m} onChanged={() => {}} />);
    expect(html).toContain('This VM must be power-cycled');
    expect(html).toContain('Power-cycle now');
    expect(String(fixConfirm('power-cycle', 'db')?.body)).toContain('without a clean shutdown');
  });

  it('offers halt, not restart, for a paused VM, and no checkpoint', () => {
    const m = machine({ phase: 'Paused', conditions: [socket] }, { powerState: 'Paused' });
    expect(machineProblems(m)[0].fixes).toEqual(['halt']);
    expect(checkpointUnavailable(m, { consoleEnabled: true, admin: true, viewer: false })).toContain('power-cycled');
  });

  it('explains a container that did not start', () => {
    expect(machineProblems(machine({ phase: 'Running', container: { initError: 'pull failed' } }))[0]).toMatchObject({ key: 'container-init', fixes: [] });
  });

  it('offers only fixes that can work', () => {
    expect(machineProblems(machine({ phase: 'Error', message: 'boom' }))[0].fixes).toEqual([]);
    const unreachable = machine({ phase: 'Running', conditions: [{ type: 'NodeUnreachable', status: 'True' }] });
    expect(machineProblems(unreachable)[0].fixes).toEqual([]);
    const blocked = { type: 'Ready', status: 'False', reason: 'ResumeBlocked' };
    expect(machineProblems(machine({ phase: 'Blocked', conditions: [blocked], hibernation: {} }))[0].fixes).toEqual(['discard-hibernation']);
    expect(machineProblems(machine({ phase: 'Blocked', conditions: [blocked] }))).toEqual([]);
    expect(machineProblems(machine({ phase: 'Running' }, {}, { 'kairon.zyvor.dev/health-restarts-exhausted': 'true' }))[0].fixes).toEqual(['rearm-health']);
    expect(machineProblems(machine({ phase: 'Halted' }))[0].fixes).toEqual(['resume']);
  });
});

describe('remedy gates', () => {
  it('explains why a checkpoint or soft reboot is not offered', () => {
    const m = machine({ phase: 'Running' });
    expect(checkpointUnavailable(m, { consoleEnabled: true, admin: true, viewer: false })).toBe('');
    expect(checkpointUnavailable(m, { consoleEnabled: true, admin: false, viewer: false })).toContain('administrator');
    expect(checkpointUnavailable(m, { consoleEnabled: true, admin: true, viewer: true })).toContain('read-only');
    expect(softRebootBlock(m, { consoleEnabled: true, admin: true })).toContain('guestAgent');
  });

  it('retries only backups the create route can express', () => {
    const b = (spec: Partial<Backup['spec']>) => ({ metadata: { name: 'b' }, spec: { machineName: 'db', ...spec } }) as Backup;
    expect(backupRetry(b({ quiesce: 'required' }))).toEqual({ quiesce: 'required' });
    expect(backupRetry(b({ target: { s3: { bucket: 'x' } }, policyName: 'p' }))).toEqual({ quiesce: 'auto', policy: 'p', mode: 'full' });
    expect(backupRetry(b({ target: { s3: { bucket: 'x' } } }))).toBeNull();
    expect(backupRetry(b({ atlas: {} }))).toBeNull();
  });

  it('does not offer a retry where hosts need inspection', () => {
    const mg = (message: string) => ({ metadata: { name: 'm' }, spec: { machineName: 'db', strategy: 'live' }, status: { phase: 'Failed', message } }) as MachineMigration;
    expect(migrationAdvice(mg('timeout'))).toMatchObject({ retry: true, cold: true });
    expect(migrationAdvice(mg('x; host-level inspection is required before reusing this Machine'))).toMatchObject({ retry: false, cold: false });
  });

  it('builds a backup policy request', () => {
    expect(parseSelector('tier=web, app=a')).toEqual({ tier: 'web', app: 'a' });
    expect(parseSelector('tier')).toBeNull();
    const body = policyRequest({ ...EMPTY_POLICY, name: 'p', selector: 'tier=web', endpoint: 'https://s3', bucket: 'b', credentialsSecretRef: 's' });
    expect(body.spec.target.s3).toEqual({ endpoint: 'https://s3', bucket: 'b', credentialsSecretRef: 's' });
    expect(body.spec).not.toHaveProperty('encryption');
  });

  it('gives kubectl commands for control-plane pods', () => {
    const pod = { namespace: 'kairon-system', name: 'kairon-node-x', phase: 'Running', ready: true, restarts: 0, component: 'kairon-node' };
    expect(podCommands(pod).restart).toBe('kubectl rollout restart -n kairon-system daemonset/kairon-node');
  });
});
