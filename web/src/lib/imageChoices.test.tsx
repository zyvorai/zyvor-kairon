// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { ImageField } from '../components/ImagePicker';
import type { KaironNode } from '../types';
import { imageBody, imageChoices, PATH_CHOICE } from './imageChoices';

const node = (name: string, ready = 'True'): KaironNode => ({ metadata: { name }, spec: {}, status: { conditions: [{ type: 'Ready', status: ready }] } });

const choices = imageChoices({
  machineImages: [
    { name: 'ubuntu', displayName: 'Ubuntu', version: '2', kind: 'disk', defaults: { cpu: '4' } },
    { name: 'win-iso', kind: 'iso' },
    { name: 'old', kind: 'disk', deprecated: true },
  ],
  uploaded: [{ name: 'debian', format: 'qcow2' }],
  nodes: [node('a'), node('b')],
  catalogs: { a: ['alpine', 'local'], b: ['alpine'] },
});

describe('imageChoices', () => {
  it('offers only what the cluster lists, without install media or deprecated versions', () => {
    expect(choices.map((c) => c.key)).toEqual(['cluster:ubuntu', 'uploaded:debian', 'catalog:alpine', 'catalog:local']);
    expect(imageChoices({})).toEqual([]);
  });
  it('allows a catalog entry only when every usable node has it', () => {
    expect(choices.find((c) => c.value === 'alpine')?.disabled).toBe(false);
    expect(choices.find((c) => c.value === 'local')).toMatchObject({ disabled: true, label: 'local (only on a)' });
    // A node whose catalog could not be read is not assumed to have it; one that is not Ready does not count.
    expect(imageChoices({ nodes: [node('a'), node('b')], catalogs: { a: ['x'] } })[0].disabled).toBe(true);
    expect(imageChoices({ nodes: [node('a'), node('b', 'False')], catalogs: { a: ['x'] } })[0].disabled).toBe(false);
  });
  it('sends each kind of choice in its own field', () => {
    expect(imageBody('cluster:ubuntu', '', choices)).toEqual({ imageRef: 'ubuntu' });
    expect(imageBody('uploaded:debian', '', choices)).toEqual({ uploadedImage: 'debian' });
    expect(imageBody('catalog:alpine', '', choices)).toEqual({ catalogName: 'alpine' });
    expect(imageBody(PATH_CHOICE, ' /var/lib/x.qcow2 ', choices)).toEqual({ image: '/var/lib/x.qcow2' });
    expect(() => imageBody('', '', choices)).toThrow('Choose an image');
    expect(() => imageBody('catalog:local', '', choices)).toThrow('Choose an image');
    expect(() => imageBody(PATH_CHOICE, ' ', choices)).toThrow('image path');
  });
});

describe('ImageField', () => {
  const render = (list: typeof choices, choice: string, loading = false) =>
    renderToStaticMarkup(<ImageField loading={loading} choices={list} notes={[]} value={{ choice, path: '' }} onChange={() => {}} />);
  it('lists the images and keeps the path as an advanced choice', () => {
    const html = render(choices, '');
    expect(html).toContain('Uploaded images');
    expect(html).toContain('Advanced: path on the node');
    expect(html).not.toContain('<input');
  });
  it('shows the path field when asked for', () => {
    expect(render(choices, PATH_CHOICE)).toContain('<input');
  });
  it('falls back to the path field when the cluster lists no images', () => {
    const html = render([], PATH_CHOICE);
    expect(html).toContain('lists no images');
    expect(html).toContain('<input');
    expect(html).not.toContain('<select');
  });
});
