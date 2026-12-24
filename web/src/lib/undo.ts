// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

export type PowerAction = 'start' | 'stop' | 'pause' | 'resume' | 'halt' | 'hibernate';

// undoFor returns the power action that reverses a just-completed one, or
// undefined when there is no clean reverse. Start is not undoable with one
// click (stopping asks first), and halt has no graceful reverse.
export function undoFor(action: PowerAction): PowerAction | undefined {
  switch (action) {
    case 'pause':
      return 'resume';
    case 'resume':
      return 'pause';
    case 'stop':
      return 'start';
    case 'hibernate':
      return 'start';
    default:
      return undefined;
  }
}

// losesDisk reports whether stopping a Machine discards its guest disk: no
// spec.volumes boot disk, and either asked for (spec.image.onStop: Discard) or
// short-lived (sandbox, ttlSeconds).
export function losesDisk(m?: {
  spec: { volumes?: unknown[]; image?: { onStop?: string }; sandbox?: unknown; ttlSeconds?: number };
}): boolean {
  if (!m || m.spec.volumes?.length) return false;
  return m.spec.image?.onStop === 'Discard' || !!m.spec.sandbox || !!m.spec.ttlSeconds;
}

// stopBody is the text of the question asked before stopping, naming what is
// lost when `lossy` of the machines have no volume.
export function stopBody(lossy: number): string {
  const base = 'The guest is shut down.';
  if (lossy === 0) return base;
  return `${base} ${lossy === 1 ? 'A machine that discards its disk' : `${lossy} machines that discard their disk`} will lose what the guest wrote to disk: the next start begins from the image. Use Halt to keep the disk.`;
}
