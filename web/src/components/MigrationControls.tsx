// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useRef } from 'react';

// The row above the migrations list. Where no migration could succeed it says so
// instead of offering the form. Evacuate stays reachable either way.
export function MigrationToolbar({
  count,
  unavailable,
  evacuating,
  onMigrate,
  onEvacuate,
  readOnly = false,
}: {
  count?: number;
  unavailable: string;
  evacuating: boolean;
  onMigrate: () => void;
  onEvacuate: () => void;
  /** A viewer account: nothing to start from here. */
  readOnly?: boolean;
}) {
  return (
    <>
      {unavailable && (
        <div className="warning" role="status">
          <b>Migration is unavailable.</b> {unavailable}
        </div>
      )}
      <div className="toolbar" style={{ justifyContent: 'space-between', alignItems: 'center', marginTop: unavailable ? 14 : 0, marginBottom: 0 }}>
        <span className="usageHint">{count === undefined ? '' : `${count} migration${count === 1 ? '' : 's'}`}</span>
        {!readOnly && <span className="formactions" style={{ marginTop: 0 }}>
          <button aria-expanded={evacuating} onClick={onEvacuate}>Evacuate a node</button>
          {!unavailable && (
            <button className="primary" onClick={onMigrate}>Migrate a machine</button>
          )}
        </span>}
      </div>
    </>
  );
}

// Submit row of the migration form: what stops or failed the request is said
// beside the button, and scrolled into view if the sheet is longer than the screen.
export function MigrateFormActions({ busy, block, error, onCancel }: { busy: boolean; block: string; error: string; onCancel: () => void }) {
  const ref = useRef<HTMLSpanElement>(null);
  useEffect(() => {
    if (error) ref.current?.scrollIntoView({ block: 'nearest' });
  }, [error]);
  return (
    <div className="formactions">
      <button className="primary" type="submit" disabled={busy || !!block}>
        {busy ? 'Submitting...' : 'Start migration'}
      </button>
      <button type="button" onClick={onCancel}>Cancel</button>
      {block && <span className="help" role="status">{block}</span>}
      {error && <span ref={ref} role="alert" className="msg error">{error}</span>}
    </div>
  );
}
