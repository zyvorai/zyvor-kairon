// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api, apiErrorText } from '../api';
import { BlastReport, itemLabel } from '../lib/blastRadius';

// BlastRadius fetches and shows what the action being confirmed would affect.
export default function BlastRadius({ url, label }: { url: string; label?: string }) {
  const [report, setReport] = useState<BlastReport | null>(null);
  const [error, setError] = useState('');
  useEffect(() => {
    let live = true;
    api<BlastReport>(url)
      .then((r) => live && setReport(r))
      .catch((e) => live && setError(apiErrorText(e)));
    return () => {
      live = false;
    };
  }, [url]);
  return <BlastReportView report={report} error={error} label={label} />;
}

export function BlastReportView({ report, error, label }: { report: BlastReport | null; error: string; label?: string }) {
  const title = <strong>{label ? `What this affects: ${label}` : 'What this affects'}</strong>;
  if (error) return <p role="alert">Could not check what this affects{label ? ` (${label})` : ''}: {error}</p>;
  if (!report) return <p role="status">Checking what this affects{label ? ` (${label})` : ''}…</p>;
  return (
    <section aria-label="What this affects">
      {title}
      {report.items.length > 0 ? (
        <ul>
          {report.items.map((i, n) => (
            <li key={n}>
              <b>{i.effect}</b> {itemLabel(i)}: {i.detail}
            </li>
          ))}
        </ul>
      ) : (
        report.checked.length > 0 && <p>Nothing found in what was checked.</p>
      )}
      {report.checked.length > 0 && <p className="help">Checked: {report.checked.join(', ')}.</p>}
      {report.unchecked.length > 0 && (
        <ul role="alert">
          {report.unchecked.map((u) => (
            <li key={u.what}>
              <b>Could not check</b> {u.what}: {u.reason}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
