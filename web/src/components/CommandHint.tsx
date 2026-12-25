// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { Cli } from '../lib/commands';
import CopyButton from './CopyButton';

// CommandText is one command with its copy button and, when it is not the same
// as the button or needs something first, what to know.
export function CommandText({ cli, label }: { cli: Cli; label: string }) {
  return (
    <div className="command">
      {cli.command && (
        <>
          <pre style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>
            <code>{cli.command}</code>
          </pre>
          <CopyButton value={cli.command} label={`Copy the command: ${label}`} />
        </>
      )}
      {cli.command && !cli.exact && <p className="help"><strong>Not exact.</strong> {cli.note}</p>}
      {(!cli.command || cli.exact) && cli.note && <p className="help">{cli.note}</p>}
    </div>
  );
}

// CommandHint is the "Show command" disclosure under a form or button.
export default function CommandHint({ cli, label }: { cli: Cli; label: string }) {
  return (
    <details>
      <summary>Show command</summary>
      <CommandText cli={cli} label={label} />
    </details>
  );
}
