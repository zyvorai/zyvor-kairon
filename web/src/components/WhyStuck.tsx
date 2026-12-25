// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api, apiErrorText } from '../api';
import { isDeleting } from '../lib/machineState';
import type { Machine } from '../types';

export interface Verdict {
  state: string;
  known: boolean;
  waiting?: boolean;
  sentence: string;
  evidence?: string[];
  fix?: string;
}

interface Answer {
  summary: string;
  why?: Verdict;
}

// mayBeStuck picks the Machines worth asking the server about.
export function mayBeStuck(m: Machine): boolean {
  if (isDeleting(m)) return true;
  if (m.status?.conditions?.some((c) => c.type === 'NodeUnreachable' && c.status === 'True')) return true;
  const want = m.spec.powerState || 'Running';
  const phase = m.status?.phase;
  if (['Failed', 'Error', 'Blocked', 'Lost'].includes(phase ?? '')) return true;
  return want === 'Running' ? phase !== 'Running' : want === 'Hibernated' && phase !== 'Hibernated';
}

// WhyStuck asks why an object is not where it was asked to be and shows the
// answer. version changes when the object does, so the answer follows it.
export default function WhyStuck({ kind, namespace, name, version }: { kind: 'machine' | 'migration' | 'snapshot'; namespace: string; name: string; version: string }) {
  const [answer, setAnswer] = useState<Answer | null>(null);
  const [error, setError] = useState('');
  useEffect(() => {
    let live = true;
    const ask = () =>
      api<Answer>(`/api/v1/agent/diagnose/${encodeURIComponent(namespace)}/${kind}/${encodeURIComponent(name)}?ai=false`)
        .then((a) => live && (setAnswer(a), setError('')))
        .catch((e) => live && setError(apiErrorText(e)));
    void ask();
    // An object that says nothing new can still cross "stuck" with time.
    const t = setInterval(ask, 30000);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, [kind, namespace, name, version]);

  if (error) {
    return <p className="msg error" role="alert">Could not check why: {error}</p>;
  }
  const why = answer?.why;
  if (!why) {
    return answer?.summary.includes('could not read') ? <p className="msg error" role="status">{answer.summary}</p> : null;
  }
  return (
    <section className={`problem ${why.waiting ? '' : 'sev-warn'}`} aria-label="Why is it stuck?">
      <h4>{why.waiting ? 'Not finished yet' : 'Why is it stuck?'}</h4>
      <p>{why.sentence}</p>
      {why.fix && <p><strong>What to do:</strong> {why.fix}</p>}
      {!!why.evidence?.length && (
        // Open when there is no known cause: the evidence is then the answer.
        <details open={!why.known}>
          <summary>Evidence</summary>
          <ul>
            {why.evidence.map((e) => (
              <li key={e}>{e}</li>
            ))}
          </ul>
        </details>
      )}
    </section>
  );
}
