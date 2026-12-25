// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// A Machine whose creation failed cannot have its image or size edited here.
// What can be done is delete it and create it again from a prefilled form;
// these say when that loses nothing on disk and what the form cannot carry.

import type { Machine } from '../types';
import { OCI_CHOICE, PATH_CHOICE } from './imageChoices';
import { DEVICE_CLASSES, EMPTY_TELECOM, HUGEPAGE_SIZES, TOPOLOGY_POLICIES, TelecomForm } from './machineTelecom';
import { isDeleting } from './machineState';
import { LIFETIME_CHOICES } from './expiry';

export const BACKENDS = ['qemu', 'cloud-hypervisor', 'firecracker', 'flux-vm', 'auto'];
export const NETWORKS = ['user', 'tap', 'macvtap'];

// neverGotRuntime: creation failed and the node never recorded a VM, so there
// is no guest disk to lose. status.backend and appliedVCPUs outlive a Stop,
// which clears runtimeID. A Service Fabric registration can fail after the VM
// is up and before it is recorded, so such a Machine does not count.
export function neverGotRuntime(m: Machine): boolean {
  const s = m.status;
  const spec = m.spec as Record<string, any>;
  return !isDeleting(m) && s?.phase === 'Error' && !s.runtimeID && !s.backend && !s.appliedVCPUs && !s.guestIP && !s.hibernation
    && (!m.spec.powerState || m.spec.powerState === 'Running') && !spec.serviceFabric?.services?.length
    // A migrated Machine's disks can be on the other host.
    && !m.metadata.annotations?.['kairon.zyvor.dev/adopt-only'] && !m.metadata.annotations?.['kairon.zyvor.dev/migration-ref'];
}

// recreateBlock says why the form cannot make this Machine again, or ''.
export function recreateBlock(m: Machine): string {
  const labels = m.metadata.labels ?? {};
  const annotations = m.metadata.annotations ?? {};
  if (labels['kairon.zyvor.dev/machineset']) return `MachineSet ${labels['kairon.zyvor.dev/machineset']} owns it: fix the MachineSet template with kubectl instead.`;
  if (labels['kairon.zyvor.dev/machinepool']) return `MachinePool ${labels['kairon.zyvor.dev/machinepool']} owns it: fix the pool template with kubectl instead.`;
  if (annotations['kairon.zyvor.dev/fork-from'] || annotations['kairon.zyvor.dev/clone-from']) return 'It is a fork or clone of another Machine, which the New machine form cannot make.';
  return '';
}

export interface RecreatePlan {
  form: { name: string; cpu: string; memory: string; backend: string; network: string; netns: boolean; hostname: string; sshAuthorizedKey: string; forward: string; lifetime: string };
  image: { choice: string; path: string; oci?: string; digest?: string };
  telecom: TelecomForm;
  /** Settings of the old Machine the new one will not have. */
  lost: string[];
}

const isEmpty = (v: unknown): boolean =>
  v === undefined || v === null || v === '' || v === false || v === 0 || (typeof v === 'object' && Object.values(v as object).every(isEmpty));

// extra names the non-empty fields of obj that are not in kept.
const extra = (path: string, obj: object | undefined, kept: string[]): string[] =>
  Object.entries(obj ?? {}).filter(([k, v]) => !kept.includes(k) && !isEmpty(v)).map(([k]) => `${path}.${k}`);

// oci says whether this account may create from a registry image; carrying one
// over otherwise would delete the old Machine and then be refused.
export function recreatePlan(m: Machine, oci = false): RecreatePlan {
  const spec = m.spec as Record<string, any>;
  const image = spec.image ?? {};
  const resources = spec.resources ?? {};
  const network = spec.network ?? {};
  const cloud = spec.cloudInit ?? {};
  const topology = spec.topology ?? {};
  const lost: string[] = [];

  // nodeName and topologyAllocation are the scheduler's; it picks again.
  lost.push(...extra('spec', spec, ['nodeName', 'topologyAllocation', 'image', 'resources', 'runtime', 'network', 'cloudInit', 'topology', 'devices', 'lifecycle', 'powerState']));
  // Only a lifetime the form offers is carried over.
  const offered = LIFETIME_CHOICES.find((c) => c.seconds === spec.lifecycle?.maxLifetimeSeconds);
  lost.push(...extra('spec.lifecycle', spec.lifecycle, offered ? ['maxLifetimeSeconds'] : []));

  const picked: RecreatePlan['image'] = { choice: '', path: '' };
  if (image.imageRef) {
    picked.choice = `cluster:${image.imageRef}`;
    // The controller copies source and digest from the MachineImage.
    lost.push(...extra('spec.image', image, ['imageRef', 'source', 'digest', 'path']));
  } else if (image.catalogName) {
    picked.choice = `catalog:${image.catalogName}`;
    lost.push(...extra('spec.image', image, ['catalogName']));
  } else if (image.path && !image.source) {
    picked.choice = PATH_CHOICE;
    picked.path = image.path;
    lost.push(...extra('spec.image', image, ['path']));
  } else if (oci && image.source?.oci && image.digest) {
    picked.choice = OCI_CHOICE;
    picked.oci = image.source.oci;
    picked.digest = image.digest;
    // path is the node's own record of its cached copy.
    lost.push(...extra('spec.image', image, ['source', 'digest', 'path']), ...extra('spec.image.source', image.source, ['oci']));
  } else {
    lost.push(...extra('spec.image', image, []));
  }

  lost.push(...extra('spec.resources', resources, ['cpu', 'memory', 'hugepages', 'cpuPinning']));
  lost.push(...extra('spec.runtime', spec.runtime, ['backend']));

  let backend: string = spec.runtime?.backend || 'auto';
  if (!BACKENDS.includes(backend)) {
    lost.push(`spec.runtime.backend (${backend})`);
    backend = 'auto';
  }
  let mode: string = network.mode || 'user';
  if (!NETWORKS.includes(mode)) {
    lost.push(`spec.network.mode (${mode})`);
    mode = 'user';
  }
  lost.push(...extra('spec.network', network, ['mode', 'netns', 'forwards']));
  const forwards: { hostPort: number; guestPort: number; protocol?: string }[] = network.forwards ?? [];
  const first = forwards[0] && (!forwards[0].protocol || forwards[0].protocol === 'tcp') ? forwards[0] : undefined;
  const dropped = forwards.filter((f) => f !== first);
  if (dropped.length) lost.push(`port forwards ${dropped.map((f) => `${f.hostPort}:${f.guestPort}${f.protocol ? `/${f.protocol}` : ''}`).join(', ')}`);

  lost.push(...extra('spec.cloudInit', cloud, ['hostname', 'sshAuthorizedKeys']));
  const keys: string[] = cloud.sshAuthorizedKeys ?? [];
  if (keys.length > 1) lost.push(`${keys.length - 1} more SSH public key${keys.length > 2 ? 's' : ''}`);

  const telecom: TelecomForm = { ...EMPTY_TELECOM, devices: [], hugepages: !!resources.hugepages, cpuPinning: !!resources.cpuPinning };
  lost.push(...extra('spec.topology', topology, ['policy', 'hugepageSize']));
  if (topology.policy) {
    if ((TOPOLOGY_POLICIES as readonly string[]).includes(topology.policy)) telecom.policy = topology.policy;
    else lost.push('spec.topology.policy');
  }
  if (topology.hugepageSize) {
    if ((HUGEPAGE_SIZES as readonly string[]).includes(topology.hugepageSize)) telecom.hugepageSize = topology.hugepageSize;
    else lost.push('spec.topology.hugepageSize');
  }
  for (const d of (spec.devices ?? []) as Record<string, any>[]) {
    const alignment: string[] = d.alignment ?? [];
    const unknown = [...extra(`device ${d.name}`, d, ['name', 'class', 'count', 'vendor', 'model', 'virtualFunction', 'alignment']), ...alignment.filter((a) => a !== 'sameNuma' && a !== 'samePcieRoot').map((a) => `device ${d.name} alignment ${a}`)];
    if (!(DEVICE_CLASSES as readonly string[]).includes(d.class)) {
      lost.push(`device ${d.name}`);
      continue;
    }
    lost.push(...unknown);
    telecom.devices.push({ class: d.class, count: String(d.count || 1), vendor: d.vendor ?? '', model: d.model ?? '', virtualFunction: !!d.virtualFunction, sameNuma: alignment.includes('sameNuma'), samePcieRoot: alignment.includes('samePcieRoot') });
  }
  // The form names devices after their class.
  const renamed = ((spec.devices ?? []) as { name: string; class: string }[]).filter((d) => d.name !== d.class && !d.name.startsWith(`${d.class}-`));
  if (renamed.length) lost.push(`device names ${renamed.map((d) => d.name).join(', ')}`);

  const labels = Object.keys(m.metadata.labels ?? {}).filter((k) => k !== 'kairon.zyvor.dev/assigned-node');
  if (labels.length) lost.push(`labels ${labels.join(', ')}`);
  const annotations = Object.keys(m.metadata.annotations ?? {}).filter((k) => k !== 'kubectl.kubernetes.io/last-applied-configuration');
  if (annotations.length) lost.push(`annotations ${annotations.join(', ')}`);

  return {
    form: {
      name: m.metadata.name,
      cpu: resources.cpu ?? '',
      memory: resources.memory ?? '',
      backend,
      network: mode,
      netns: !!network.netns,
      hostname: cloud.hostname ?? '',
      sshAuthorizedKey: keys[0] ?? '',
      forward: first ? `${first.hostPort}:${first.guestPort}` : '',
      lifetime: offered ? String(offered.seconds) : '',
    },
    image: picked,
    telecom,
    lost,
  };
}
