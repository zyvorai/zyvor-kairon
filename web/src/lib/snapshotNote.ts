// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { MachineSnapshot } from '../types';

export const PVC_HINT = 'These machines boot from a local image. Snapshots need disks on a PVC with a CSI snapshot driver.';

/** The extra line shown under a snapshot's phase: status.message for Failed or not-yet-Ready snapshots, plus a PVC hint. */
export function snapshotNote(s: MachineSnapshot): { message: string; hint: string } | null {
  const message = s.status?.message?.trim() ?? '';
  if (!message) return null;
  // A held deletion explains itself even though the snapshot is still ready.
  const held = !!s.metadata.deletionTimestamp && message.startsWith('deletion ');
  if (!held && s.status?.phase !== 'Failed' && s.status?.readyToUse) return null;
  return { message, hint: message.includes('PVC-backed') ? PVC_HINT : '' };
}

// RETAIN_ANNOTATION mirrors model.AnnotationVolumeSnapshotPolicy.
export const RETAIN_ANNOTATION = 'kairon.zyvor.dev/volume-snapshot-policy';

/** What deleting this snapshot does to its data, for the confirm dialog. */
export function deleteSnapshotBody(s: MachineSnapshot): string {
  const gone = 'The MachineSnapshot is removed and can no longer be restored from.';
  const policy = (s.metadata.annotations?.[RETAIN_ANNOTATION] ?? '').trim();
  if (policy && policy.toLowerCase() !== 'delete') {
    return `${gone} It is set to retain: the CSI VolumeSnapshots Kairon created for it are kept.`;
  }
  return `${gone} The CSI VolumeSnapshots Kairon created for it are deleted too (whether the stored data goes follows the VolumeSnapshotClass deletionPolicy), as are its Atlas snapshots. This cannot be undone. To keep the VolumeSnapshots, cancel and annotate the MachineSnapshot ${RETAIN_ANNOTATION}=Retain. If the cluster is configured to retain them, they are kept.`;
}
