// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { KaironNode } from '../types';
import { nodeReadyStatus } from './phase';

// The boot disks the New machine form can offer: only what the cluster lists
// itself. A path typed by hand stays available as the advanced choice.

export const PATH_CHOICE = 'path';
// A containerDisk in a registry, pinned by digest. Administrators only.
export const OCI_CHOICE = 'oci';

export interface MachineImageSummary {
  name: string;
  displayName?: string;
  version?: string;
  kind: string;
  os?: string;
  deprecated?: boolean;
  defaults?: { cpu?: string; memory?: string };
}

export interface ImageChoice {
  key: string;
  group: 'cluster' | 'uploaded' | 'catalog';
  /** The create request field this choice is sent as. */
  field: 'imageRef' | 'uploadedImage' | 'catalogName';
  value: string;
  label: string;
  defaults?: { cpu?: string; memory?: string };
  disabled?: boolean;
}

export const GROUPS: { id: ImageChoice['group']; label: string }[] = [
  { id: 'cluster', label: 'Cluster images (MachineImage)' },
  { id: 'uploaded', label: 'Uploaded images' },
  { id: 'catalog', label: 'Node image catalog' },
];

export interface ImageSources {
  machineImages?: MachineImageSummary[];
  uploaded?: { name: string; format?: string }[];
  nodes?: KaironNode[];
  /** Catalog entry names per node; a node whose catalog could not be read is absent. */
  catalogs?: Record<string, string[]>;
}

export function imageChoices({ machineImages = [], uploaded = [], nodes = [], catalogs = {} }: ImageSources): ImageChoice[] {
  const cluster = machineImages
    // Install media is not a boot disk; deprecated versions are hidden from pickers.
    .filter((i) => i.kind === 'disk' && !i.deprecated)
    .map<ImageChoice>((i) => ({
      key: `cluster:${i.name}`,
      group: 'cluster',
      field: 'imageRef',
      value: i.name,
      label: i.displayName ? `${i.displayName}${i.version ? ` v${i.version}` : ''} (${i.name})` : i.name,
      defaults: i.defaults,
    }));
  const store = uploaded.map<ImageChoice>((i) => ({
    key: `uploaded:${i.name}`,
    group: 'uploaded',
    field: 'uploadedImage',
    value: i.name,
    label: i.format ? `${i.name} (${i.format})` : i.name,
  }));
  // A catalog is per node and the scheduler does not look at it, so an entry is
  // only selectable when every node that could take the Machine has it.
  const targets = nodes.filter((n) => !n.spec?.unschedulable && nodeReadyStatus(n) === 'True').map((n) => n.metadata.name);
  const names = [...new Set(Object.values(catalogs).flat())].sort();
  const catalog = names.map<ImageChoice>((name) => {
    const on = Object.keys(catalogs).filter((n) => catalogs[n].includes(name));
    const everywhere = targets.length > 0 && targets.every((n) => on.includes(n));
    return {
      key: `catalog:${name}`,
      group: 'catalog',
      field: 'catalogName',
      value: name,
      label: everywhere ? name : `${name} (only on ${on.join(', ')})`,
      disabled: !everywhere,
    };
  });
  return [...cluster, ...store, ...catalog];
}

// imageBody is the create request's boot disk fields for what is selected.
export function imageBody(choice: string, path: string, choices: ImageChoice[], oci = '', digest = ''): Record<string, string> {
  if (choice === OCI_CHOICE) {
    const ref = oci.trim();
    // A reference that carries its digest needs no second copy of it.
    const pin = digest.trim() || (ref.split('@')[1] ?? '');
    if (!ref) throw new Error('Enter the OCI image reference.');
    if (!/^sha256:[0-9a-f]{64}$/.test(pin)) throw new Error('Enter the image digest: sha256: followed by 64 hex characters.');
    if (ref.includes('@') && ref.split('@')[1] !== pin) throw new Error('The digest differs from the one in the reference.');
    return { ociImage: ref, digest: pin };
  }
  if (choice === PATH_CHOICE) {
    if (!path.trim()) throw new Error('Enter the image path.');
    return { image: path.trim() };
  }
  const c = choices.find((x) => x.key === choice && !x.disabled);
  if (!c) throw new Error('Choose an image.');
  return { [c.field]: c.value };
}
