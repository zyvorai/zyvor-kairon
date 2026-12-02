// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { EMPTY_TELECOM, emptyDevice, hasTelecomErrors, isTelecomSet, telecomBody, validateTelecom } from './machineTelecom';

const t = (p: Partial<typeof EMPTY_TELECOM>) => ({ ...EMPTY_TELECOM, ...p });

describe('validateTelecom', () => {
  it('accepts the default form', () => {
    expect(hasTelecomErrors(validateTelecom(EMPTY_TELECOM, 'qemu'))).toBe(false);
    expect(isTelecomSet(EMPTY_TELECOM)).toBe(false);
  });
  it('requires cpuPinning for a policy other than none', () => {
    expect(validateTelecom(t({ policy: 'restricted' }), 'qemu').cpuPinning).toMatch(/needs CPU pinning/);
    expect(validateTelecom(t({ policy: 'none' }), 'qemu').cpuPinning).toBeUndefined();
    expect(validateTelecom(t({ policy: 'single-numa-node', cpuPinning: true }), 'qemu').cpuPinning).toBeUndefined();
  });
  it('requires hugepages for a hugepage size and rejects odd sizes', () => {
    expect(validateTelecom(t({ hugepageSize: '1Gi' }), 'qemu').hugepageSize).toMatch(/needs hugepages/);
    expect(validateTelecom(t({ hugepageSize: '1Gi', hugepages: true }), 'qemu').hugepageSize).toBeUndefined();
    expect(validateTelecom(t({ hugepageSize: '4Mi', hugepages: true }), 'qemu').hugepageSize).toMatch(/2Mi or 1Gi/);
  });
  it('requires the qemu backend for devices', () => {
    const d = t({ devices: [emptyDevice()] });
    expect(validateTelecom(d, 'firecracker').backend).toMatch(/qemu/);
    expect(validateTelecom(d, 'auto').backend).toBeUndefined();
    expect(validateTelecom(t({}), 'firecracker').backend).toBeUndefined();
  });
  it('checks device rows', () => {
    const bad = { ...emptyDevice(), class: 'tpu', count: '17', vendor: 'ACME', model: 'xyz' };
    const e = validateTelecom(t({ devices: [emptyDevice(), bad] }), 'qemu');
    expect(e.devices[0]).toBeUndefined();
    expect(Object.keys(e.devices[1]).sort()).toEqual(['class', 'count', 'model', 'vendor']);
    expect(validateTelecom(t({ devices: [{ ...emptyDevice(), count: '0' }] }), 'qemu').devices[0].count).toBeDefined();
    expect(validateTelecom(t({ devices: [{ ...emptyDevice(), count: '1.5' }] }), 'qemu').devices[0].count).toBeDefined();
    expect(validateTelecom(t({ devices: [{ ...emptyDevice(), vendor: 'mellanox', model: '101d', count: '16' }] }), 'qemu').devices[0]).toBeUndefined();
    expect(validateTelecom(t({ devices: [{ ...emptyDevice(), vendor: '15b3' }] }), 'qemu').devices[0]).toBeUndefined();
  });
});

describe('telecomBody', () => {
  it('is empty by default', () => {
    expect(telecomBody(EMPTY_TELECOM)).toEqual({});
  });
  it('builds topology, pinning and devices', () => {
    const body = telecomBody(
      t({
        policy: 'single-numa-node',
        cpuPinning: true,
        hugepages: true,
        hugepageSize: '1Gi',
        devices: [
          { ...emptyDevice(), vendor: 'mellanox', virtualFunction: true, sameNuma: true, samePcieRoot: true },
          { ...emptyDevice(), count: '2' },
          { ...emptyDevice(), class: 'gpu' },
        ],
      }),
    );
    expect(body).toEqual({
      topology: { policy: 'single-numa-node', hugepageSize: '1Gi' },
      hugepages: true,
      cpuPinning: true,
      devices: [
        { name: 'nic', class: 'nic', vendor: 'mellanox', virtualFunction: true, alignment: ['sameNuma', 'samePcieRoot'] },
        { name: 'nic-2', class: 'nic', count: 2 },
        { name: 'gpu', class: 'gpu' },
      ],
    });
  });
});
