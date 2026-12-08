// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { Machine } from '../types';

// An image URL may carry credentials or a signed query; neither is shown.
function plainURL(raw: string): string {
  try {
    const u = new URL(raw);
    return `${u.protocol}//${u.host}${u.pathname}`;
  } catch {
    return raw.split('?')[0];
  }
}

// bootDisk describes what spec.image says the Machine boots from, or '' when
// it says nothing.
export function bootDisk(m: Machine): string {
  const image = m.spec.image;
  if (!image) return '';
  if (image.path) return image.path;
  const digest = image.digest ? ` (${image.digest.length > 19 ? `${image.digest.slice(0, 19)}…` : image.digest})` : '';
  const oci = image.source?.oci;
  if (oci) return `OCI image ${oci}${oci.includes('@') ? '' : digest}`;
  if (image.source?.httpURL) return `image downloaded from ${plainURL(image.source.httpURL)}${digest}`;
  if (image.catalogName) return `catalog image ${image.catalogName}`;
  if (image.imageRef) return `MachineImage ${image.imageRef}`;
  if (image.blank) return `blank disk${image.diskSize ? ` of ${image.diskSize}` : ''}`;
  return '';
}
