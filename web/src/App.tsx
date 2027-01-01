// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import GlobalNav from './components/GlobalNav';
import CommandPalette, { machineVerbEntries, pageEntries, PaletteEntry, startEntries } from './components/CommandPalette';
import { ToastProvider } from './components/Toast';
import { ConfirmProvider } from './components/Confirm';
import { clearSessionExpired, markSessionExpired } from './lib/session';
import { watchScrollFocus } from './lib/scrollfocus';
import { machinePhase } from './lib/machineState';
import { currentNamespace, namespaceView, NAMESPACE_EVENT } from './lib/namespace';
import { formatHash, parseHash } from './lib/route';
import { machineRoute } from './lib/machineRoute';
import { Page } from './lib/nav';
import { applyTheme, storedTheme } from './lib/theme';
import Overview from './pages/Overview';
import Fleet from './pages/Fleet';
import Machines from './pages/Machines';
import Migrations from './pages/Migrations';
import Snapshots from './pages/Snapshots';
import Restores from './pages/Restores';
import Exports from './pages/Exports';
import Quotas from './pages/Quotas';
import DisruptionBudgets from './pages/DisruptionBudgets';
import MachineSets from './pages/MachineSets';
import InstanceTypes from './pages/InstanceTypes';
import MigrationPolicies from './pages/MigrationPolicies';
import SnapshotSchedules from './pages/SnapshotSchedules';
import NetworkPolicies from './pages/NetworkPolicies';
import SecurityGroups from './pages/SecurityGroups';
import Nodes from './pages/Nodes';
import System from './pages/System';
import SelfTest from './pages/SelfTest';
import Topology from './pages/Topology';
import NetworkOverview from './pages/NetworkOverview';
import Account from './pages/Account';
import Assistant from './pages/Assistant';
import Login from './pages/Login';
import OIDCCallback from './pages/OIDCCallback';
import { api, isViewer, logout, SESSION_CHANGED_EVENT, token, UNAUTHORIZED_EVENT, username, usingDefaultPassword } from './api';
import { KaironNode, Machine } from './types';
import Storage from './pages/Storage';
import Pools from './pages/Pools';
import AgentSessions from './pages/AgentSessions';
import Images from './pages/Images';
import Backups from './pages/Backups';
import BackupPolicies from './pages/BackupPolicies';
import { PageHero } from './components/ui';
import PageNotFound from './components/PageNotFound';
import { groupOf, NAV, NavItem } from './lib/nav';

export default function App() {
  const initial = parseHash(window.location.hash);
  const [page, setPageState] = useState<Page>(initial.page);
  // The Machine whose full page is open, "" elsewhere; it has its own heading.
  const machineOf = () => machineRoute(window.location.hash, currentNamespace())?.ref ?? '';
  const [openMachineRef, setOpenMachineRef] = useState(machineOf);
  const [unknown, setUnknown] = useState(initial.unknown);
  const [signedIn, setSignedIn] = useState(!!token());
  const [weakPassword, setWeakPassword] = useState(usingDefaultPassword());
  useEffect(() => {
    const sync = () => setWeakPassword(usingDefaultPassword());
    window.addEventListener(SESSION_CHANGED_EVENT, sync);
    return () => window.removeEventListener(SESSION_CHANGED_EVENT, sync);
  }, []);
  const [prefillMachine, setPrefillMachine] = useState('');
  const [prefillSnapshot, setPrefillSnapshot] = useState('');
  const [palette, setPalette] = useState(false);
  // The selected namespace view (a namespace, or all); changing it remounts the page (see <main key>).
  const [ns, setNs] = useState(namespaceView());
  useEffect(() => {
    const onNs = () => setNs(namespaceView());
    window.addEventListener(NAMESPACE_EVENT, onNs);
    return () => window.removeEventListener(NAMESPACE_EVENT, onNs);
  }, []);
  const [machines, setMachines] = useState<Machine[]>([]);
  const [nodes, setNodes] = useState<KaironNode[]>([]);
  const [health, setHealth] = useState<'ok' | 'bad' | 'unknown'>('unknown');
  // No client-side router elsewhere in this app -- this one path is the
  // sole exception, since the OIDC callback (see internal/uiapi/oidc.go)
  // has to land somewhere real rather than at whatever page the operator
  // happened to be on when they clicked "Sign in with SSO". Mutable (not
  // a one-time lazy useState) because onDone() below must be able to turn
  // it back off once handled -- otherwise this stays true for the rest of
  // the page's life (window.location.pathname doesn't get re-read after
  // the initial render just because history.replaceState changed it), and
  // OIDCCallback renders nothing on success, leaving the screen blank
  // forever until a manual reload.
  const [onOIDCCallback, setOnOIDCCallback] = useState(() => window.location.pathname === '/oidc/callback');

  useEffect(() => applyTheme(storedTheme()), []);
  useEffect(() => watchScrollFocus(document.body), []);

  // Hash routing: keep `page` and location.hash in sync both ways so the
  // back button and shared links work.
  const setPage = useCallback((p: Page) => {
    setPageState(p);
    const h = formatHash({ page: p });
    if (window.location.hash !== h) window.location.hash = h;
    setOpenMachineRef('');
    setUnknown(undefined);
    window.scrollTo({ top: 0 });
  }, []);
  useEffect(() => {
    const onHash = () => {
      const route = parseHash(window.location.hash);
      setPageState(route.page);
      setUnknown(route.unknown);
      setOpenMachineRef(machineOf());
    };
    window.addEventListener('hashchange', onHash);
    return () => window.removeEventListener('hashchange', onHash);
  }, []);

  useEffect(() => {
    // Fired by api.ts on any 401, from anywhere in the app -- a stale or
    // revoked session bounces straight back to the login screen instead of
    // leaving the dashboard up with every action silently failing.
    const onUnauthorized = () => (markSessionExpired(), setSignedIn(false));
    window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
  }, []);

  // Signing in or out in another tab applies here too.
  useEffect(() => {
    const onStorage = (e: StorageEvent) => (e.key === null || e.key === 'kairon-token') && setSignedIn(!!token());
    window.addEventListener('storage', onStorage);
    return () => window.removeEventListener('storage', onStorage);
  }, []);

  // Control-plane heartbeat (nav dot) + machine list for the palette.
  useEffect(() => {
    if (!signedIn) return;
    let cancelled = false;
    const tick = () => {
      api('/api/v1/overview')
        .then(() => !cancelled && setHealth('ok'))
        .catch(() => !cancelled && setHealth('bad'));
      api<Machine[]>('/api/v1/machines')
        .then((m) => !cancelled && setMachines(m))
        .catch(() => {});
      api<KaironNode[]>('/api/v1/nodes')
        .then((n) => !cancelled && setNodes(n ?? []))
        .catch(() => {});
    };
    tick();
    const t = setInterval(tick, 15000);
    return () => {
      cancelled = true;
      clearInterval(t);
    };
  }, [signedIn, ns]);

  // Global shortcuts: ⌘/Ctrl+K or "/" palette, ⌘/Ctrl+J assistant, Esc closes.
  useEffect(() => {
    if (!signedIn) return;
    const onKey = (e: KeyboardEvent) => {
      const mod = e.metaKey || e.ctrlKey;
      const typing = /^(INPUT|TEXTAREA|SELECT)$/.test((e.target as HTMLElement)?.tagName) || (e.target as HTMLElement)?.isContentEditable;
      if (mod && e.key.toLowerCase() === 'k') (e.preventDefault(), setPalette((p) => !p));
      else if (mod && e.key.toLowerCase() === 'j') (e.preventDefault(), setPage('assistant'));
      else if (e.key === '/' && !typing && !mod) (e.preventDefault(), setPalette(true));
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [signedIn, setPage]);

  const entries = useMemo<PaletteEntry[]>(() => {
    const pages = pageEntries(setPage);
    const openMachine = (m: Machine) => {
      window.location.hash = formatHash({ page: 'machines', target: `${m.metadata.namespace}/${m.metadata.name}` });
    };
    const ms = machines.map<PaletteEntry>((m) => ({
      key: 'machine:' + m.metadata.namespace + '/' + m.metadata.name,
      group: 'Machines',
      label: m.metadata.name,
      hint: machinePhase(m),
      tone: 'violet',
      run: () => openMachine(m),
    }));
    const actions: PaletteEntry[] = [
      {
        key: 'action:new-machine',
        group: 'Actions',
        label: 'New machine',
        hint: 'Create a VM',
        tone: 'violet',
        run: () => {
          setPage('machines');
          setTimeout(() => window.dispatchEvent(new Event('kairon:new-machine')), 60);
        },
      },
      // Kept as an action instead of a banner on every page.
      {
        key: 'action:change-password',
        group: 'Actions',
        label: 'Change password',
        hint: weakPassword ? 'You are on the default lab password' : 'Account',
        tone: 'rose',
        run: () => setPage('account'),
      },
    ];
    // A read-only account is offered no action that would be refused.
    const offered = isViewer()
      ? actions.filter((a) => a.key === 'action:change-password')
      : [...actions, ...startEntries(machines, openMachine), ...machineVerbEntries(machines, goMigrate, goSnapshot, nodes)];
    return [...offered, ...pages, ...ms];
  }, [machines, nodes, setPage, weakPassword]);

  function goMigrate(machine: string) {
    setPrefillMachine(machine);
    setPage('migrations');
  }
  function goSnapshot(machine: string) {
    setPrefillMachine(machine);
    setPage('snapshots');
  }
  function goRestore(snapshot: string) {
    setPrefillSnapshot(snapshot);
    setPage('restores');
  }

  async function signOut() {
    const idpLogoutURL = await logout().catch(() => '');
    // Signing out of an already rejected session is still a sign-out, not an expiry.
    clearSessionExpired();
    setSignedIn(false);
    // SSO with provider logout on: leave to the identity provider to end its session too.
    if (idpLogoutURL) window.location.assign(idpLogoutURL);
  }

  // Hooks must run on every render, so this sits above the sign-in early returns.
  const machineName = openMachineRef.slice(openMachineRef.indexOf('/') + 1);
  const pageTitle = signedIn && machineName ? `${machineName} · Kairon` : signedIn ? (page === 'overview' ? 'Kairon' : `${(groupOf(page)?.items as readonly NavItem[] | undefined)?.find((i) => i.id === page)?.label ?? (page === 'account' ? 'Account' : 'Kairon')} · Kairon`) : 'Sign in · Kairon';
  useEffect(() => {
    document.title = pageTitle;
  }, [pageTitle]);
  // After a page change focus moves to the content, so keyboard and screen
  // reader users start at the new page rather than at the nav they just used.
  const firstPage = useRef(true);
  useEffect(() => {
    if (firstPage.current) {
      firstPage.current = false;
      return;
    }
    if (signedIn) document.getElementById('main')?.focus({ preventScroll: true });
  }, [page, openMachineRef, signedIn]);
  function skipToMain(e: React.MouseEvent) {
    e.preventDefault();
    document.getElementById('main')?.focus();
  }

  if (onOIDCCallback) {
    return (
      <OIDCCallback
        onDone={() => {
          window.history.replaceState(null, '', '/');
          setSignedIn(true);
          setOnOIDCCallback(false);
        }}
      />
    );
  }

  if (!signedIn) {
    return <Login onSignedIn={() => setSignedIn(true)} />;
  }

  const body = {
    overview: <Overview />,
    fleet: <Fleet />,
    machines: <Machines onMigrate={goMigrate} onSnapshot={goSnapshot} />,
    migrations: <Migrations prefillMachine={prefillMachine} onPrefillUsed={() => setPrefillMachine('')} />,
    snapshots: <Snapshots prefillMachine={prefillMachine} onRestore={goRestore} />,
    restores: <Restores prefillSnapshot={prefillSnapshot} />,
    exports: <Exports />,
    quotas: <Quotas />,
    'disruption-budgets': <DisruptionBudgets />,
    machinesets: <MachineSets />,
    instancetypes: <InstanceTypes />,
    'migration-policies': <MigrationPolicies />,
    'snapshot-schedules': <SnapshotSchedules />,
    'network-policies': <NetworkPolicies />,
    'security-groups': <SecurityGroups />,
    nodes: <Nodes />,
    topology: <Topology />,
    system: <System />,
    selftest: <SelfTest />,
    network: <NetworkOverview />,
    storage: <Storage />,
    pools: <Pools />,
    'agent-sessions': <AgentSessions />,
    images: <Images />,
    backups: <Backups />,
    'backup-policies': <BackupPolicies />,
    assistant: <Assistant />,
    account: <Account />,
  }[page];

  const group = groupOf(page);
  const item = group && (group.items as readonly NavItem[]).find((i) => i.id === page);
  const title = page === 'account' ? 'Account' : item?.label ?? 'Kairon';
  const lede = page === 'account' ? 'Your session, password and sign-out.' : item?.blurb;
  void NAV;

  return (
    <ToastProvider>
     <ConfirmProvider>
      <a className="skiplink" href="#main" onClick={skipToMain}>
        Skip to content
      </a>
      <GlobalNav page={page} go={setPage} username={username()} health={health} onSearch={() => setPalette(true)} onSignOut={signOut} />
      <main className="stage" id="main" tabIndex={-1} key={ns}>
        {unknown !== undefined && <PageNotFound path={unknown} />}
        {unknown === undefined && !openMachineRef && (
          <PageHero
            kicker={page === 'overview' ? 'VM orchestration on FluxVM' : group?.group ?? 'Account'}
            title={page === 'overview' ? 'Run VMs on FluxVM from Kubernetes.' : title}
            lede={page === 'overview' ? 'Kairon manages FluxVM hosts as Kubernetes-native Machines. Migration needs a second Ready node; snapshots need disks on PersistentVolumeClaims.' : lede}
            glow={page === 'overview'}
            tone={group?.tone}
          />
        )}
        {unknown === undefined && body}
      </main>
      {palette && <CommandPalette entries={entries} onClose={() => setPalette(false)} />}
     </ConfirmProvider>
    </ToastProvider>
  );
}
