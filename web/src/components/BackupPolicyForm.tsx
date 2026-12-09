// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { FormEvent, useState } from 'react';
import { apiErrorText, apiJSON } from '../api';
import { EMPTY_POLICY, PolicyForm, fieldNames, policyRequest } from '../lib/backupPolicy';
import { currentNamespace } from '../lib/namespace';
import { useToast } from './Toast';

const FIELDS: [keyof PolicyForm, string, string, boolean][] = [
  ['name', 'Name', 'web-daily', true],
  ['selector', 'Machine labels', 'tier=web', true],
  ['incrementalEvery', 'Back up every', '24h (at least 5m)', true],
  ['fullEvery', 'New full chain every', '168h', false],
  ['endpoint', 'S3 endpoint', 'https://s3.example.com', true],
  ['bucket', 'Bucket', 'vm-backups', true],
  ['prefix', 'Key prefix', 'optional', false],
  ['credentialsSecretRef', 'Credentials Secret', 'name of an existing Secret', true],
  ['keySecretRef', 'Encryption key Secret', 'optional: not encrypted if empty', false],
  ['daily', 'Daily copies to keep', '0 keeps everything', false],
];

export default function BackupPolicyForm({ onCreated }: { onCreated: () => void }) {
  const toast = useToast();
  const [form, setForm] = useState<PolicyForm>(EMPTY_POLICY);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  async function create(e: FormEvent) {
    e.preventDefault();
    setError('');
    setBusy(true);
    try {
      const body = policyRequest(form);
      await apiJSON(`/api/v1/machinebackuppolicies/${encodeURIComponent(currentNamespace())}`, 'POST', body);
      toast(`Backup policy ${body.name} created`);
      setForm(EMPTY_POLICY);
      onCreated();
    } catch (err) {
      setError(fieldNames(apiErrorText(err)));
    } finally {
      setBusy(false);
    }
  }

  return (
    <details>
      <summary>New backup policy</summary>
      <p className="help">
        Disks of matching Machines in {currentNamespace()} are copied to the S3 endpoint you name. The Secrets must already exist in this namespace with the label
        kairon.zyvor.dev/backup-credentials=true, and kairon-node needs node.cbtBackup.enabled=true to read them; the dashboard does neither.
      </p>
      <form onSubmit={create}>
        <div className="formgrid">
          {FIELDS.map(([key, label, placeholder, required]) => (
            <label key={key}>
              {label}
              <input required={required} value={form[key]} placeholder={placeholder} onChange={(e) => setForm({ ...form, [key]: e.target.value })} />
            </label>
          ))}
        </div>
        <div className="formactions">
          <button className="primary" type="submit" disabled={busy}>{busy ? 'Creating…' : 'Create policy'}</button>
          {error && <span role="alert" className="msg error">{error}</span>}
        </div>
      </form>
    </details>
  );
}
