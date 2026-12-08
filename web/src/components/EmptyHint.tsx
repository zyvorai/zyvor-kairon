// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { currentNamespace } from '../lib/namespace';
import CopyButton from './CopyButton';

// EmptyHint is what a list shows instead of a bare table: where the list is
// scoped (the namespace) and the first thing to do about it. Spans only, since
// some callers place it inside a paragraph or list item.
export default function EmptyHint({
  what,
  namespaced = true,
  hint,
  command,
}: {
  what: string;
  namespaced?: boolean;
  hint?: string;
  command?: string;
}) {
  return (
    <span role="status" className="emptyhint">
      <span className="emptyhint-title">
        No {what}
        {namespaced ? (
          <>
            {' '}in namespace <b>{currentNamespace()}</b>
          </>
        ) : null}{' '}
        yet.
      </span>
      {hint && <span className="emptyhint-next">{hint}</span>}
      {command && (
        <span className="emptyhint-command">
          <code>{command}</code>
          <CopyButton value={command} label="Copy command" />
        </span>
      )}
    </span>
  );
}
