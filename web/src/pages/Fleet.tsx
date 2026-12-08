// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { api, apiErrorText, apiJSON, isAdmin, isViewer } from '../api';
import { useConfirm } from '../components/Confirm';
import SetupSteps from '../components/SetupSteps';
import { FLEET_SETUP } from '../lib/setup';
import { EmptyState } from '../components/ui';
import EmptyHint from '../components/EmptyHint';
import { currentNamespace } from '../lib/namespace';
import { badgeClass } from '../lib/phase';
import { factsOf, FleetStatus, isStale } from '../lib/fleet';

const RESOURCES = [
  ['machineautoscalers', 'Autoscalers'], ['machinebalancepolicies', 'Balancing'],
  ['machinebackupgroups', 'Backup groups'], ['machinerecoveryplans', 'Recovery plans'],
  ['machineimportplans', 'Import campaigns'], ['machinetemplateversions', 'Templates'],
  ['machinetemplateclaims', 'Template claims'], ['machinevirtualnetworks', 'Virtual networks'],
  ['machinenetworkclaims', 'Address claims'], ['machineusageledgers', 'Usage ledgers'],
  ['machinehaprofiles', 'HA profiles'], ['nodefencerequests', 'Fence requests'],
];
interface FleetObject { kind: string; metadata: { name: string; namespace: string }; spec: unknown; status?: FleetStatus }

export default function Fleet() {
  // The namespace follows the picker in the top bar, like every other page.
  const namespace = currentNamespace();
  const [resource, setResource] = useState('machineautoscalers');
  const [items, setItems] = useState<FleetObject[]>([]);
  const [error, setError] = useState('');
  const [notEnabled, setNotEnabled] = useState(false);
  const [request, setRequest] = useState('');
  const [busy, setBusy] = useState(false);
  const [revision, setRevision] = useState(0);
  const label = RESOURCES.find(([r]) => r === resource)?.[1] ?? resource;
  useEffect(() => {
    let active = true; setError(''); setItems([]);
    api<FleetObject[]>(`/api/v1/fleet/${resource}?namespace=${encodeURIComponent(namespace)}`)
      .then(rows => { if (active) setItems(rows ?? []); })
      .catch(e => {
        if (!active) return;
        const t = apiErrorText(e);
        if (t.includes('not enabled')) setNotEnabled(true);
        else setError(t);
      });
    return () => { active = false; };
  }, [namespace, resource, revision]);
  async function create() {
    setBusy(true); setError('');
    try { await apiJSON(`/api/v1/fleet/${resource}?namespace=${encodeURIComponent(namespace)}`, 'POST', JSON.parse(request)); setRequest(''); setRevision(r => r + 1); }
    catch (e) { setError(e instanceof SyntaxError ? 'The resource must be valid JSON.' : apiErrorText(e)); } finally { setBusy(false); }
  }
  const ask = useConfirm();
  async function remove(o: FleetObject) {
    const name = o.metadata.name;
    if (!(await ask({ title: `Delete ${o.kind || label} "${name}"?`, body: 'The controller stops acting on it. What it owns may be deleted with it: check its documentation first.', confirmLabel: 'Delete', typeName: name }))) return;
    setError('');
    try {
      await api(`/api/v1/fleet/${resource}/${encodeURIComponent(o.metadata.namespace)}/${encodeURIComponent(name)}`, { method: 'DELETE' });
      setRevision(r => r + 1);
    } catch (e) {
      setError(apiErrorText(e));
    }
  }
  if (notEnabled) {
    return (
      <>
        <EmptyState title="Fleet operations are not enabled">
          Set <code>fleet.enabled=true</code> in the Helm chart (it also needs the validating webhook) to use autoscaling, balancing, backup groups,
          recovery plans and VM templates.
        </EmptyState>
        <SetupSteps setup={FLEET_SETUP} open />
      </>
    );
  }
  return (
    <div className="grid">
      <div className="card span4">
        <span className="eyebrow">FLEET RESOURCES</span>
        <p>Plans show their current state and any blocked prerequisite.</p>
        <div className="filters">
          <label>Resource
            <select value={resource} onChange={e => setResource(e.target.value)}>{RESOURCES.filter(([r]) => isAdmin() || !['machinehaprofiles', 'nodefencerequests'].includes(r)).map(([r, l]) => <option value={r} key={r}>{l}</option>)}</select>
          </label>
          <button onClick={() => setRevision(r => r + 1)}>Refresh</button>
        </div>
        {error && <p role="alert" className="msg error">{error}</p>}
        <div className="fleetgrid">{items.map(o => {
          const phase = o.status?.phase || 'Pending';
          const facts = factsOf(o.status);
          return <article className="healthcard fleetcard" key={`${o.metadata.namespace}/${o.metadata.name}`}>
            <header><strong>{o.metadata.name}</strong><span className={badgeClass(phase)}>{phase}</span></header>
            {o.status?.message && <p className="fleetmsg">{o.status.message}</p>}
            {isStale(o.status) && <p className="msg error">Telemetry is stale; decisions may be on old data.</p>}
            {facts.length > 0 && <dl className="fleetfacts">{facts.map(f => <div key={f.label}><dt>{f.label}</dt><dd>{f.value}</dd></div>)}</dl>}
            {isAdmin() && !isViewer() && <button className="sm danger" onClick={() => remove(o)}>Delete</button>}
          </article>;
        })}</div>
        {!items.length && !error && <p className="msg"><EmptyHint what={`resources of type ${label}`} /></p>}
        {(isAdmin() || ['machinetemplateclaims', 'machinenetworkclaims'].includes(resource)) && (
          <details>
            <summary>Create a resource</summary>
            <p className="msg">Paste a resource from the documented examples. Changes take effect when the controller processes them.</p>
            <textarea aria-label="Resource JSON" rows={10} value={request} onChange={e => setRequest(e.target.value)} />
            <div className="formactions"><button className="primary" disabled={busy || !request.trim()} onClick={create}>{busy ? 'Creating…' : 'Create'}</button></div>
          </details>
        )}
      </div>
    </div>
  );
}
