// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { ImageField } from '../components/ImagePicker';
import { NoLoginAck, SizeFields } from '../components/NewMachineFields';
import type { Machine } from '../types';
import type { NodeCapacity } from './capacity';
import { imageBody, OCI_CHOICE } from './imageChoices';
import { backendBlock, dedupeSentences, digestError, fitSummary, imageError, imagePathError, ociError, sizeErrors, sizeOf } from './newMachine';
import { recreatePlan } from './recreate';

const digest = `sha256:${'a'.repeat(64)}`;
const node = (name: string, mac = false) => ({ metadata: { name, labels: (mac ? { 'kairon.zyvor.dev/backend.vz': 'true' } : {}) as Record<string, string> } });
const capacity = (fits: boolean): NodeCapacity => ({
  node: 'n1', ready: true, unschedulable: false, taints: 0, machines: 1, knownAllocatable: true,
  allocatableCpuMilli: 8000, allocatableMemoryMiB: 16384, requestedCpuMilli: 2000, requestedMemoryMiB: 4096,
  whatIf: { fits, reason: fits ? undefined : 'insufficient memory' },
});

describe('size', () => {
  it('recognises a preset and calls anything else custom', () => {
    expect(sizeOf('2', '2Gi')).toBe('medium');
    expect(sizeOf('3', '2Gi')).toBe('custom');
  });
  it('shows exact fields only for a custom size', () => {
    const html = (cpu: string) => renderToStaticMarkup(<SizeFields cpu={cpu} memory="2Gi" onChange={() => {}} />);
    expect(html('2')).not.toContain('500m');
    expect(html('3')).toContain('500m');
  });
  it('warns when no node has room', () => {
    expect(fitSummary([capacity(true)])).toMatchObject({ fits: true });
    const none = fitSummary([capacity(false)]);
    expect(none?.fits).toBe(false);
    expect(none?.text).toContain('insufficient memory');
    expect(none?.text).toContain('n1 has 6 CPU and 12 GiB unrequested');
    expect(fitSummary([])).toBeNull();
  });
});

describe('backend', () => {
  it('is ruled out only by what nodes publish', () => {
    expect(backendBlock('firecracker', [node('a')])).toBe('');
    expect(backendBlock('firecracker', [])).toBe('');
    expect(backendBlock('qemu', [node('a', true), node('b')])).toBe('');
    expect(backendBlock('qemu', [node('a', true)])).not.toBe('');
    expect(backendBlock('auto', [node('a', true)])).toBe('');
  });
});

describe('no SSH key', () => {
  it('needs a required confirmation', () => {
    const html = renderToStaticMarkup(<NoLoginAck checked={false} onChange={() => {}} />);
    expect(html).toMatch(/type="checkbox" required/);
    expect(html).toContain('sets no password');
  });
});

describe('an OCI image', () => {
  it('is sent with its digest, taken from the reference when pinned there', () => {
    expect(imageBody(OCI_CHOICE, '', [], 'quay.io/a/b:1', digest)).toEqual({ ociImage: 'quay.io/a/b:1', digest });
    expect(imageBody(OCI_CHOICE, '', [], `quay.io/a/b@${digest}`)).toEqual({ ociImage: `quay.io/a/b@${digest}`, digest });
    expect(() => imageBody(OCI_CHOICE, '', [], 'quay.io/a/b:1')).toThrow(/digest/);
    expect(() => imageBody(OCI_CHOICE, '', [], `quay.io/a/b@${digest}`, `sha256:${'b'.repeat(64)}`)).toThrow(/differs/);
  });
  it('is offered only to who may use it, also when the cluster lists no images', () => {
    const html = (oci: boolean) => renderToStaticMarkup(<ImageField loading={false} choices={[]} notes={[]} value={{ choice: 'path', path: '' }} onChange={() => {}} oci={oci} />);
    expect(html(true)).toContain('OCI image from a registry');
    expect(html(false)).not.toContain('OCI image');
  });
  it('is carried into a recreate only for who may create from it', () => {
    const m: Machine = { metadata: { name: 'web' }, spec: { image: { path: '', digest, source: { oci: 'quay.io/a/b:1' } }, resources: { cpu: '2', memory: '2Gi' } } };
    expect(recreatePlan(m, true).image).toMatchObject({ choice: OCI_CHOICE, oci: 'quay.io/a/b:1', digest });
    expect(recreatePlan(m, true).lost).toEqual([]);
    expect(recreatePlan(m).image.choice).toBe('');
    expect(recreatePlan(m).lost.length).toBeGreaterThan(0);
  });
});

describe('size and image validation', () => {
  it('accepts Kubernetes quantities', () => {
    expect(sizeErrors('2', '2Gi')).toEqual([]);
    expect(sizeErrors('500m', '512Mi')).toEqual([]);
    expect(sizeErrors('0.5', '1G')).toEqual([]);
  });
  it('reports both bad quantities, once each', () => {
    const e = sizeErrors('two', 'lots');
    expect(e).toHaveLength(2);
    expect(e[0]).toMatch(/^CPU "two"/);
    expect(e[1]).toMatch(/^Memory "lots"/);
    expect(sizeErrors('', '')).toEqual(['CPU is required.', 'Memory is required.']);
    expect(sizeErrors('0', '0Gi')).toHaveLength(2);
  });
  it('drops a repeated clause from a server message', () => {
    expect(dedupeSentences('invalid cpu: invalid cpu')).toBe('invalid cpu');
    expect(dedupeSentences('quantity is invalid; quantity is invalid')).toBe('quantity is invalid');
    expect(dedupeSentences('No node can take this size now. Other.')).toBe('No node can take this size now; Other.');
  });
  it('wants an absolute image path on the node', () => {
    expect(imagePathError('/var/lib/fluxvm/images/db.qcow2')).toBe('');
    expect(imagePathError('')).toBe('');
    expect(imagePathError('db.qcow2')).toMatch(/absolute/);
    expect(imagePathError('https://x.example/db.qcow2')).toMatch(/URL/);
    expect(imagePathError('/a b/c')).toMatch(/spaces/);
    expect(imagePathError('/a/../b')).toMatch(/\.\./);
    expect(imagePathError('/a/')).toMatch(/directory/);
  });
  it('checks a registry reference and digest', () => {
    expect(ociError('quay.io/containerdisks/ubuntu:24.04')).toBe('');
    expect(ociError('quay.io/x/y@sha256:' + 'a'.repeat(64))).toBe('');
    expect(ociError('ubuntu 24.04')).not.toBe('');
    expect(ociError('http://quay.io/x')).not.toBe('');
    expect(digestError('sha256:' + 'a'.repeat(64))).toBe('');
    expect(digestError('sha256:abc')).not.toBe('');
    expect(imageError('path', 'rel', '', '').path).not.toBe('');
    expect(imageError('oci', '', 'bad ref', 'x')).toMatchObject({ oci: expect.any(String), digest: expect.any(String) });
    expect(imageError('', 'rel')).toEqual({ path: '', oci: '', digest: '' });
  });
});
