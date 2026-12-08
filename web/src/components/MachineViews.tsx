// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { ArrowLeft } from 'lucide-react';
import { ReactNode } from 'react';
import CopyButton from './CopyButton';
import { formatHash } from '../lib/route';
import { machineHash } from '../lib/machineRoute';

const LIST = formatHash({ page: 'machines' });

function Back() {
  return (
    <a className="backlink" href={LIST}>
      <ArrowLeft size={14} aria-hidden /> All machines
    </a>
  );
}

// The frame of a Machine's own page: heading, actions and then its sections.
export function MachinePage({ name, subtitle, status, actions, children }: { name: string; subtitle: ReactNode; status: ReactNode; actions: ReactNode; children: ReactNode }) {
  return (
    <article className="machinepage" aria-label={`Machine ${name}`}>
      <Back />
      <header className="machinehead">
        <div>
          <h1>
            {name} <CopyButton value={name} label={`Copy name ${name}`} />
          </h1>
          <div className="sub">
            {subtitle} {status}
          </div>
        </div>
        <div className="machineactions">{actions}</div>
      </header>
      {children}
    </article>
  );
}

// What the page shows for a Machine it does not (yet) have.
export function MachineMissing({ machineRef, error }: { machineRef: string; error?: string }) {
  return (
    <article className="machinepage">
      <Back />
      {error ? (
        <div className="card" role="alert">
          <h3>Machine {machineRef} could not be shown</h3>
          <p>{error}</p>
        </div>
      ) : (
        <p className="help" role="status">Loading {machineRef}…</p>
      )}
    </article>
  );
}

// The drawer's way to everything it no longer holds.
export function FullPageLink({ machineRef }: { machineRef: string }) {
  return (
    <div className="fullpagelink">
      <a className="buttonlike" href={machineHash(machineRef)}>Open full page</a>
      <p className="help">Metrics, timeline, consoles, disks, network, packet capture, backups and delete are on the Machine's own page.</p>
    </div>
  );
}
