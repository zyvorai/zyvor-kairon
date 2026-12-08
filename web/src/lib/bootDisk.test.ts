// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import type { Machine } from '../types';
import { bootDisk } from './bootDisk';

const vm = (image: Partial<Machine['spec']['image']>): Machine => ({
  metadata: { name: 'a' },
  spec: { image: { path: '', ...image }, resources: { cpu: '1', memory: '1Gi' } },
});

describe('bootDisk', () => {
  const digest = 'sha256:0123456789abcdef0123456789abcdef';
  it('names an OCI image, with a shortened digest unless the reference has one', () => {
    expect(bootDisk(vm({ source: { oci: 'quay.io/x/y:1' }, digest }))).toBe('OCI image quay.io/x/y:1 (sha256:0123456789ab…)');
    expect(bootDisk(vm({ source: { oci: `quay.io/x/y@${digest}` }, digest }))).toBe(`OCI image quay.io/x/y@${digest}`);
  });
  it('leaves credentials and queries out of a URL', () => {
    expect(bootDisk(vm({ source: { httpURL: 'https://u:p@img.example/d.qcow2?sig=s' } }))).toBe('image downloaded from https://img.example/d.qcow2');
  });
  it('covers the other image kinds', () => {
    expect(bootDisk(vm({ path: '/img/a.qcow2', source: { oci: 'ignored' } }))).toBe('/img/a.qcow2');
    expect(bootDisk(vm({ catalogName: 'ubuntu' }))).toBe('catalog image ubuntu');
    expect(bootDisk(vm({ imageRef: 'fedora' }))).toBe('MachineImage fedora');
    expect(bootDisk(vm({ blank: true, diskSize: '10Gi' }))).toBe('blank disk of 10Gi');
    expect(bootDisk(vm({}))).toBe('');
  });
});
