// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { Setup } from '../lib/setup';
import CopyButton from './CopyButton';

// SetupSteps shows a remedy that has to be carried out outside the dashboard.
export default function SetupSteps({ setup, open = false }: { setup: Setup; open?: boolean }) {
  return (
    <details className="setupsteps" open={open}>
      <summary>{setup.title}</summary>
      <p className="help">For a cluster administrator. The dashboard has no permission to do this itself.</p>
      <ol>
        {setup.steps.map((s) => (
          <li key={s.text}>
            {s.text}
            {s.code && (
              <div className="codeline">
                <pre>{s.code}</pre>
                <CopyButton value={s.code} label="Copy command" />
              </div>
            )}
          </li>
        ))}
      </ol>
      {setup.note && <p className="help">{setup.note}</p>}
    </details>
  );
}
