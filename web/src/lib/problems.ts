// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// What is wrong with a Machine or a migration, in plain words, and which of
// the dashboard's own actions really help. Actions exist only where the
// server already has the route and permission; everything else is steps.

import type { Machine, MachineMigration } from '../types';
import { runtimeConfigError } from './hotplug';
import { isDeleting } from './machineState';
import { neverGotRuntime, recreateBlock } from './recreate';
import { CONTROL_SOCKET_SETUP, NODE_UNREACHABLE_SETUP, type Setup } from './setup';

export type FixId = 'power-cycle' | 'halt' | 'resume' | 'discard-hibernation' | 'rearm-health' | 'cancel-hibernate' | 'cancel-power-cycle' | 'recreate' | 'delete';

export interface Problem {
  key: string;
  severity: 'error' | 'warn' | 'info';
  title: string;
  plain: string;
  // The message Kairon or FluxVM recorded, verbatim.
  detail?: string;
  fixes: FixId[];
  // Machine tabs where the cause can be changed.
  tabs?: { tab: string; label: string }[];
  links?: { href: string; label: string }[];
  setup?: Setup;
  diagnose?: boolean;
}

// Mirror internal/model's names.
const SOCKET_MISSING = 'QEMU control socket is missing';
export const HEALTH_EXHAUSTED = 'kairon.zyvor.dev/health-restarts-exhausted';

const condition = (m: Machine, type: string) => m.status?.conditions?.find((c) => c.type === type);

export function controlSocketMissing(m: Machine): boolean {
  const c = condition(m, 'RuntimeControllable');
  if (c) return c.status === 'False' && c.reason === 'ControlSocketMissing';
  return !!m.status?.message?.startsWith(SOCKET_MISSING);
}

// canPowerCycle mirrors handleRestartMachine plus kairon-node, which only
// power-cycles a VM it sees running and wants running.
export const canPowerCycle = (m: Machine): boolean =>
  !isDeleting(m) && m.status?.phase === 'Running' && (m.spec.powerState || 'Running') === 'Running';

const live = (m: Machine) => m.status?.phase === 'Running' || m.status?.phase === 'Paused';

// controlBlock says why operations that need the hypervisor's control channel
// (pause, resume, hibernate, checkpoints, fork, hot-plug, migration) cannot
// work, or ''. Only a lost control socket is certain; another runtime error
// blocks nothing here.
export function controlBlock(m: Machine): string {
  if (!controlSocketMissing(m) || !(live(m) || m.status?.phase === 'Error')) return '';
  return 'The host lost the control channel to this VM, so this cannot work until it is power-cycled.';
}

// hibernateFailed: kairon-node gave up on the last hibernate request.
export function hibernateFailed(m: Machine): boolean {
  const c = condition(m, 'Hibernated');
  return condition(m, 'Ready')?.reason === 'HibernateRefused' || (c?.status === 'False' && c.reason === 'HibernateFailed');
}

const HOTPLUG_NOTE =
  'A VM that had CPUs, memory or network interfaces hot-added since it started cannot be hibernated. A power-cycle does not change that for added CPUs or memory, or for interfaces still listed, because Kairon adds them again after the restart; remove an added interface first.';

// hibernationBlock says why Hibernate would not work, or ''.
export function hibernationBlock(m: Machine): string {
  const control = controlBlock(m);
  if (control) return control;
  if (m.spec.powerState === 'Hibernated' && hibernateFailed(m)) return 'The last hibernate failed. Cancel it first (see the warning above).';
  if (m.status?.phase === 'Running' && condition(m, 'HibernationSupported')?.status === 'False') return HOTPLUG_NOTE;
  return '';
}

export function machineProblems(m: Machine): Problem[] {
  if (isDeleting(m)) return [];
  const out: Problem[] = [];
  const phase = m.status?.phase;
  const message = m.status?.message;
  const ready = condition(m, 'Ready');
  const socket = controlSocketMissing(m);

  const unreachable = condition(m, 'NodeUnreachable');
  if (unreachable?.status === 'True') {
    out.push({
      key: 'node-unreachable',
      severity: 'error',
      title: 'Its node cannot be reached',
      plain: `The phase "${phase || 'Unknown'}" is the last one the node reported. The VM may or may not still be running, and actions here have no effect until the node reports again.`,
      detail: unreachable.message,
      fixes: [],
      links: [{ href: '#/nodes', label: 'Nodes' }],
      setup: NODE_UNREACHABLE_SETUP,
    });
  }

  const control = condition(m, 'RuntimeControllable');
  if (socket && (live(m) || phase === 'Error')) {
    const paused = phase === 'Paused';
    out.push({
      key: 'control-socket',
      severity: 'error',
      title: 'This VM must be power-cycled',
      plain:
        'The VM process is still running, but the host lost the channel it controls it through. Pause, checkpoints, hot-plug, migration and a graceful stop can fail until a new VM process is started. ' +
        (paused
          ? 'It is paused, so it cannot be shut down from inside: halt it, then resume it.'
          : 'The cleanest way is to shut the guest down from inside it; Kairon then starts it again by itself.'),
      detail: control?.message || message,
      fixes: canPowerCycle(m) ? ['power-cycle'] : paused ? ['halt'] : [],
      setup: CONTROL_SOCKET_SETUP,
    });
  } else if (control?.status === 'False' && live(m)) {
    out.push({
      key: 'runtime-error',
      severity: 'warn',
      title: 'The hypervisor reports an error on this running VM',
      plain: 'The guest is still up, but some operations on it may fail. A power-cycle starts a new VM process; try it only if the error below affects you.',
      detail: control.message,
      fixes: canPowerCycle(m) ? ['power-cycle'] : [],
      diagnose: true,
    });
  }

  if (ready?.reason === 'ResumeBlocked' && m.status?.hibernation) {
    out.push({
      key: 'resume-blocked',
      severity: 'error',
      title: 'The hibernated state cannot be resumed',
      plain: 'Kairon will not start this Machine while the saved memory cannot be used. You can discard the saved memory and boot from disk, as after a power cut.',
      detail: ready.message || message,
      fixes: ['discard-hibernation'],
    });
  } else if (ready?.reason === 'IncomingRuntimeMissing') {
    out.push({
      key: 'incoming-missing',
      severity: 'error',
      title: 'The migrated VM is not on this node',
      plain: 'Kairon expected a VM handed over by a migration and will not start a second one, which could corrupt its disks. Check the migration before doing anything else.',
      detail: ready.message || message,
      fixes: [],
      links: [{ href: '#/migrations', label: 'Migrations' }],
      diagnose: true,
    });
  } else if (neverGotRuntime(m) && !socket) {
    const blocked = recreateBlock(m);
    out.push({
      key: 'create-failed',
      severity: 'error',
      title: 'This Machine could not be created',
      plain:
        'kairon-node retries by itself every few seconds, so if the cause is outside the definition (an image still missing on the node, for example) fixing it there is enough. ' +
        'The dashboard cannot edit the image or size of an existing Machine. It never got a VM, so there is no disk of its own to lose by deleting it; PersistentVolumeClaims are kept.' +
        (blocked ? ` ${blocked}` : ' "Delete and recreate…" opens the New machine form filled in from this one; nothing is deleted until you confirm there.'),
      detail: message || ready?.message,
      fixes: blocked ? ['delete'] : ['recreate', 'delete'],
      diagnose: true,
    });
  } else if (phase === 'Error' && !socket) {
    out.push({
      key: 'error',
      severity: 'error',
      title: 'Kairon could not apply the last change',
      plain: 'kairon-node retries by itself every few seconds, so there is nothing to press to retry. If the message does not change, fix what it names.',
      detail: message || ready?.message,
      fixes: [],
      diagnose: true,
    });
  }

  if (hibernateFailed(m) && m.spec.powerState === 'Hibernated') {
    const detail = condition(m, 'Hibernated')?.message || ready?.message;
    const hotplugged = condition(m, 'HibernationSupported')?.status === 'False' || !!detail?.includes('hot-plugged');
    out.push({
      key: 'hibernate',
      severity: 'error',
      title: 'Hibernation failed',
      plain:
        'The memory was not saved and Kairon does not retry by itself. Cancel hibernation to keep the VM running, or halt it to power it off without saving memory.' +
        (hotplugged ? ` ${HOTPLUG_NOTE}` : ''),
      detail,
      fixes: phase === 'Running' ? ['cancel-hibernate', 'cancel-power-cycle', 'halt'] : ['cancel-hibernate'],
    });
  }

  if (m.metadata.annotations?.[HEALTH_EXHAUSTED] === 'true') {
    out.push({
      key: 'health-exhausted',
      severity: 'warn',
      title: 'Automatic restarts have stopped',
      plain: 'The health check kept failing and the restart limit was reached. Once the cause is fixed, allow automatic restarts again. This does not restart the VM now.',
      fixes: ['rearm-health'],
      diagnose: true,
    });
  }

  const applyError = runtimeConfigError(m);
  if (applyError) {
    out.push({
      key: 'runtime-config',
      severity: 'warn',
      title: 'A change was not applied to the running VM',
      plain: 'The VM keeps running with its previous configuration. Detach or remove the item that fails, or fix what the message names; Kairon retries by itself.',
      detail: applyError,
      fixes: [],
      tabs: [
        { tab: 'disks', label: 'Disks' },
        { tab: 'network', label: 'Network' },
      ],
    });
  }

  const scheduled = condition(m, 'Scheduled');
  if (scheduled?.status === 'False' && (!phase || phase === 'Pending')) {
    out.push({
      key: 'unscheduled',
      severity: 'warn',
      title: 'Waiting to be placed on a node',
      plain:
        scheduled.reason === 'QuotaBlocked'
          ? 'A namespace quota is full. Delete a Machine you no longer need, or ask an administrator to raise the quota.'
          : 'No node can take it yet. Kairon retries by itself; the message says what is missing.',
      detail: scheduled.message || message,
      fixes: [],
      links: scheduled.reason === 'QuotaBlocked' ? [{ href: '#/quotas', label: 'Quotas' }] : [{ href: '#/nodes', label: 'Nodes' }],
      diagnose: true,
    });
  }

  const degraded: [string, string, string, string][] = [
    ['Valid', 'False', 'The Machine definition is invalid', 'Kairon does not act on it until the definition is corrected. The dashboard cannot edit this part; use kubectl edit machine.'],
    ['GatewayReady', 'False', 'Its gateway is not ready', 'Traffic through the gateway may not work. Kairon retries by itself.'],
    ['ForwardsPending', 'True', 'Port forwards are not active yet', 'Connections to the forwarded node ports fail until this clears.'],
    ['StoragePaths', 'False', 'Storage paths are degraded', 'The disk still works on fewer paths. Check the storage network and target.'],
  ];
  for (const [type, status, title, plain] of degraded) {
    const c = condition(m, type);
    if (c?.status === status) out.push({ key: type, severity: 'warn', title, plain, detail: c.message || c.reason, fixes: [] });
  }

  const initError = m.status?.container?.initError;
  if (initError) {
    out.push({ key: 'container-init', severity: 'warn', title: 'The container did not start', plain: 'The VM is up but its container setup failed. The message says why; the dashboard cannot change the container definition.', detail: initError, fixes: [], diagnose: true });
  }

  if (phase === 'Halted' && !out.length) {
    out.push({
      key: 'halted',
      severity: 'info',
      title: 'Halted',
      plain: 'It is powered off and its disks and definition are kept. Resume boots it again.',
      detail: message,
      fixes: ['resume'],
    });
  }
  return out;
}

// rowWarning is the short note beside the phase in the Machines table.
export function rowWarning(m: Machine): string {
  const p = machineProblems(m);
  const has = (key: string) => p.find((x) => x.key === key);
  if (has('node-unreachable')) return 'Node unreachable';
  if (has('control-socket')) return 'Needs a power-cycle';
  if (has('runtime-error')) return 'Runtime error';
  if (has('resume-blocked')) return 'Cannot resume';
  if (has('hibernate')) return 'Hibernate failed';
  if (has('runtime-config')) return 'Change not applied';
  return '';
}

export interface MigrationAdvice {
  plain: string;
  // Whether starting a new migration of the same Machine is reasonable.
  retry: boolean;
  // Offer the same request again as a cold migration.
  cold: boolean;
}

export function migrationAdvice(mg: MachineMigration): MigrationAdvice | null {
  const phase = mg.status?.phase;
  if (phase !== 'Failed' && phase !== 'Blocked' && phase !== 'Cancelled') return null;
  if (mg.status?.message?.includes('host-level inspection is required')) {
    return { plain: 'The state of the VM on the hosts is uncertain. Someone must inspect both hosts before this Machine is used again; retrying from here is not safe.', retry: false, cold: false };
  }
  const strategy = mg.status?.effectiveStrategy || mg.spec.strategy;
  const cold = strategy === 'live' || strategy === 'adaptive';
  const plain =
    phase === 'Cancelled'
      ? 'The migration was cancelled. Nothing more happens by itself.'
      : phase === 'Blocked'
        ? 'The migration was refused before it could finish. Fix what the message names, then start a new one.'
        : 'The migration did not finish. Check the message and that the Machine is healthy, then start a new one.';
  return { plain: `${plain} Migration records are kept as an audit trail and cannot be deleted here.`, retry: true, cold };
}
