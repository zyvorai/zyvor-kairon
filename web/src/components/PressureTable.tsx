// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useState } from 'react';
import JsonTerminal from './JsonTerminal';
import { formatStall, kindHint, parsePressure, pressureSentence } from '../lib/pressure';

// PressureTable shows a PSI reading as a sentence and a small table, with the
// raw JSON behind a toggle. Anything that is not PSI falls back to the raw pane.
export default function PressureTable({ title, value }: { title: string; value: unknown }) {
  const [raw, setRaw] = useState(false);
  const rows = parsePressure(value);
  if (!rows) return <JsonTerminal title={title} value={value} />;
  return (
    <div style={{ marginTop: 10 }}>
      <p role="status">{pressureSentence(rows)}</p>
      <div className="table-wrap">
        <table className="datatable">
          <thead>
            <tr>
              <th>Resource</th>
              <th title="Percent of time tasks were stalled, averaged over the last 10 seconds">Last 10 s</th>
              <th>Last 60 s</th>
              <th>Last 5 min</th>
              <th title="Total time tasks have been stalled since the VM started">Stalled in total</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={`${r.resource}-${r.kind}`}>
                <td title={kindHint(r.kind)}>
                  {r.resource} ({r.kind})
                </td>
                <td>{r.avg10.toFixed(1)}%</td>
                <td>{r.avg60.toFixed(1)}%</td>
                <td>{r.avg300.toFixed(1)}%</td>
                <td>{formatStall(r.totalUs)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="help">some = at least one task was waiting on the resource; full = every task was waiting.</p>
      <button type="button" className="sm" aria-pressed={raw} onClick={() => setRaw(!raw)}>
        {raw ? 'Hide raw JSON' : 'Show raw JSON'}
      </button>
      {raw && <JsonTerminal title={title} value={value} />}
    </div>
  );
}
