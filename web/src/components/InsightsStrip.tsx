// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api } from '../api';
import { friendlyError } from '../lib/errors';
import { staleNote } from '../lib/freshness';
import { Insight, insightCounts, insightHref } from '../lib/insights';

// Deterministic attention list from GET /api/v1/insights. Renders nothing
// when there is nothing to flag, so a healthy fleet stays quiet -- but only
// after an answer: a failed check says so.
export default function InsightsStrip() {
  const [state, setState] = useState<{ items: Insight[]; at?: number; error: string; now: number }>({ items: [], error: '', now: Date.now() });

  useEffect(() => {
    let live = true;
    const load = () =>
      api<Insight[]>('/api/v1/insights')
        .then((r) => live && setState({ items: r ?? [], at: Date.now(), error: '', now: Date.now() }))
        .catch((e) => live && setState((prev) => ({ ...prev, error: friendlyError(e), now: Date.now() })));
    load();
    const t = setInterval(() => {
      setState((prev) => ({ ...prev, now: Date.now() }));
      load();
    }, 15000);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, []);

  // Two missed 15s polls before an unanswered one counts as stale.
  return <InsightsView items={state.items} note={staleNote(state.at, state.error, state.now, 40_000)} />;
}

export function InsightsView({ items, note }: { items: Insight[]; note: string }) {
  if (items.length === 0 && !note) return null;
  const c = insightCounts(items);
  return (
    <section className="insights" aria-label="Needs attention">
      <header>
        <strong>{items.length === 0 ? 'Fleet health unknown' : 'Needs attention'}</strong>
        <span className="usageHint">
          {c.critical > 0 && `${c.critical} critical`}
          {c.critical > 0 && c.warning > 0 && ' · '}
          {c.warning > 0 && `${c.warning} warning${c.warning === 1 ? '' : 's'}`}
        </span>
      </header>
      {note && <p className="msg error" role="status">{note}</p>}
      <ul>
        {items.slice(0, 6).map((i) => (
          <li key={i.id} className={'insight ' + i.severity}>
            <a href={insightHref(i)}>
              <span className="insight-dot" aria-hidden="true" />
              <span className="insight-body">
                <span className="insight-title">{i.title}</span>
                {i.detail && <span className="insight-detail">{i.detail}</span>}
              </span>
            </a>
          </li>
        ))}
      </ul>
      {items.length > 6 && <p className="usageHint">and {items.length - 6} more</p>}
    </section>
  );
}
