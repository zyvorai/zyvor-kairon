// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api } from '../api';
import { ApiError, friendlyError } from '../lib/errors';
import { GROUPS, ImageChoice, imageChoices, ImageSources, MachineImageSummary, OCI_CHOICE, PATH_CHOICE } from '../lib/imageChoices';
import { KaironNode } from '../types';
import { imageError } from '../lib/newMachine';

export interface ImageSelection {
  /** A choice key, PATH_CHOICE, or "" while nothing is picked. */
  choice: string;
  path: string;
  oci?: string;
  digest?: string;
}

// A source that is switched off (501), absent (404) or not this account's to
// read (403) simply has nothing to offer; anything else is worth saying.
const quiet = (e: unknown) => e instanceof ApiError && [403, 404, 501].includes(e.status);

export async function loadImageSources(): Promise<{ sources: ImageSources; notes: string[] }> {
  const notes: string[] = [];
  const get = async <T,>(what: string, path: string): Promise<T | undefined> => {
    try {
      return await api<T>(path);
    } catch (e) {
      if (!quiet(e)) notes.push(`Could not list ${what}: ${friendlyError(e)}`);
      return undefined;
    }
  };
  const [machineImages, uploaded, nodes] = await Promise.all([
    get<MachineImageSummary[]>('cluster images', '/api/v1/machine-images'),
    get<{ name: string; format?: string }[]>('uploaded images', '/api/v1/images'),
    get<KaironNode[]>('nodes', '/api/v1/nodes'),
  ]);
  const catalogs: Record<string, string[]> = {};
  await Promise.all(
    (nodes ?? []).map(async (n) => {
      const name = n.metadata.name;
      const out = await get<{ items?: { name: string }[] }>(`the catalog of ${name}`, `/api/v1/nodes/${encodeURIComponent(name)}/catalog`);
      if (out) catalogs[name] = (out.items ?? []).map((i) => i.name);
    }),
  );
  return { sources: { machineImages: machineImages ?? [], uploaded: uploaded ?? [], nodes: nodes ?? [], catalogs }, notes };
}

export function ImageField({
  loading,
  choices,
  notes,
  value,
  onChange,
  oci,
}: {
  loading: boolean;
  choices: ImageChoice[];
  notes: string[];
  value: ImageSelection;
  onChange: (next: ImageSelection, picked?: ImageChoice) => void;
  /** Offer a registry image, which the API takes from administrators only. */
  oci?: boolean;
}) {
  const none = !loading && choices.length === 0;
  const bad = imageError(value.choice, value.path, value.oci, value.digest);
  return (
    <div className="full imagefield">
      {(!none || oci) && (
        <label>
          Image
          <select required value={value.choice} onChange={(e) => onChange({ ...value, choice: e.target.value }, choices.find((c) => c.key === e.target.value))}>
            <option value="">{loading ? 'Loading images…' : 'Choose an image…'}</option>
            {GROUPS.map((g) => {
              const items = choices.filter((c) => c.group === g.id);
              return (
                items.length > 0 && (
                  <optgroup key={g.id} label={g.label}>
                    {items.map((c) => (
                      <option key={c.key} value={c.key} disabled={c.disabled}>{c.label}</option>
                    ))}
                  </optgroup>
                )
              );
            })}
            {oci && <option value={OCI_CHOICE}>OCI image from a registry…</option>}
            <option value={PATH_CHOICE}>Advanced: path on the node…</option>
          </select>
        </label>
      )}
      {none && <p className="help">The cluster lists no images (no MachineImage, uploaded image or catalog entry). Give the path of one on the node{oci ? ', or a registry image' : ''}.</p>}
      {value.choice === OCI_CHOICE && (
        <>
          <label>
            OCI image
            <input required value={value.oci ?? ''} onChange={(e) => onChange({ ...value, oci: e.target.value })} placeholder="quay.io/containerdisks/ubuntu:24.04" aria-invalid={!!bad.oci} aria-describedby={bad.oci ? 'image-oci-err' : undefined} />
            {bad.oci && <span id="image-oci-err" role="alert" className="msg error">{bad.oci}</span>}
          </label>
          <label>
            Digest
            <input required={!value.oci?.includes('@')} value={value.digest ?? ''} onChange={(e) => onChange({ ...value, digest: e.target.value })} placeholder="sha256:… (may be left empty if the reference ends in @sha256:…)" aria-invalid={!!bad.digest} aria-describedby={bad.digest ? 'image-digest-err' : undefined} />
            {bad.digest && <span id="image-digest-err" role="alert" className="msg error">{bad.digest}</span>}
          </label>
          <p className="help">The node pulls this containerDisk anonymously and checks it against the digest. Private registries are not supported.</p>
        </>
      )}
      {value.choice === PATH_CHOICE && (
        <label>
          Image path
          <input required value={value.path} onChange={(e) => onChange({ ...value, path: e.target.value })} placeholder="/var/lib/fluxvm/images/db.qcow2" aria-invalid={!!bad.path} aria-describedby={bad.path ? 'image-path-err' : undefined} />
          {bad.path && <span id="image-path-err" role="alert" className="msg error">{bad.path}</span>}
        </label>
      )}
      {notes.map((n) => (
        <p key={n} className="help" role="status">{n}</p>
      ))}
    </div>
  );
}

// useImageChoices loads what can be offered each time the form opens.
export function useImageChoices(open: boolean) {
  const [state, setState] = useState<{ loading: boolean; choices: ImageChoice[]; notes: string[] }>({ loading: true, choices: [], notes: [] });
  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    setState((s) => ({ ...s, loading: true }));
    loadImageSources().then(({ sources, notes }) => {
      if (!cancelled) setState({ loading: false, choices: imageChoices(sources), notes });
    });
    return () => {
      cancelled = true;
    };
  }, [open]);
  return state;
}
