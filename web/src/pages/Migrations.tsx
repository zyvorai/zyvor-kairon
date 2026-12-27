// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useConfirm } from '../components/Confirm';
import BlastRadius from '../components/BlastRadius';
import { evacuationBlastURL } from '../lib/blastRadius';
import { useEffect, useRef, useState } from 'react';
import { api, apiJSON } from '../api';
import { friendlyError } from '../lib/errors';
import NameSuggestions, { NODE_LIST } from '../components/NameSuggestions';
import Picker from '../components/Picker';
import { migrateChoice } from '../lib/pick';
import EmptyHint from '../components/EmptyHint';
import { KaironNode, Machine, MachineMigration } from '../types';
import { liveBlock, migrateBlock, migrationUnavailable, singleNodeNote } from '../lib/migrate';
import { batchError, evacuationResult, type EvacuationAnswer, type HeldMachine } from '../lib/partial';
import ActionError from '../components/ActionError';
import { useLiveChanges } from '../lib/live';
import { badgeClass, formatBytes, formatDuration, transferProgress } from '../lib/phase';
import TerminalFrame from '../components/TerminalFrame';
import Sheet from '../components/Sheet';
import { MigrateFormActions, MigrationToolbar } from '../components/MigrationControls';
import { useToast } from '../components/Toast';
import { allNamespaces, currentNamespace } from '../lib/namespace';
import { formatHash, migrationRef } from '../lib/route';
import { useLoadError } from '../lib/loadErrors';
import { coldMigrationBody, evacuationBody, keptDiskBlock, stopsMachine } from '../lib/dataLoss';
import { losesDisk } from '../lib/undo';
import { isViewer } from '../api';
import { migrationAdvice } from '../lib/problems';
import SetupSteps from '../components/SetupSteps';
import { MIGRATION_SETUP } from '../lib/setup';
import CommandHint from '../components/CommandHint';
import WhyStuck from '../components/WhyStuck';
import { cliFor } from '../lib/commands';

interface CreateForm {
  machine: string;
  strategy: string;
  targetNode: string;
  mode: string;
  bandwidthMbps: string;
  maxDowntimeMs: string;
  multifdChannels: string;
  migrationNetwork: string;
  progressTimeout: string;
  autoConverge: boolean;
  postCopy: boolean;
  compression: string;
}

const EMPTY_FORM: CreateForm = {
  machine: '',
  strategy: 'auto',
  targetNode: '',
  mode: 'pre-copy',
  bandwidthMbps: '',
  maxDowntimeMs: '',
  multifdChannels: '',
  migrationNetwork: '',
  progressTimeout: '',
  autoConverge: true,
  postCopy: false,
  compression: '',
};

// adaptiveBody maps the adaptive form fields onto spec.adaptive overrides;
// fields left empty fall back to the matching MigrationPolicy.
function adaptiveBody(form: CreateForm): Record<string, unknown> {
  const a: Record<string, unknown> = { autoConverge: { enabled: form.autoConverge }, postCopy: { enabled: form.postCopy } };
  if (form.progressTimeout) a.progressTimeout = form.progressTimeout;
  if (form.compression) a.compression = { algorithm: form.compression };
  return a;
}

// createBody is what the form sends, and what its command is built from.
function createBody(form: CreateForm): Record<string, unknown> {
  const body: Record<string, unknown> = { machine: form.machine, strategy: form.strategy, targetNode: form.targetNode, mode: form.mode, migrationNetwork: form.migrationNetwork };
  if (form.bandwidthMbps) body.bandwidthMbps = Number(form.bandwidthMbps);
  if (form.maxDowntimeMs) body.maxDowntimeMs = Number(form.maxDowntimeMs);
  if (form.multifdChannels) body.multifdChannels = Number(form.multifdChannels);
  if (form.strategy === 'adaptive') body.adaptive = adaptiveBody(form);
  return body;
}

export default function Migrations({ prefillMachine, onPrefillUsed }: { prefillMachine: string; onPrefillUsed?: () => void }) {
  const ask = useConfirm();
  const toast = useToast();
  const [items, setItems] = useState<MachineMigration[]>([]);
  const readLink = () => migrationRef(window.location.hash, currentNamespace());
  const [selected, setSelected] = useState<string | null>(readLink);
  // The linked migration when the list does not hold it (another namespace view).
  const [linked, setLinked] = useState<{ ref: string; migration?: MachineMigration; error?: string }>();
  const detail = useRef<HTMLDivElement>(null);
  const scrollTo = useRef(selected);
  useEffect(() => {
    const onHash = () => {
      const ref = readLink();
      scrollTo.current = ref;
      setSelected(ref);
    };
    window.addEventListener('hashchange', onHash);
    return () => window.removeEventListener('hashchange', onHash);
  }, []);
  // Choosing a row puts its link in the address bar, without a history entry.
  const select = (ref: string) => {
    setSelected(ref);
    window.history.replaceState(null, '', formatHash({ page: 'migrations', target: ref }));
  };
  const [form, setForm] = useState<CreateForm>(EMPTY_FORM);
  const [creating, setCreating] = useState(false);
  const [evacuating, setEvacuating] = useState(false);
  const [evacuateNode, setEvacuateNode] = useState('');
  // Each action reports next to its own button.
  const [formError, setFormError] = useState('');
  const [evacError, setEvacError] = useState('');
  const [queued, setQueued] = useState('');
  const [held, setHeld] = useState<HeldMachine[]>([]);
  const [loaded, setLoaded] = useState(false);
  const load = useLoadError();
  const [busy, setBusy] = useState(false);

  // "Migrate" on a Machine lands here with the form open, once: coming back to
  // this page later shows the list again.
  useEffect(() => {
    if (!prefillMachine || isViewer()) return;
    setForm((f) => ({ ...f, machine: prefillMachine }));
    setFormError('');
    setCreating(true);
    onPrefillUsed?.();
  }, [prefillMachine]);

  // Every migration entry point lands on this form, so it refuses here too.
  const [machines, setMachines] = useState<Machine[]>([]);
  const [nodes, setNodes] = useState<KaironNode[]>([]);
  const [machinesKnown, setMachinesKnown] = useState(false);
  useEffect(() => {
    const load = () => {
      api<Machine[]>('/api/v1/machines').then((r) => (setMachines(r ?? []), setMachinesKnown(true))).catch(() => {});
      api<KaironNode[]>('/api/v1/nodes').then((r) => setNodes(r ?? [])).catch(() => {});
    };
    load();
    const t = setInterval(load, 15000);
    return () => clearInterval(t);
  }, []);
  const chosen = machines.find((m) => m.metadata.name === form.machine && (m.metadata.namespace || currentNamespace()) === currentNamespace());
  const block = chosen ? migrateBlock(chosen, nodes) || liveBlock(form.strategy, chosen) || keptDiskBlock(form.strategy, chosen) : '';
  const unavailable = migrationUnavailable(nodes);
  const choices = machinesKnown ? machines.filter((m) => (m.metadata.namespace || currentNamespace()) === currentNamespace()).map((m) => migrateChoice(m, nodes, form.strategy)) : null;
  const evacuateBlock = unavailable || (evacuateNode && nodes.length > 0 && !nodes.some((n) => n.metadata.name === evacuateNode) ? `There is no node named ${evacuateNode}.` : '');
  const closeForm = () => {
    setCreating(false);
    setFormError('');
  };

  const refresh = () =>
    api<MachineMigration[]>('/api/v1/migrations').then((r) => (setItems(r ?? []), setLoaded(true), load.ok())).catch((e) => (load.fail(e), setLoaded(true)));

  // Stream-driven: a migration change refetches immediately; polling is
  // only the backstop (RAM-transfer progress isn't a watch event until the
  // controller writes status, so keep a short poll while disconnected).
  const live = useLiveChanges((c) => {
    if (c.kind === 'MachineMigration') refresh();
  });
  useEffect(() => {
    refresh();
    const t = setInterval(refresh, live ? 10000 : 3000);
    return () => clearInterval(t);
  }, [live]);

  const showNs = allNamespaces();
  const keyOf = (m: MachineMigration) => `${m.metadata.namespace || ''}/${m.metadata.name}`;
  const listed = items.find((m) => keyOf(m) === selected);
  const current = listed || (linked?.ref === selected ? linked?.migration : undefined) || null;
  useEffect(() => {
    if (!selected || !loaded || listed) return;
    const [ns, name] = selected.split('/');
    let cancelled = false;
    api<MachineMigration>(`/api/v1/migrations/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`)
      .then((migration) => !cancelled && setLinked({ ref: selected, migration }))
      .catch((e) => !cancelled && setLinked({ ref: selected, error: friendlyError(e) }));
    return () => {
      cancelled = true;
    };
  }, [selected, loaded, !!listed, items]);
  // A followed link lands on its migration, not on the top of the list.
  useEffect(() => {
    if (!current || scrollTo.current !== selected) return;
    scrollTo.current = null;
    detail.current?.scrollIntoView({ block: 'nearest' });
  }, [current, selected]);

  async function create(e: React.FormEvent) {
    e.preventDefault();
    if (block) return;
    if (
      stopsMachine(form.strategy) &&
      !(await ask({
        title: `Migrate ${form.machine} cold?`,
        body: coldMigrationBody(form.machine, chosen),
        confirmLabel: 'Stop and migrate',
        danger: !chosen || losesDisk(chosen),
      }))
    )
      return;
    setBusy(true);
    setFormError('');
    try {
      const body = createBody(form);
      await apiJSON('/api/v1/migrations', 'POST', body);
      setForm(EMPTY_FORM);
      setCreating(false);
      toast(`Migration of ${form.machine} requested`);
      await refresh();
    } catch (err) {
      setFormError(friendlyError(err));
    } finally {
      setBusy(false);
    }
  }

  // A retry is the same request in the form, where it is checked and, for a
  // cold move, confirmed like any other.
  function retryForm(mg: MachineMigration, strategy: string) {
    if ((mg.metadata.namespace || currentNamespace()) !== currentNamespace()) {
      toast(`Switch to namespace ${mg.metadata.namespace} to migrate ${mg.spec.machineName}`, 'err');
      return;
    }
    setForm({ ...EMPTY_FORM, machine: mg.spec.machineName, strategy, targetNode: mg.spec.targetNode ?? '', migrationNetwork: mg.spec.migrationNetwork ?? '' });
    setFormError('');
    setCreating(true);
  }

  async function evacuate() {
    if (!evacuateNode || evacuateBlock) return;
    if (!(await ask({ title: `Evacuate node "${evacuateNode}"?`, body: (
      <>
        <p>{evacuationBody(evacuateNode, machines)}</p>
        <BlastRadius url={evacuationBlastURL(evacuateNode)} />
      </>
    ), confirmLabel: 'Evacuate' }))) return;
    setEvacError('');
    setQueued('');
    setHeld([]);
    try {
      // A partly created batch answers 206 with the error in the body.
      const out = await apiJSON<EvacuationAnswer>('/api/v1/migrations/evacuate', 'POST', { node: evacuateNode, strategy: 'cold' });
      const result = evacuationResult(evacuateNode, out);
      setQueued(result.queued);
      setEvacError(result.error);
      setHeld(result.held);
    } catch (err) {
      setEvacError(batchError(err));
    }
    await refresh();
  }

  return (
    <div className="grid">
      <NameSuggestions nodes />
      <div className="span4">
        <MigrationToolbar
          count={loaded ? items.length : undefined}
          unavailable={unavailable}
          evacuating={evacuating}
          onMigrate={() => setCreating(true)}
          onEvacuate={() => setEvacuating((v) => !v)}
          readOnly={isViewer()}
        />
        {load.error && <p role="alert" className="msg error">{load.error}</p>}
        {unavailable && <SetupSteps setup={MIGRATION_SETUP} />}
        {queued && <p className="msg" role="status">{queued}</p>}
        {held.length > 0 && (
          <ul className="oplist" aria-label="Machines held back">
            {held.map((h) => (
              <li key={`${h.namespace}/${h.name}`}>
                <code>{h.namespace}/{h.name}</code> {h.reason}
              </li>
            ))}
          </ul>
        )}
      </div>
      {evacuating && (
        <div className="card span4">
          <h3>Evacuate a node</h3>
          <p className="help">Creates one cold migration for each Machine on the node; each is stopped while it moves.{singleNodeNote(nodes) && ` ${singleNodeNote(nodes)}`}</p>
          <div className="toolbar" style={{ marginBottom: 0 }}>
            <input aria-label="Node to evacuate" list={NODE_LIST} aria-autocomplete="list" value={evacuateNode} onChange={(e) => setEvacuateNode(e.target.value)} placeholder="node name" />
            <button onClick={evacuate} disabled={!evacuateNode || !!evacuateBlock}>Evacuate (cold)</button>
          </div>
          {evacuateNode && <CommandHint label="evacuate this node" cli={cliFor({ method: 'POST', path: '/api/v1/migrations/evacuate', body: { node: evacuateNode, strategy: 'cold' } })} />}
          {evacuateBlock && !unavailable && <p className="help" role="status">{evacuateBlock}</p>}
          <ActionError error={evacError} />
        </div>
      )}

      <div className="card span4">
        <span className="eyebrow">MIGRATIONS</span>
        {items.length === 0 ? (
          <div className="table-empty">
            {!loaded ? (
              <span role="status">Loading…</span>
            ) : load.error ? (
              'Could not load this list.'
            ) : (
              <EmptyHint what="migrations" hint={unavailable ? 'Add a second node to move machines between nodes.' : isViewer() ? undefined : 'Use Migrate a machine above. Progress shows here as it runs.'} />
            )}
          </div>
        ) : (
          <table className="datatable">
            <thead>
              <tr>
                {showNs && <th>Namespace</th>}
                <th>Name</th>
                <th>Machine</th>
                <th>Strategy</th>
                <th>Source</th>
                <th>Target</th>
                <th>Phase</th>
              </tr>
            </thead>
            <tbody>
              {items.map((m) => (
                <tr key={keyOf(m)} onClick={() => select(keyOf(m))} style={{ cursor: 'pointer', background: selected === keyOf(m) ? 'var(--row-sel)' : undefined }}>
                  {showNs && <td>{m.metadata.namespace}</td>}
                  <td>
                    {/* The row is clickable for a pointer; this is the same action for the keyboard. */}
                    <button type="button" className="rowlink" aria-pressed={selected === keyOf(m)}>
                      {m.metadata.name}
                    </button>
                  </td>
                  <td>{m.spec.machineName}</td>
                  <td>{m.status?.effectiveStrategy || m.spec.strategy || '-'}</td>
                  <td>{m.status?.sourceNode || '-'}</td>
                  <td>{m.status?.targetNode || m.spec.targetNode || '-'}</td>
                  <td>
                    <span className={badgeClass(m.status?.phase || '')}>{m.status?.phase || 'Pending'}</span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>

      {current && (
        <div ref={detail} className="span4">
          <MigrationDetail key={keyOf(current)} migration={current} onChanged={refresh} onRetry={retryForm} />
        </div>
      )}
      {!current && selected && linked?.ref === selected && linked.error && (
        <p role="alert" className="msg error span4">Migration {selected} could not be shown: {linked.error}</p>
      )}

      {creating && (
        <Sheet title="Migrate a machine" onClose={closeForm}>
          {unavailable ? (
            <p className="help" role="status">Migration is unavailable. {unavailable}</p>
          ) : (
            <>
              {singleNodeNote(nodes) && <p className="help" role="status">{singleNodeNote(nodes)}</p>}
              <form onSubmit={create}>
                <div className="formgrid">
                  <Picker label="Machine" noun="machine" required quiet value={form.machine} onChange={(machine) => setForm((f) => ({ ...f, machine }))} choices={choices} placeholder="Search machines" />
                  <label>
                    Strategy
                    <select value={form.strategy} onChange={(e) => setForm({ ...form, strategy: e.target.value })}>
                      <option value="auto">auto (currently cold)</option>
                      <option value="live">live</option>
                      <option value="cold">cold</option>
                      <option value="adaptive">adaptive (experimental)</option>
                    </select>
                  </label>
                  <label>
                    Target node
                    <input list={NODE_LIST} aria-autocomplete="list" value={form.targetNode} onChange={(e) => setForm({ ...form, targetNode: e.target.value })} placeholder="empty lets the scheduler choose" />
                  </label>
                  <label>
                    Mode
                    <select value={form.mode} onChange={(e) => setForm({ ...form, mode: e.target.value })}>
                      <option value="pre-copy">pre-copy</option>
                      <option value="post-copy">post-copy</option>
                    </select>
                  </label>
                  <label>
                    Bandwidth (Mbps)
                    <input value={form.bandwidthMbps} onChange={(e) => setForm({ ...form, bandwidthMbps: e.target.value })} placeholder="0 = unlimited" />
                  </label>
                  <label>
                    Max downtime (ms)
                    <input value={form.maxDowntimeMs} onChange={(e) => setForm({ ...form, maxDowntimeMs: e.target.value })} />
                  </label>
                  <label>
                    Migration network
                    <input value={form.migrationNetwork} onChange={(e) => setForm({ ...form, migrationNetwork: e.target.value })} placeholder="empty uses the adapter default" />
                  </label>
                  {form.strategy === 'adaptive' && (
                    <>
                      <label>
                        Progress timeout
                        <input value={form.progressTimeout} onChange={(e) => setForm({ ...form, progressTimeout: e.target.value })} placeholder="policy or 30s" />
                      </label>
                      <label>
                        Compression
                        <select value={form.compression} onChange={(e) => setForm({ ...form, compression: e.target.value })}>
                          <option value="">policy default</option>
                          <option value="none">none</option>
                          <option value="zstd">zstd</option>
                          <option value="zlib">zlib</option>
                        </select>
                      </label>
                      <label>
                        <input type="checkbox" checked={form.autoConverge} onChange={(e) => setForm({ ...form, autoConverge: e.target.checked })} /> Auto-converge when stalled
                      </label>
                      <label title="After the switch the guest runs on the target; a failure then needs operator recovery instead of resuming the source.">
                        <input type="checkbox" checked={form.postCopy} onChange={(e) => setForm({ ...form, postCopy: e.target.checked })} /> Allow post-copy switch
                      </label>
                    </>
                  )}
                </div>
                <MigrateFormActions
                  busy={busy}
                  block={block ? `${chosen?.metadata.name} cannot be migrated now. ${block}` : ''}
                  error={formError}
                  onCancel={closeForm}
                />
                <CommandHint label="migrate this Machine" cli={cliFor({ method: 'POST', path: '/api/v1/migrations', ns: currentNamespace(), body: createBody(form) })} />
              </form>
            </>
          )}
        </Sheet>
      )}
    </div>
  );
}

function MigrationDetail({ migration, onChanged, onRetry }: { migration: MachineMigration; onChanged: () => void; onRetry: (mg: MachineMigration, strategy: string) => void }) {
  const st = migration.status || {};
  const pct = transferProgress(st.ramTransferred, st.ramTotal);
  const postCopyStarted = !!st.adaptive?.postCopyStarted;
  const cancellable = (st.phase === 'Starting' || st.phase === 'Running') && st.effectiveStrategy === 'live' && !migration.spec.cancel && !postCopyStarted;
  const p = st.progress;
  return (
    <div className="card span4">
      <span className="eyebrow">{migration.metadata.name}</span>
      <h3>
        {migration.spec.machineName} <span className={badgeClass(st.phase || '')}>{st.phase || 'Pending'}</span>
      </h3>
      {st.message && <p>{st.message}</p>}
      {st.phase !== 'Succeeded' && st.phase !== 'Cancelled' && (
        <WhyStuck kind="migration" namespace={migration.metadata.namespace || currentNamespace()} name={migration.metadata.name} version={`${st.phase} ${st.message}`} />
      )}
      {cancellable && !isViewer() && (
        <CommandHint label="cancel this migration" cli={cliFor({ method: 'POST', path: `/api/v1/migrations/${encodeURIComponent(migration.metadata.namespace || currentNamespace())}/${encodeURIComponent(migration.metadata.name)}/cancel` })} />
      )}
      {(() => {
        const advice = migrationAdvice(migration);
        return advice && (
          <section className="problem sev-warn">
            <p>{advice.plain}</p>
            {!isViewer() && (
              <div className="rowactions left">
                {advice.retry && <button onClick={() => onRetry(migration, migration.spec.strategy || 'auto')}>Try again…</button>}
                {advice.cold && <button onClick={() => onRetry(migration, 'cold')}>Try as a cold migration…</button>}
              </div>
            )}
          </section>
        );
      })()}
      <div className="grid" style={{ gridTemplateColumns: 'repeat(auto-fit, minmax(140px, 1fr))' }}>
        <div className="tile">
          <b>{formatBytes(st.ramTransferred)}</b>
          <span>RAM transferred</span>
        </div>
        <div className="tile">
          <b>{formatBytes(st.ramRemaining)}</b>
          <span>RAM remaining</span>
        </div>
        <div className="tile">
          <b>{formatBytes(st.ramTotal)}</b>
          <span>RAM total{pct !== null ? ` (${pct}%)` : ''}</span>
        </div>
        <div className="tile">
          <b>{formatDuration(st.totalTimeMs)}</b>
          <span>Total time</span>
        </div>
        <div className="tile">
          <b>{formatDuration(st.downtimeMs)}</b>
          <span>Downtime</span>
        </div>
        {/* Only a live migration whose destination was prepared has a data plane. */}
        {st.sessionID && st.effectiveStrategy !== 'cold' && (
          <div className={`tile ${st.dataPlaneEncrypted ? '' : 'warning-tile'}`}>
            <b>{st.dataPlaneEncrypted ? 'Encrypted' : 'Cleartext'}</b>
            <span>Data-plane transport</span>
          </div>
        )}
        {p && (
          <>
            <div className="tile">
              <b>{p.throughputMbps ?? 0} Mbps</b>
              <span>Throughput</span>
            </div>
            <div className="tile">
              <b>{p.dirtyRateMbps ?? 0} Mbps</b>
              <span>Dirty rate</span>
            </div>
            <div className="tile">
              <b>{formatDuration(p.expectedDowntimeMs)}</b>
              <span>Expected downtime</span>
            </div>
            <div className="tile">
              <b>{p.estimatedCompletionSeconds ? formatDuration(p.estimatedCompletionSeconds * 1000) : 'unknown'}</b>
              <span>Estimated finish</span>
            </div>
            {!!p.cpuThrottlePct && (
              <div className="tile">
                <b>{p.cpuThrottlePct}%</b>
                <span>vCPU throttle</span>
              </div>
            )}
            {!!p.compressionRatioPercent && (
              <div className="tile">
                <b>{(p.compressionRatioPercent / 100).toFixed(2)}x</b>
                <span>Compression ratio</span>
              </div>
            )}
          </>
        )}
      </div>

      {st.adaptive && <AdaptivePanel status={st.adaptive} />}

      {cancellable && !isViewer() && <CancelButton migration={migration} onChanged={onChanged} />}
      {migration.spec.cancel && (st.phase === 'Starting' || st.phase === 'Running') && (
        <p className="msg">
          {postCopyStarted
            ? 'Cancel requested, but post-copy has started: the source can no longer take the guest back, so the migration continues.'
            : "Cancel requested -- waiting for the source node's agent to abort the transfer."}
        </p>
      )}
      {st.phase === 'NeedsRecovery' && !isViewer() && <RecoveryPanel migration={migration} onChanged={onChanged} />}
    </div>
  );
}

function AdaptivePanel({ status }: { status: NonNullable<NonNullable<MachineMigration['status']>['adaptive']> }) {
  return (
    <TerminalFrame title="status.adaptive (experimental)">
      <div className="recovery-fields">
        <div>
          <span>Stage</span>
          <b>{status.stage || '-'}</b>
        </div>
        <div>
          <span>Bandwidth</span>
          <b>{status.bandwidthMbps ? `${status.bandwidthMbps} Mbps` : '-'}</b>
        </div>
        <div>
          <span>Downtime limit</span>
          <b>{formatDuration(status.downtimeLimitMs)}</b>
        </div>
        <div>
          <span>vCPU throttle ceiling</span>
          <b>{status.maxThrottlePct ? `${status.maxThrottlePct}%` : '-'}</b>
        </div>
        <div>
          <span>Post-copy</span>
          <b>{status.postCopyStarted ? 'started' : status.postCopyArmed ? 'armed' : 'off'}</b>
        </div>
      </div>
      {status.message && <p>{status.message}</p>}
      {(status.actions ?? []).length > 0 && (
        <table className="datatable">
          <tbody>
            {(status.actions ?? []).map((a, i) => (
              <tr key={i}>
                <td>{a.at}</td>
                <td>{a.action}</td>
                <td>{a.detail || ''}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </TerminalFrame>
  );
}

function CancelButton({ migration, onChanged }: { migration: MachineMigration; onChanged: () => void }) {
  const ask = useConfirm();
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState('');

  async function cancel() {
    if (
      !(await ask({
        title: 'Cancel this in-flight live migration?',
        body: 'The source and destination transfer will be aborted before the destination commits. The source runtime is left untouched and keeps running on its current node. This cannot be undone.',
        confirmLabel: 'Cancel migration',
      }))
    )
      return;
    setBusy(true);
    setMsg('');
    try {
      await apiJSON(`/api/v1/migrations/${migration.metadata.namespace || currentNamespace()}/${encodeURIComponent(migration.metadata.name)}/cancel`, 'POST', {});
      onChanged();
    } catch (err) {
      setMsg(friendlyError(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="formactions" style={{ marginTop: 16 }}>
      <button className="danger" disabled={busy} onClick={cancel}>
        {busy ? 'Cancelling...' : 'Cancel migration'}
      </button>
      {msg && <span role="alert" className="msg error">{msg}</span>}
    </div>
  );
}

const ACTIONS = ['ConfirmDestinationCommitted', 'ConfirmDestinationNotCommitted', 'ForceAbort'];
const DIAGNOSES = ['DestinationCommitted', 'DestinationNotCommitted', 'Unknown'];

function RecoveryPanel({ migration, onChanged }: { migration: MachineMigration; onChanged: () => void }) {
  const [action, setAction] = useState('');
  const [diagnosis, setDiagnosis] = useState('');
  const ask = useConfirm();
  const [reason, setReason] = useState('');
  const [msg, setMsg] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const r = migration.status?.recovery;

  async function submit() {
    if (!action || !diagnosis || !reason) return;
    const consequence =
      action === 'ForceAbort'
        ? 'the destination session will be aborted and this migration will be marked Failed; the SOURCE runtime is deliberately left untouched'
        : action === 'ConfirmDestinationCommitted'
          ? 'Kairon will treat the destination as the live copy and proceed with cutover; do this only if you have confirmed the destination guest is actually running'
          : 'Kairon will retry the commit and, if it fails again, mark this migration Failed without deleting the source runtime';
    if (!(await ask({ title: `Apply recovery action "${action}"?`, body: `${consequence}. This cannot be undone.`, confirmLabel: 'Apply action' }))) return;
    setBusy(true);
    setMsg('');
    setError('');
    try {
      await apiJSON(`/api/v1/migrations/${migration.metadata.namespace || currentNamespace()}/${encodeURIComponent(migration.metadata.name)}/recover`, 'POST', {
        action,
        acknowledgedDiagnosis: diagnosis,
        reason,
      });
      setMsg('Recovery requested -- the source node agent will validate and apply it on its next reconcile.');
      onChanged();
    } catch (err) {
      setError(friendlyError(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="recovery-block">
      <h3>NeedsRecovery -- operator action required</h3>
      <p>
        {migration.status?.adaptive?.postCopyStarted
          ? 'The transfer failed after post-copy started, so the guest\'s memory is split between source and destination. Kairon neither resumed the source nor aborted the destination; inspect both nodes and the diagnosis below before choosing an action.'
          : 'The source transfer completed but the destination commit was ambiguous. Kairon has deliberately stopped reconciling this migration until you attest what actually happened -- see the current diagnosis below before choosing an action.'}
      </p>
      <TerminalFrame title="status.recovery (live diagnosis)">
        <div className="recovery-fields">
          <div>
            <span>Source runtime status</span>
            <b>{r?.sourceRuntimeStatus || '-'}</b>
          </div>
          <div>
            <span>Destination session phase</span>
            <b>{r?.destinationSessionPhase || '-'}</b>
          </div>
          <div>
            <span>Destination runtime found</span>
            <b>{r?.destinationRuntimeFound ? 'Yes' : 'No'}</b>
          </div>
          <div>
            <span>Destination runtime status</span>
            <b>{r?.destinationRuntimeStatus || '-'}</b>
          </div>
          <div>
            <span>Diagnosed at</span>
            <b>{r?.diagnosedAt || '-'}</b>
          </div>
        </div>
      </TerminalFrame>

      <div className="formgrid" style={{ marginTop: 16 }}>
        <label>
          Action
          <select value={action} onChange={(e) => setAction(e.target.value)}>
            <option value="">select...</option>
            {ACTIONS.map((a) => (
              <option key={a} value={a}>
                {a}
              </option>
            ))}
          </select>
        </label>
        <label>
          Acknowledged diagnosis
          <select value={diagnosis} onChange={(e) => setDiagnosis(e.target.value)}>
            <option value="">select...</option>
            {DIAGNOSES.map((d) => (
              <option key={d} value={d}>
                {d}
              </option>
            ))}
          </select>
        </label>
        <label className="full">
          Reason (what you observed -- required)
          <input value={reason} onChange={(e) => setReason(e.target.value)} placeholder="e.g. confirmed via FluxVM status that the destination guest is running" />
        </label>
      </div>
      <div className="formactions">
        <button className="danger" disabled={!action || !diagnosis || !reason || busy} onClick={submit}>
          {busy ? 'Applying...' : 'Apply recovery action'}
        </button>
        {msg && <span className="msg" role="status">{msg}</span>}
      </div>
      <CommandHint label="apply this recovery action" cli={cliFor({ method: 'POST', path: `/api/v1/migrations/${encodeURIComponent(migration.metadata.namespace || currentNamespace())}/${encodeURIComponent(migration.metadata.name)}/recover`, body: { action, acknowledgedDiagnosis: diagnosis, reason } })} />
      <ActionError error={error} />
    </div>
  );
}
