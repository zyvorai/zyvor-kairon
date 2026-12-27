// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useConfirm } from '../components/Confirm';
import Time from '../components/Time';
import { lazy, Suspense, useEffect, useRef, useState } from 'react';
import { api, apiJSON, getConfig, isAdmin, isViewer } from '../api';
import { ApiError } from '../lib/errors';
import { friendlyError } from '../lib/errors';
import { Machine, KaironNode } from '../types';
import { formatBytes } from '../lib/phase';
import { formatBalloon } from '../lib/capacity';
import { DEVICE_CLASSES, EMPTY_TELECOM, HUGEPAGE_SIZES, TOPOLOGY_POLICIES, emptyDevice, hasTelecomErrors, telecomBody, validateTelecom, type DeviceRow, type TelecomForm } from '../lib/machineTelecom';
import { machineHash, machineRoute, MACHINE_TABS, MachineRoute } from '../lib/machineRoute';
import { FullPageLink, MachineMissing, MachinePage } from '../components/MachineViews';
import { useLiveChanges } from '../lib/live';
import { PowerAction, undoFor, losesDisk, stopBody } from '../lib/undo';
import { deleteMachineBody } from '../lib/dataLoss';
import BlastRadius from '../components/BlastRadius';
import { machineBlastURL, type MachineAction } from '../lib/blastRadius';
import { forkBlock } from '../lib/fork';
import { imageError, sizeErrors } from '../lib/newMachine';
import { PRIORITY_MAX, PRIORITY_MIN, priorityError } from '../lib/priority';
import ActionError from '../components/ActionError';
import { Plus } from 'lucide-react';
import ResourceTable, { Column } from '../components/ResourceTable';
import Inspector, { KV } from '../components/Inspector';
import MachineOps from '../components/MachineOps';
import GuestFreeze from '../components/GuestFreeze';
import PortForwards from '../components/PortForwards';
import { SuspendedBanner, SuspendProcess } from '../components/ProcessSuspend';
import { restoreInProgress } from '../lib/checkpoint';
import { controlBlock } from '../lib/problems';
import { restartNote, restartState } from '../lib/restartPending';
import MigrateButton from '../components/MigrateButton';
import SnapshotButton from '../components/SnapshotButton';
import MachineTimeline from '../components/MachineTimeline';
import MachineMetrics from '../components/MachineMetrics';
import MachineActions from '../components/MachineActions';
import DeviceList from '../components/DeviceList';
import { agentExecBlock, guestFamily, qgaBlock } from '../lib/guestAgent';
import { diskRows, nicRows, runtimeConfigError } from '../lib/hotplug';
import MachineProblems from '../components/MachineProblems';
import PowerCycle from '../components/PowerCycle';
import { rowWarning } from '../lib/problems';
import SetupSteps from '../components/SetupSteps';
import { CONSOLE_SETUP } from '../lib/setup';
import MachineCheckpoints from '../components/MachineCheckpoints';
import { backupNowBlock } from '../lib/backup';
import { hasBeenPlaced, isDeleting, machinePhase, rowPowerAction, snapshotBlock } from '../lib/machineState';
import { doneVerb, expire, FAST_POLL_MS, isBusy, latestOnly, Pendings, settle, shownPhase, slowNote } from '../lib/powerPending';
import { DangerPower, HeaderPower, RowPower } from '../components/PowerControls';
import { machineNameError } from '../lib/machineName';
import Tabs, { Section } from '../components/Tabs';
import { reach } from '../lib/reach';
import { bootDisk } from '../lib/bootDisk';
import { HOST_MEMORY_NOTE } from '../lib/hostMemory';
import { currentUsage, sampledAt } from '../lib/usage';
import { unplacedReason } from '../lib/placement';
import MachinePlacement from '../components/MachinePlacement';
import MachineExpiry from '../components/MachineExpiry';
import CommandHint from '../components/CommandHint';
import MachineCommands from '../components/MachineCommands';
import WhyStuck, { mayBeStuck } from '../components/WhyStuck';
import { cliFor } from '../lib/commands';
import { EXPIRY_LOSES, LIFETIME_CHOICES, expiresAt, expiryAftermath, expiryText } from '../lib/expiry';
import Sheet from '../components/Sheet';
import { DoomedMap, markDoomed, recentlyDeleted, sameObject } from '../lib/deletion';
import { BACKENDS, NETWORKS, neverGotRuntime, recreateBlock, recreatePlan } from '../lib/recreate';
import { formatHash } from '../lib/route';
import { ImageField, ImageSelection, useImageChoices } from '../components/ImagePicker';
import { NoLoginAck, SizeFields } from '../components/NewMachineFields';
import { backendBlock } from '../lib/newMachine';
import { imageBody, OCI_CHOICE, PATH_CHOICE } from '../lib/imageChoices';
import { EmptyState, Status } from '../components/ui';
import { useToast } from '../components/Toast';
import Exec from './Exec';
import AgentFiles from './AgentFiles';
import Logs from './Logs';
import NetworkPanel from './NetworkPanel';
import { allNamespaces, currentNamespace } from '../lib/namespace';
import EmptyHint from '../components/EmptyHint';
import { useLoadError } from '../lib/loadErrors';
// Lazy-loaded: @xterm/xterm alone adds ~300kB to the bundle, not worth
// shipping to every visitor when only a Machine with
// spec.guestAgent.console even shows this button.
const TextConsole = lazy(() => import('./TextConsole'));
// noVNC is the other large dependency; load it only when a console is opened.
const Console = lazy(() => import('./Console'));

// QEMU is the only backend FluxVM gives a VNC display to at all (Cloud
// Hypervisor/Firecracker have no display device) -- an empty/"auto"
// backend defaults to qemu server-side, so both count as eligible too.
function consoleEligible(m: Machine): boolean {
  const backend = m.spec.runtime?.backend;
  return machinePhase(m) === 'Running' && (!backend || backend === 'qemu' || backend === 'auto');
}

// textConsoleEligible mirrors internal/uiapi/console.go's own
// spec.guestAgent.console check -- unlike consoleEligible above, this
// works on every backend, since FluxVM's own vsock console channel isn't
// tied to a QEMU-specific display device.
function textConsoleEligible(m: Machine): boolean {
  return machinePhase(m) === 'Running' && !!m.spec.guestAgent?.console;
}

// execEligible mirrors internal/uiapi/exec.go's own server-side checks
// that don't depend on the caller's identity (Running + guestAgent
// enabled) -- the admin-only check is applied separately via isAdmin(),
// since that's a property of who's looking at this page, not of the
// Machine. Unlike the VNC console, exec works for every backend: it rides
// FluxVM's real qemu-guest-agent channel, not a QEMU-specific display
// device.
function execEligible(m: Machine): boolean {
  return machinePhase(m) === 'Running' && !!m.spec.guestAgent?.enabled;
}

// logsEligible mirrors internal/uiapi/logs.go's own server-side check:
// a runtime just needs to have existed (Running or Paused), not
// currently Running specifically -- a Paused Machine's log file is still
// there on the node.
function logsEligible(m: Machine): boolean {
  return machinePhase(m) === 'Running' || machinePhase(m) === 'Paused';
}

function ToolRow({ name, desc, reason, onOpen }: { name: string; desc: string; reason: string; onOpen: () => void }) {
  return (
    <li className="toolrow">
      <div>
        <b>{name}</b>
        <span>{reason ? `${desc} Unavailable: ${reason}.` : desc}</span>
      </div>
      <button disabled={!!reason} onClick={onOpen}>Open</button>
    </li>
  );
}

interface CreateForm {
  name: string;
  cpu: string;
  memory: string;
  backend: string;
  network: string;
  netns: boolean;
  hostname: string;
  sshAuthorizedKey: string;
  forward: string;
  /** maxLifetimeSeconds as a string; '' means it does not expire. */
  lifetime: string;
}

const EMPTY_IMAGE: ImageSelection = { choice: '', path: '' };

const EMPTY_FORM: CreateForm = {
  name: '',
  cpu: '2',
  memory: '2Gi',
  backend: 'qemu',
  network: 'user',
  netns: false,
  hostname: '',
  sshAuthorizedKey: '',
  forward: '',
  lifetime: '',
};

// A Machine is addressed by "namespace/name": with the all-namespaces view the
// same name can exist in several namespaces.
const nsOf = (m: Machine) => m.metadata.namespace || currentNamespace();
const refOf = (m: Machine) => `${nsOf(m)}/${m.metadata.name}`;
const splitRef = (ref: string) => {
  const i = ref.indexOf('/');
  return { ns: ref.slice(0, i), name: ref.slice(i + 1) };
};
const readRoute = () => machineRoute(window.location.hash, currentNamespace());

// Kept outside the component so that leaving the page and coming back during a
// slow action does not offer the old button again. lists numbers the list
// requests those actions are compared against.
let pendingStore: Pendings = {};
const lists = latestOnly();
// Deletes this tab is waiting to see finished.
let doomedStore: DoomedMap = {};

const RECREATE_WAIT_MS = 10 * 60_000;
const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

// The Machine being replaced through the New machine form.
interface Recreate {
  ref: string;
  created?: string;
  lost: string[];
  /** Set once the old one is gone: submitting then only creates. */
  deleted?: boolean;
}

// Stopping many Machines previews the first few; the dialog says the rest were not checked.
const BULK_PREVIEWS = 5;

export default function Machines({ onMigrate, onSnapshot }: { onMigrate: (machine: string) => void; onSnapshot: (machine: string) => void }) {
  const ask = useConfirm();
  const [items, setItems] = useState<Machine[]>([]);
  // For callbacks that outlive the render they were made in (the Undo toast).
  const itemsRef = useRef(items);
  itemsRef.current = items;
  const [form, setForm] = useState<CreateForm>(EMPTY_FORM);
  const [noLoginOk, setNoLoginOk] = useState(false);
  // For marking backends no node can run; unknown nodes mark nothing.
  const [formNodes, setFormNodes] = useState<KaironNode[]>([]);
  const [telecom, setTelecom] = useState<TelecomForm>(EMPTY_TELECOM);
  const telecomErrors = validateTelecom(telecom, form.backend);
  const setDevice = (i: number, patch: Partial<DeviceRow>) => setTelecom({ ...telecom, devices: telecom.devices.map((d, j) => (j === i ? { ...d, ...patch } : d)) });
  const [msg, setMsg] = useState('');
  const [loaded, setLoaded] = useState(false);
  const load = useLoadError();
  const [busy, setBusy] = useState(false);
  const [consoleFor, setConsoleFor] = useState<string | null>(null);
  const [textConsoleFor, setTextConsoleFor] = useState<string | null>(null);
  const [execFor, setExecFor] = useState<string | null>(null);
  const [agentFilesFor, setAgentFilesFor] = useState<string | null>(null);
  const [logsFor, setLogsFor] = useState<string | null>(null);
  const [networkFor, setNetworkFor] = useState<string | null>(null);
  // priorityEdits holds an in-progress, not-yet-saved priority value per
  // Machine name -- keyed separately from `items` so a value the operator
  // is mid-typing never gets clobbered by the 5s poll in `refresh` (see
  // the useEffect below), the same reason `form`/create isn't derived
  // from `items` either.
  const [priorityEdits, setPriorityEdits] = useState<Record<string, string>>({});
  // consoleEnabled also gates exec: both ride the exact same kairon-ui ->
  // kairon-node relay (internal/consoleproxy), so a deployment either has
  // that relay configured or it doesn't -- see internal/uiapi/exec.go's
  // own doc comment.
  const [consoleEnabled, setConsoleEnabled] = useState(false);
  const [creating, setCreating] = useState(false);
  const [image, setImage] = useState<ImageSelection>(EMPTY_IMAGE);
  const images = useImageChoices(creating);
  // With nothing to pick from, the path field is the form.
  const imageValue = !images.loading && images.choices.length === 0 && image.choice !== OCI_CHOICE ? { ...image, choice: PATH_CHOICE } : image;
  useEffect(() => {
    if (creating) api<KaironNode[]>('/api/v1/nodes').then((r) => setFormNodes(r ?? [])).catch(() => setFormNodes([]));
  }, [creating]);
  // The Machine whose drawer is open, and the one whose full page is shown.
  const [selected, setSelected] = useState<string | null>(null);
  const selectedRef = useRef(selected);
  selectedRef.current = selected;
  const [recreate, setRecreateState] = useState<Recreate | null>(null);
  const recreateRef = useRef(recreate);
  const setRecreate = (next: Recreate | null) => {
    recreateRef.current = next;
    setRecreateState(next);
  };
  // Waiting for the old Machine to go before creating its replacement.
  const [replacing, setReplacing] = useState(false);
  const [route, setRoute] = useState<MachineRoute | null>(readRoute);
  const routeRef = useRef(route);
  routeRef.current = route;
  // The page's Machine when the list does not hold it (another namespace view).
  const [outside, setOutside] = useState<{ ref: string; machine?: Machine; error?: string }>();
  const [checked, setChecked] = useState<Set<string>>(new Set());
  // Switching tabs rewrites the address without adding a history entry, so Back
  // leaves the Machine rather than walking through its tabs.
  const setTab = (tab: string) => {
    if (!route) return;
    window.history.replaceState(null, '', machineHash(route.ref, tab));
    setRoute({ ...route, tab });
  };
  const toast = useToast();
  // pendingStore is the synchronous truth (a second click can arrive before the
  // next render); the state only triggers rendering.
  const [pending, setPendingState] = useState<Pendings>(pendingStore);
  const setPending = (next: Pendings) => {
    pendingStore = next;
    setPendingState(next);
  };
  const dropPending = (ref: string) => {
    const { [ref]: _, ...rest } = pendingStore;
    setPending(rest);
  };

  // Palette "New machine" and #/machines/<ns>/<name> deep links.
  useEffect(() => {
    const onNew = () => !isViewer() && setCreating(true);
    const onHash = () => {
      const next = readRoute();
      setRoute(next);
      if (next) setSelected(null);
    };
    window.addEventListener('kairon:new-machine', onNew);
    window.addEventListener('hashchange', onHash);
    return () => {
      window.removeEventListener('kairon:new-machine', onNew);
      window.removeEventListener('hashchange', onHash);
    };
  }, []);

  const fetchOne = async (ref: string) => {
    const { ns, name } = splitRef(ref);
    try {
      return { ref, machine: await api<Machine>(`/api/v1/machines/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`) };
    } catch (e) {
      const gone = e instanceof ApiError && e.status === 404;
      return { ref, gone, error: gone ? 'It was not found. It may have been deleted.' : friendlyError(e) };
    }
  };

  const refresh = () => {
    const request = lists.next();
    return api<Machine[]>('/api/v1/machines')
      .then(async (r) => {
        const listed = r ?? [];
        const want = routeRef.current?.ref;
        const missing = [...new Set([want, ...Object.keys(doomedStore)])].filter((ref): ref is string => !!ref && !listed.some((x) => refOf(x) === ref));
        const fetched = await Promise.all(missing.map(fetchOne));
        if (!lists.accept(request)) return;
        const answers = new Map(fetched.map((x) => [x.ref, x]));
        reportDeleted(listed, answers);
        const machines = markDoomed(listed, doomedStore, refOf);
        let extra = want ? answers.get(want) : undefined;
        if (extra?.machine) extra = { ...extra, machine: markDoomed([extra.machine], doomedStore, refOf)[0] };
        setOutside(extra);
        setItems(machines);
        setLoaded(true);
        load.ok();
        const known = extra?.machine ? [...machines, extra.machine] : machines;
        const { next, done } = settle(pendingStore, new Map(known.map((x) => [refOf(x), x])), request);
        setPending(next);
        for (const { ref, pending: p } of done) {
          if (p.quiet) continue;
          const back = p.undo;
          toast(`${doneVerb(p.action)} ${splitRef(ref).name}`, 'ok', back ? () => void power(ref, back, true) : undefined);
        }
      })
      .catch((e) => {
        if (!lists.accept(request)) return;
        load.fail(e);
        setLoaded(true);
      });
  };

  // reportDeleted says when a Machine being deleted is gone, and leaves its
  // page or drawer. It also starts watching one on screen that someone else
  // is deleting.
  function reportDeleted(listed: Machine[], answers: Map<string, { machine?: Machine; gone?: boolean }>) {
    const find = (ref: string) => listed.find((x) => refOf(x) === ref) ?? answers.get(ref)?.machine;
    for (const ref of [routeRef.current?.ref, selectedRef.current]) {
      const x = ref ? find(ref) : undefined;
      if (ref && x && isDeleting(x)) doomedStore = { ...doomedStore, [ref]: { created: x.metadata.creationTimestamp, since: x.metadata.deletionTimestamp! } };
    }
    for (const [ref, d] of Object.entries(doomedStore)) {
      const x = find(ref);
      // Anything but a 404 or a newer object of that name proves nothing.
      if (x ? sameObject(d, x) : !answers.get(ref)?.gone) continue;
      const { [ref]: _, ...rest } = doomedStore;
      doomedStore = rest;
      // A replacement reports for itself and keeps the page.
      if (recreateRef.current?.ref === ref) continue;
      toast(`Deleted ${splitRef(ref).name}`);
      if (selectedRef.current === ref) setSelected(null);
      if (routeRef.current?.ref === ref && !x) window.location.replace(formatHash({ page: 'machines' }));
    }
  }

  // Opening a page starts at its top, without the previous page's messages.
  const first = useRef(true);
  useEffect(() => {
    if (first.current) {
      first.current = false;
      return;
    }
    setMsg((m) => (m.startsWith('Console and exec are unavailable') ? m : ''));
    window.scrollTo({ top: 0 });
    if (route) refresh();
  }, [route?.ref]);

  // Live stream: a Machine change triggers a (debounced) refetch, so the
  // table updates in about a second; polling then only backstops it.
  const refreshTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const live = useLiveChanges((c) => {
    if (c.kind !== 'Machine') return;
    clearTimeout(refreshTimer.current);
    refreshTimer.current = setTimeout(refresh, 250);
  });
  useEffect(() => () => clearTimeout(refreshTimer.current), []);

  useEffect(() => {
    refresh();
    const t = setInterval(refresh, live ? 30000 : 5000);
    return () => clearInterval(t);
  }, [live]);

  // Poll faster while an action is in progress, and give up waiting on time
  // even if the lists keep failing.
  const waiting = Object.values(pending).some(isBusy) || items.some((x) => recentlyDeleted(x)) || (!!outside?.machine && recentlyDeleted(outside.machine));
  useEffect(() => {
    if (!waiting) return;
    const t = setInterval(() => {
      const next = expire(pendingStore, Date.now());
      if (next !== pendingStore) setPending(next);
      refresh();
    }, FAST_POLL_MS);
    return () => clearInterval(t);
  }, [waiting]);

  // A transient failure here used to hide every console button for the life of
  // the page, so retry a few times before giving up.
  useEffect(() => {
    let cancelled = false;
    let attempt = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const tryLoad = () =>
      getConfig()
        .then((cfg) => {
          if (cancelled) return;
          setConsoleEnabled(cfg.consoleEnabled);
          setMsg((m) => (m.startsWith('Console and exec are unavailable') ? '' : m));
        })
        .catch((e) => {
          if (cancelled) return;
          setConsoleEnabled(false);
          setMsg(`Console and exec are unavailable: ${friendlyError(e)}`);
          if (++attempt < 6) timer = setTimeout(tryLoad, 2000 * attempt);
        });
    tryLoad();
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, []);

  function closeForm() {
    // A replacement under way finishes by itself; closing would hide that.
    if (replacing) return;
    if (recreateRef.current) resetForm();
    setCreating(false);
  }

  function resetForm() {
    setForm(EMPTY_FORM);
    setNoLoginOk(false);
    setImage(EMPTY_IMAGE);
    setTelecom(EMPTY_TELECOM);
    setRecreate(null);
  }

  function openRecreate(old: Machine) {
    const plan = recreatePlan(old, isAdmin());
    setForm(plan.form);
    setNoLoginOk(false);
    setImage(plan.image);
    setTelecom(plan.telecom);
    setRecreate({ ref: refOf(old), created: old.metadata.creationTimestamp, lost: plan.lost });
    setMsg('');
    setSelected(null);
    setCreating(true);
  }

  // replaceOld deletes the failed Machine once its replacement's form is
  // complete and confirmed, and waits for it to be gone. False: stop here.
  async function replaceOld(old: Recreate): Promise<boolean> {
    const { ns, name } = splitRef(old.ref);
    const now = await fetchOne(old.ref);
    if (!now.machine && !now.gone) throw new Error(now.error);
    const m = now.machine;
    if (m) {
      if (!sameObject({ created: old.created, since: '' }, m)) throw new Error(`Another Machine named ${name} exists now. Nothing was deleted.`);
      if (!isDeleting(m) && (!neverGotRuntime(m) || recreateBlock(m))) throw new Error(`${name} is no longer a failed Machine without a VM. Nothing was deleted.`);
      if (!isDeleting(m)) {
        const lost = old.lost.length ? ` Not carried over: ${old.lost.join('; ')}.` : '';
        if (!(await ask({ title: `Delete and recreate "${name}"?`, body: asked(`The failed Machine is deleted, then created again from this form. It never got a VM, so no disk of its own is lost.${lost}`, old.ref, 'delete'), confirmLabel: 'Delete and recreate', typeName: name }))) return false;
      }
      setReplacing(true);
      if (!isDeleting(m)) await api(`/api/v1/machines/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`, { method: 'DELETE' });
      doomedStore = { ...doomedStore, [old.ref]: { created: m.metadata.creationTimestamp, since: m.metadata.deletionTimestamp ?? new Date().toISOString() } };
      void refresh();
      const deadline = Date.now() + RECREATE_WAIT_MS;
      for (;;) {
        // A failed read is not proof of anything: ask again.
        const r = await fetchOne(old.ref);
        if (r.gone) break;
        if (Date.now() > deadline) throw new Error(`${name} is still being deleted. Keep this form and press the button again later.`);
        await sleep(FAST_POLL_MS);
      }
    }
    setRecreate({ ...old, deleted: true });
    return true;
  }

  // createBody is what "Create machine" sends, and what its command is built
  // from.
  function createBody(): Record<string, unknown> {
    const { hostname, sshAuthorizedKey, forward, lifetime, ...base } = form;
    const body: Record<string, unknown> = { ...base, ...imageBody(imageValue.choice, imageValue.path, images.choices, imageValue.oci, imageValue.digest), ...telecomBody(telecom) };
    if (hostname) body.hostname = hostname;
    if (lifetime) body.maxLifetimeSeconds = Number(lifetime);
    if (sshAuthorizedKey.trim()) body.sshAuthorizedKeys = [sshAuthorizedKey.trim()];
    if (forward) {
      const [hostPort, guestPort] = forward.split(':').map((p) => Number(p.trim()));
      if (!hostPort || !guestPort) throw new Error('Port forward must be hostPort:guestPort, e.g. 2222:22');
      body.forwards = [{ hostPort, guestPort }];
    }
    return body;
  }

  function createCommand() {
    try {
      const ns = recreate ? splitRef(recreate.ref).ns : currentNamespace();
      return cliFor({ method: 'POST', path: '/api/v1/machines', ns, body: createBody() });
    } catch (e) {
      return { exact: false, note: e instanceof Error ? e.message : String(e) };
    }
  }

  async function create(e: React.FormEvent) {
    e.preventDefault();
    if (machineNameError(form.name)) {
      setMsg(`Invalid name. ${machineNameError(form.name)}`);
      return;
    }
    // Checked before anything is sent or, for a recreate, deleted.
    if (!form.sshAuthorizedKey.trim() && !noLoginOk) {
      setMsg('Add an SSH public key, or confirm that you want none.');
      return;
    }
    const imageBad = Object.values(imageError(imageValue.choice, imageValue.path, imageValue.oci, imageValue.digest)).filter(Boolean);
    if (imageBad.length) {
      setMsg(`Fix the image first. ${imageBad.join(' ')}`);
      return;
    }
    const sizeBad = sizeErrors(form.cpu, form.memory);
    if (sizeBad.length) {
      setMsg(sizeBad.join(' '));
      return;
    }
    if (hasTelecomErrors(telecomErrors)) {
      setMsg('Fix the highlighted CPU pinning, hugepages and devices fields first.');
      return;
    }
    setBusy(true);
    setMsg('');
    const old = recreateRef.current;
    try {
      const body = createBody();
      if (old && !old.deleted && !(await replaceOld(old))) return;
      // A replacement goes back to the namespace of the Machine it replaces.
      await apiJSON(old ? `/api/v1/machines?namespace=${encodeURIComponent(splitRef(old.ref).ns)}` : '/api/v1/machines', 'POST', body);
      resetForm();
      setCreating(false);
      toast(old ? `Machine ${form.name} deleted and created again` : `Machine ${form.name} created`);
      await refresh();
    } catch (err) {
      const gone = recreateRef.current?.deleted ? 'The old Machine is deleted, but the new one was not created. ' : '';
      setMsg(gone + friendlyError(err));
      if (gone) toast(`${form.name} was deleted but not created again: ${friendlyError(err)}`, 'err');
    } finally {
      setBusy(false);
      setReplacing(false);
    }
  }

  // asked is the question's own text, then what the action would affect.
  const asked = (body: string, ref: string, action: MachineAction, label?: string) => {
    const { ns, name } = splitRef(ref);
    return (
      <>
        <p>{body}</p>
        <BlastRadius url={machineBlastURL(ns, name, action)} label={label} />
      </>
    );
  };

  // Selection survives the 5s poll, but drops machines that no longer exist.
  const checkedItems = items.filter((x) => checked.has(refOf(x)));

  // send asks for one power action, tracking it until a list shows the result.
  // The pending entry is set before the POST so the buttons go off at once.
  async function send(ref: string, action: PowerAction, extra: { undo?: PowerAction; quiet?: boolean }) {
    const { ns, name } = splitRef(ref);
    const m = itemsRef.current.find((x) => refOf(x) === ref) ?? (outside?.ref === ref ? outside.machine : undefined);
    setPending({ ...pendingStore, [ref]: { action, from: m?.status?.phase ?? '', since: Date.now(), ...extra } });
    try {
      await api(`/api/v1/machines/${encodeURIComponent(ns)}/${encodeURIComponent(name)}/${action}`, { method: 'POST' });
    } catch (err) {
      dropPending(ref);
      throw err;
    }
    const p = pendingStore[ref];
    // Timed from the acceptance; only lists requested from now on count.
    if (p) setPending({ ...pendingStore, [ref]: { ...p, since: Date.now(), after: lists.issued() } });
  }

  async function bulkPower(action: 'start' | 'stop') {
    // Only act on machines whose own row offers this action.
    const eligible = (x: Machine) => rowPowerAction(x) === action && !isBusy(pendingStore[refOf(x)]);
    let targets = checkedItems.filter(eligible);
    if (targets.length === 0) {
      toast(`None of the selected machines can be ${action === 'stop' ? 'stopped' : 'started'}`, 'err');
      return;
    }
    const lost = targets.filter(losesDisk).length;
    if (action === 'stop' && !(await ask({ title: `Stop ${targets.length} machine${targets.length === 1 ? '' : 's'}?`, body: (
      <>
        <p>{stopBody(lost)}</p>
        {targets.slice(0, BULK_PREVIEWS).map((x) => {
          const { ns, name } = splitRef(refOf(x));
          return <BlastRadius key={refOf(x)} url={machineBlastURL(ns, name, 'stop')} label={name} />;
        })}
        {targets.length > BULK_PREVIEWS && <p>What the other {targets.length - BULK_PREVIEWS} would affect was not checked.</p>}
      </>
    ), confirmLabel: 'Stop', danger: lost > 0 }))) return;
    // Another action may have started while the question was open.
    targets = targets.filter(eligible);
    setMsg('');
    const failed: Machine[] = [];
    let reason = '';
    for (const x of targets) {
      try {
        await send(refOf(x), action, { quiet: true });
      } catch (err) {
        failed.push(x);
        reason ||= friendlyError(err);
      }
    }
    const done = targets.length - failed.length;
    const verb = action === 'stop' ? 'Stopping' : 'Starting';
    if (failed.length === 0) toast(`${verb} ${done} machine${done === 1 ? '' : 's'}…`);
    else {
      setMsg(reason);
      toast(`${verb} ${done}; failed: ${failed.map((x) => x.metadata.name).join(', ')}`, 'err');
    }
    setChecked(new Set(failed.map(refOf)));
    await refresh();
  }

  async function power(ref: string, action: PowerAction, isUndo = false) {
    const { name } = splitRef(ref);
    if (isBusy(pendingStore[ref])) return;
    // Stop and halt interrupt a running guest: ask first, like delete does.
    const lossy = action === 'stop' && losesDisk(items.find((x) => refOf(x) === ref) ?? (outside?.ref === ref ? outside.machine : undefined));
    if (!isUndo && action === 'stop' && !(await ask({ title: `Stop machine "${name}"?`, body: asked(stopBody(lossy ? 1 : 0), ref, 'stop'), confirmLabel: 'Stop', danger: lossy }))) return;
    if (action === 'halt' && !(await ask({ title: `Halt machine "${name}"?`, body: asked('The guest is powered off without a clean shutdown; unsaved guest data can be lost.', ref, 'halt'), confirmLabel: 'Halt' }))) return;
    if (isBusy(pendingStore[ref])) return;
    setMsg('');
    try {
      // Starting again does not bring a discarded disk back, so no Undo there.
      await send(ref, action, { undo: isUndo || lossy ? undefined : undoFor(action) });
      await refresh();
    } catch (err) {
      setMsg(friendlyError(err));
      toast(`${action} ${name} failed: ${friendlyError(err)}`, 'err');
    }
  }

  // setPriority patches spec.priority via the same single-field pattern
  // `power` above uses for spec.powerState -- kairon-ui's own counterpart
  // to `kaironctl edit machine NAME --priority N` (see
  // docs/guides/machine-placement.md's "Scheduling priority" section),
  // which until now was kaironctl/kubectl-only.
  async function setPriority(ref: string) {
    const { ns, name } = splitRef(ref);
    const raw = priorityEdits[ref];
    if (raw === undefined || priorityError(raw)) return;
    const priority = Number(raw);
    setMsg('');
    try {
      await apiJSON(`/api/v1/machines/${encodeURIComponent(ns)}/${encodeURIComponent(name)}/priority`, 'POST', { priority });
      setPriorityEdits((prev) => {
        const next = { ...prev };
        delete next[ref];
        return next;
      });
      await refresh();
    } catch (err) {
      setMsg(friendlyError(err));
    }
  }

  async function remove(ref: string) {
    const { ns, name } = splitRef(ref);
    if (!(await ask({ title: `Delete machine "${name}"?`, body: asked(deleteMachineBody(items.find((x) => refOf(x) === ref) ?? (outside?.ref === ref ? outside.machine : undefined)), ref, 'delete'), confirmLabel: 'Delete machine', typeName: name }))) return;
    setMsg('');
    try {
      const old = itemsRef.current.find((x) => refOf(x) === ref) ?? (outside?.ref === ref ? outside.machine : undefined);
      await api(`/api/v1/machines/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`, { method: 'DELETE' });
      doomedStore = { ...doomedStore, [ref]: { created: old?.metadata.creationTimestamp, since: new Date().toISOString() } };
      // Say so now, without waiting for the next list.
      setItems((list) => markDoomed(list, doomedStore, refOf));
      setOutside((o) => o?.machine && { ...o, machine: markDoomed([o.machine], doomedStore, refOf)[0] });
      toast(`Deleting ${name}…`);
      await refresh();
    } catch (err) {
      setMsg(friendlyError(err));
    }
  }

  const shown = route?.ref ?? selected;
  const selectedMachine = items.find((x) => refOf(x) === shown) ?? (outside?.ref === shown ? outside?.machine : undefined);
  const bulkBusy = checkedItems.length > 0 && checkedItems.every((x) => isBusy(pending[refOf(x)]));
  const columns: Column<Machine>[] = [
    ...(allNamespaces()
      ? [{ header: 'Namespace', render: (m: Machine) => m.metadata.namespace || '-', sortValue: (m: Machine) => m.metadata.namespace || '' }]
      : []),
    { header: 'Name', render: (m) => <b>{m.metadata.name}</b>, sortValue: (m) => m.metadata.name },
    { header: 'Node', render: (m) => m.spec.nodeName || m.status?.nodeName || '-', sortValue: (m) => m.spec.nodeName || m.status?.nodeName || '' },
    {
      header: 'Phase',
      render: (m) => (
        <>
          <Status phase={shownPhase(m, pending[refOf(m)])} />
          {!isDeleting(m) && slowNote(pending[refOf(m)]) && <div className="snapshot-note" role="status">{slowNote(pending[refOf(m)])}</div>}
          {rowWarning(m) && <div className="snapshot-note warn" title={runtimeConfigError(m) || m.status?.message}>{rowWarning(m)}</div>}
        </>
      ),
      sortValue: (m) => shownPhase(m, pending[refOf(m)]),
    },
    {
      header: 'CPU',
      render: (m) => (
        <>
          {m.spec.resources.cpu}
          {currentUsage(m)?.cpuPercent !== undefined && <span className="usageHint" title={sampledAt(currentUsage(m)!.sampleTime!)}> ({currentUsage(m)!.cpuPercent!.toFixed(0)}%)</span>}
        </>
      ),
      csv: (m) => m.spec.resources.cpu,
    },
    {
      header: 'Memory',
      render: (m) => (
        <>
          {m.spec.resources.memory}
          {currentUsage(m)?.memoryBytes !== undefined && <span className="usageHint" title={`${sampledAt(currentUsage(m)!.sampleTime!)} ${HOST_MEMORY_NOTE}`}> (host {formatBytes(currentUsage(m)!.memoryBytes!)})</span>}
        </>
      ),
      csv: (m) => m.spec.resources.memory,
    },
    {
      header: 'Reach',
      render: (m) => {
        const r = reach(m);
        return <span title={r.hint}>{r.label}</span>;
      },
      sortValue: (m) => reach(m).label,
      csv: (m) => reach(m).label,
    },
    ...(items.some((m) => expiryText(m))
      ? [{
          header: 'Expires',
          render: (m: Machine) => <span title={expiryAftermath(m) || undefined}>{expiryText(m) || 'never'}{expiryAftermath(m) && ' *'}</span>,
          sortValue: (m: Machine) => expiresAt(m) ?? Number.MAX_SAFE_INTEGER,
          csv: (m: Machine) => { const at = expiresAt(m); return at === undefined ? expiryText(m) || 'never' : new Date(at).toISOString(); },
        }]
      : []),
    {
      header: '',
      render: (m) => (
        <div className="rowactions" onClick={(e) => e.stopPropagation()}>
          <RowPower m={m} pending={pending[refOf(m)]} onPower={(action) => power(refOf(m), action)} />
          <button className="sm ghost" onClick={() => setSelected(refOf(m))}>Details</button>
        </div>
      ),
    },
  ];

  const m = selectedMachine;
  const viewer = isViewer();
  const tabs = viewer ? MACHINE_TABS.filter((t) => t.id !== 'danger') : MACHINE_TABS;
  const tab = viewer && route?.tab === 'danger' ? 'overview' : route?.tab;

  // The main actions, shared by the drawer and the full page.
  const actionsFor = (m: Machine) => (
    viewer ? (
      <span className="help actionnote">{isDeleting(m) ? 'Deleting…' : 'Read-only account.'}</span>
    ) : isDeleting(m) ? (
      <button disabled>Deleting…</button>
    ) : (
    <>
      <HeaderPower m={m} pending={pending[refOf(m)]} onPower={(action) => power(refOf(m), action)} />
      {m.status?.phase === 'Running' && consoleEnabled && consoleEligible(m) && <button className="primary" onClick={() => setConsoleFor(refOf(m))}>Open console</button>}
      {nsOf(m) === currentNamespace() && <MigrateButton key={refOf(m)} machine={m} onMigrate={onMigrate} />}
      {nsOf(m) === currentNamespace() && <SnapshotButton machine={m} onSnapshot={onSnapshot} />}
      {slowNote(pending[refOf(m)]) && <span className="help actionnote" role="status">{slowNote(pending[refOf(m)])}</span>}
      {restartState(m) && <span className="help actionnote" role="status">{restartNote(restartState(m))}</span>}
    </>
    )
  );

  // Full-screen tools and the New machine form, opened from either view.
  const overlays = (
    <>
      {creating && (
        <Sheet title={recreate ? `Recreate machine ${splitRef(recreate.ref).name}` : 'New machine'} onClose={closeForm}>
          <form onSubmit={create}>
            {recreate && (
              <div className="problem sev-warn" role="note">
                <p>
                  {recreate.deleted
                    ? 'The old Machine is deleted. Creating uses what is in this form.'
                    : `Filled in from ${recreate.ref}. Correct what failed. Nothing is deleted until you press the button below and confirm.`}
                </p>
                {recreate.lost.length > 0 && (
                  <>
                    <p>This form cannot carry these over, so the new Machine will not have them. If you need them, cancel and use kubectl.</p>
                    <ul>{recreate.lost.map((x) => <li key={x}>{x}</li>)}</ul>
                  </>
                )}
              </div>
            )}
            <div className="formgrid">
              <label>
                Name
                <input required autoFocus readOnly={!!recreate} value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} aria-invalid={!!machineNameError(form.name)} aria-describedby={machineNameError(form.name) ? 'machine-name-err' : undefined} />
                {machineNameError(form.name) && <span id="machine-name-err" role="alert" className="msg error">{machineNameError(form.name)}</span>}
              </label>
              <ImageField
                {...images}
                value={imageValue}
                oci={isAdmin()}
                onChange={(next, picked) => {
                  setImage(next);
                  // An image's own sizing replaces what is in the fields, which stay editable.
                  const d = picked?.defaults;
                  if (d?.cpu || d?.memory) setForm((f) => ({ ...f, cpu: d.cpu || f.cpu, memory: d.memory || f.memory }));
                }}
              />
              <SizeFields cpu={form.cpu} memory={form.memory} onChange={(size) => setForm((f) => ({ ...f, ...size }))} />
              <label>
                Backend
                <select value={form.backend} onChange={(e) => setForm({ ...form, backend: e.target.value })}>
                  {BACKENDS.map((b) => {
                    const why = backendBlock(b, formNodes);
                    return <option key={b} value={b} disabled={!!why}>{why ? `${b} (unavailable)` : b}</option>;
                  })}
                </select>
                {backendBlock(form.backend, formNodes) ? (
                  <span role="alert" className="msg error">{form.backend} cannot run here: {backendBlock(form.backend, formNodes)}. Choose auto.</span>
                ) : (
                  form.backend !== 'qemu' && form.backend !== 'auto' && <span className="help">Nodes do not report which backends are installed. Creation fails on a node without {form.backend}.</span>
                )}
              </label>
              <label>
                Network
                <select value={form.network} onChange={(e) => setForm({ ...form, network: e.target.value })}>
                  {NETWORKS.map((n) => <option key={n} value={n}>{n}</option>)}
                </select>
              </label>
              <div className="check">
                <input type="checkbox" id="netns" checked={form.netns} onChange={(e) => setForm({ ...form, netns: e.target.checked })} />
                <label htmlFor="netns">Per-VM network namespace</label>
              </div>
              <label>
                Port forward (host:guest)
                <input value={form.forward} onChange={(e) => setForm({ ...form, forward: e.target.value })} placeholder="2222:22 (network=user only)" />
              </label>
              <label>
                Hostname
                <input value={form.hostname} onChange={(e) => setForm({ ...form, hostname: e.target.value })} placeholder="set via cloud-init" />
              </label>
              <label>
                Expires
                <select value={form.lifetime} onChange={(e) => setForm({ ...form, lifetime: e.target.value })}>
                  <option value="">never</option>
                  {LIFETIME_CHOICES.map((c) => <option key={c.seconds} value={String(c.seconds)}>after {c.label}</option>)}
                </select>
                {form.lifetime && <span className="help">{EXPIRY_LOSES}</span>}
              </label>
              <label className="full">
                SSH public key
                <input value={form.sshAuthorizedKey} onChange={(e) => setForm({ ...form, sshAuthorizedKey: e.target.value })} placeholder='ssh-ed25519 AAAA... (log in as user "cloud")' />
              </label>
              {!form.sshAuthorizedKey.trim() && <NoLoginAck checked={noLoginOk} onChange={setNoLoginOk} />}
            </div>
            <details className="advanced">
              <summary>CPU pinning, hugepages and devices</summary>
              <div className="formgrid">
                <label>
                  Topology policy
                  <select value={telecom.policy} onChange={(e) => setTelecom({ ...telecom, policy: e.target.value })} aria-invalid={!!telecomErrors.policy} aria-describedby={telecomErrors.policy ? 'tp-policy-err' : undefined}>
                    <option value="">(unset)</option>
                    {TOPOLOGY_POLICIES.map((p) => <option key={p} value={p}>{p}</option>)}
                  </select>
                  {telecomErrors.policy && <span id="tp-policy-err" role="alert" className="msg error">{telecomErrors.policy}</span>}
                </label>
                <div className="check">
                  <input type="checkbox" id="tp-pin" checked={telecom.cpuPinning} onChange={(e) => setTelecom({ ...telecom, cpuPinning: e.target.checked })} aria-invalid={!!telecomErrors.cpuPinning} aria-describedby={telecomErrors.cpuPinning ? 'tp-pin-err' : undefined} />
                  <label htmlFor="tp-pin">CPU pinning</label>
                </div>
                {telecomErrors.cpuPinning && <span id="tp-pin-err" role="alert" className="msg error full">{telecomErrors.cpuPinning}</span>}
                <div className="check">
                  <input type="checkbox" id="tp-huge" checked={telecom.hugepages} onChange={(e) => setTelecom({ ...telecom, hugepages: e.target.checked })} />
                  <label htmlFor="tp-huge">Hugepages</label>
                </div>
                <label>
                  Hugepage size
                  <select value={telecom.hugepageSize} onChange={(e) => setTelecom({ ...telecom, hugepageSize: e.target.value })} aria-invalid={!!telecomErrors.hugepageSize} aria-describedby={telecomErrors.hugepageSize ? 'tp-hp-err' : undefined}>
                    <option value="">(node default)</option>
                    {HUGEPAGE_SIZES.map((z) => <option key={z} value={z}>{z}</option>)}
                  </select>
                  {telecomErrors.hugepageSize && <span id="tp-hp-err" role="alert" className="msg error">{telecomErrors.hugepageSize}</span>}
                </label>
              </div>
              <fieldset className="devicerows">
                <legend>Devices</legend>
                {telecomErrors.backend && <span role="alert" className="msg error">{telecomErrors.backend}</span>}
                {telecom.devices.map((d, i) => {
                  const err = telecomErrors.devices[i] ?? {};
                  const id = `tp-dev-${i}`;
                  return (
                    <div key={i} className="formgrid" role="group" aria-label={`Device ${i + 1}`}>
                      <label>
                        Class
                        <select value={d.class} onChange={(e) => setDevice(i, { class: e.target.value })} aria-invalid={!!err.class}>
                          {DEVICE_CLASSES.map((c) => <option key={c} value={c}>{c}</option>)}
                        </select>
                      </label>
                      <label>
                        Count
                        <input inputMode="numeric" value={d.count} onChange={(e) => setDevice(i, { count: e.target.value })} aria-invalid={!!err.count} aria-describedby={err.count ? `${id}-count` : undefined} />
                        {err.count && <span id={`${id}-count`} role="alert" className="msg error">{err.count}</span>}
                      </label>
                      <label>
                        Vendor
                        <input value={d.vendor} onChange={(e) => setDevice(i, { vendor: e.target.value.trim().toLowerCase() })} placeholder="nvidia, mellanox or 15b3" aria-invalid={!!err.vendor} aria-describedby={err.vendor ? `${id}-vendor` : undefined} />
                        {err.vendor && <span id={`${id}-vendor`} role="alert" className="msg error">{err.vendor}</span>}
                      </label>
                      <label>
                        Model (PCI device ID)
                        <input value={d.model} onChange={(e) => setDevice(i, { model: e.target.value.trim().toLowerCase() })} placeholder="101d" aria-invalid={!!err.model} aria-describedby={err.model ? `${id}-model` : undefined} />
                        {err.model && <span id={`${id}-model`} role="alert" className="msg error">{err.model}</span>}
                      </label>
                      <div className="check">
                        <input type="checkbox" id={`${id}-vf`} checked={d.virtualFunction} onChange={(e) => setDevice(i, { virtualFunction: e.target.checked })} />
                        <label htmlFor={`${id}-vf`}>Virtual function</label>
                      </div>
                      <div className="check">
                        <input type="checkbox" id={`${id}-numa`} checked={d.sameNuma} onChange={(e) => setDevice(i, { sameNuma: e.target.checked })} />
                        <label htmlFor={`${id}-numa`}>Same NUMA</label>
                      </div>
                      <div className="check">
                        <input type="checkbox" id={`${id}-root`} checked={d.samePcieRoot} onChange={(e) => setDevice(i, { samePcieRoot: e.target.checked })} />
                        <label htmlFor={`${id}-root`}>Same PCIe root</label>
                      </div>
                      <div className="check">
                        <button type="button" onClick={() => setTelecom({ ...telecom, devices: telecom.devices.filter((_, j) => j !== i) })} aria-label={`Remove device ${i + 1}`}>Remove</button>
                      </div>
                    </div>
                  );
                })}
                <button type="button" onClick={() => setTelecom({ ...telecom, devices: [...telecom.devices, emptyDevice()] })}>Add device</button>
              </fieldset>
            </details>
            <div className="formactions">
              <button className="primary" type="submit" disabled={busy}>
                {replacing ? 'Deleting the old one…' : busy ? 'Creating...' : recreate && !recreate.deleted ? 'Delete and recreate…' : 'Create machine'}
              </button>
              <button type="button" disabled={replacing} onClick={closeForm}>Cancel</button>
              {replacing && <span role="status" className="help">The new Machine is created when the old one is gone, which can take a few minutes. Keep this tab open.</span>}
              {msg && <span role="alert" className="msg error">{msg}</span>}
            </div>
            <CommandHint cli={createCommand()} label="create this Machine" />
          </form>
        </Sheet>
      )}
      {consoleFor && (
        <Suspense fallback={<div className="consoleOverlay" />}>
          <Console namespace={splitRef(consoleFor).ns} name={splitRef(consoleFor).name} onClose={() => setConsoleFor(null)} />
        </Suspense>
      )}
      {textConsoleFor && (
        <Suspense fallback={<div className="consoleOverlay" />}>
          <TextConsole namespace={splitRef(textConsoleFor).ns} name={splitRef(textConsoleFor).name} onClose={() => setTextConsoleFor(null)} />
        </Suspense>
      )}
      {execFor && <Exec namespace={splitRef(execFor).ns} name={splitRef(execFor).name} onClose={() => setExecFor(null)} />}
      {agentFilesFor && <AgentFiles namespace={splitRef(agentFilesFor).ns} name={splitRef(agentFilesFor).name} onClose={() => setAgentFilesFor(null)} />}
      {logsFor && <Logs namespace={splitRef(logsFor).ns} name={splitRef(logsFor).name} onClose={() => setLogsFor(null)} />}
      {networkFor && <NetworkPanel namespace={splitRef(networkFor).ns} name={splitRef(networkFor).name} onClose={() => setNetworkFor(null)} />}
    </>
  );

  if (route) {
    return (
      <div>
        {load.error && <p role="alert" className="msg error">{load.error}</p>}
        {m ? (
          <MachinePage
            name={m.metadata.name}
            subtitle={`${nsOf(m)} · ${m.spec.nodeName || m.status?.nodeName || 'unscheduled'}`}
            status={<Status phase={shownPhase(m, pending[refOf(m)])} />}
            actions={actionsFor(m)}
          >
            <ActionError error={msg} />
            <SuspendedBanner key={`suspended ${refOf(m)}`} machine={m} consoleEnabled={consoleEnabled} />
            <MachineProblems key={`problems ${refOf(m)}`} machine={m} onChanged={refresh} onRecreate={() => openRecreate(m)} onDelete={() => remove(refOf(m))} />
            {mayBeStuck(m) && <WhyStuck key={`why ${refOf(m)}`} kind="machine" namespace={nsOf(m)} name={m.metadata.name} version={`${m.status?.phase} ${m.status?.message}`} />}
            <MachineCommands key={`commands ${refOf(m)}`} machine={m} />
            <Tabs
              label={`${m.metadata.name} sections`}
              value={tab!}
              onChange={setTab}
              tabs={tabs}
            >
              {/* disabled reaches every control in the tab while the Machine is going away */}
              <fieldset className="plainfieldset" disabled={isDeleting(m)}>
              {tab === 'overview' && (
                <>
                  <MachineExpiry key={`expiry ${refOf(m)}`} machine={m} namespace={nsOf(m)} onChanged={refresh} />
                  <KV
                    rows={[
                      ['Phase', shownPhase(m, pending[refOf(m)])],
                      ['Reach', reach(m).label === '-' ? undefined : reach(m).label],
                      ['CPU', m.spec.resources.cpu],
                      ['Memory', m.spec.resources.memory],
                      ['Elastic memory', m.spec.resources.elasticMemory ? (m.status?.memory ? `${formatBalloon(m.status.memory)}${m.status.memory.reason ? ` (${m.status.memory.reason})` : ''}` : `min ${m.spec.resources.elasticMemory.min}`) : undefined],
                      ['Image', bootDisk(m)],
                      ['Disk size', m.status?.phase === 'Error' && !m.status?.runtimeID ? undefined : m.spec.image.diskSize],
                      ['Backend', m.spec.runtime?.backend],
                      ['Network mode', m.spec.network?.mode],
                      ['Created', <Time ts={m.metadata.creationTimestamp} />],
                      ['Priority', viewer ? String(m.spec.priority ?? 0) : undefined],
                    ]}
                  />
                  <MachineMetrics namespace={nsOf(m)} name={m.metadata.name} />
                  <MachineTimeline namespace={nsOf(m)} name={m.metadata.name} phase={m.status?.phase} />
                  {machinePhase(m) === 'Pending' && m.spec.resources.cpu && m.spec.resources.memory && (
                    <MachinePlacement cpu={m.spec.resources.cpu} memory={m.spec.resources.memory} />
                  )}
                  {!viewer && <Section title="Scheduling priority" help="Higher numbers are placed first and evicted last when nodes are full. Default 0.">
                    <div className="rowactions left">
                      <input
                        type="number"
                        step={1}
                        min={PRIORITY_MIN}
                        max={PRIORITY_MAX}
                        aria-label="Scheduling priority"
                        aria-invalid={priorityEdits[refOf(m)] !== undefined && !!priorityError(priorityEdits[refOf(m)])}
                        className="priorityInput"
                        value={priorityEdits[refOf(m)] ?? String(m.spec.priority ?? 0)}
                        onChange={(e) => setPriorityEdits((prev) => ({ ...prev, [refOf(m)]: e.target.value }))}
                      />
                      {priorityEdits[refOf(m)] !== undefined && priorityEdits[refOf(m)] !== String(m.spec.priority ?? 0) && (
                        <button className="sm" disabled={!!priorityError(priorityEdits[refOf(m)])} onClick={() => setPriority(refOf(m))}>Save</button>
                      )}
                    </div>
                    {priorityEdits[refOf(m)] !== undefined && priorityError(priorityEdits[refOf(m)]) && (
                      <span role="alert" className="msg error">{priorityError(priorityEdits[refOf(m)])}</span>
                    )}
                  </Section>}
                  {m.status?.phase === 'Error' ? (
                    <p className="help">Health readings and Fork apply to a Running Machine. This one is in the Error state: see the problem above first.</p>
                  ) : (
                    <>
                      {consoleEnabled && hasBeenPlaced(m) && <MachineOps namespace={nsOf(m)} name={m.metadata.name} part="health" />}
                      <MachineActions key={`fork ${refOf(m)}`} namespace={nsOf(m)} name={m.metadata.name} running={m.status?.phase === 'Running'} forkBlocked={controlBlock(m) || forkBlock(m)} onChanged={refresh} part="fork" />
                    </>
                  )}
                </>
              )}

              {tab === 'console' && (
                <>
                  <Section title="Open a console" help="Work inside the guest from your browser. Each option needs the Machine to be Running.">
                    {!consoleEnabled && (
                      <>
                        <p className="help">The console relay is not enabled on this deployment (set console.enabled=true in the Helm values).</p>
                        <SetupSteps setup={CONSOLE_SETUP} />
                      </>
                    )}
                    {consoleEnabled && m.status?.phase === 'Running' && !(m.spec.guestAgent?.enabled && m.spec.guestAgent?.console) && (
                      <p className="help">
                        Some tools need a guest agent: spec.guestAgent.enabled for Exec (qemu-guest-agent in the guest), spec.guestAgent.console for the text console and files (fluxvm-guest-agent). Both are set when the Machine is defined and the agent is installed in the image; the dashboard cannot add them to a running guest.
                      </p>
                    )}
                    <ul className="toollist">
                      <ToolRow
                        name="Graphical console"
                        desc="The VM's screen, keyboard and mouse over VNC. Works even before the guest boots or has networking."
                        onOpen={() => setConsoleFor(refOf(m))}
                        reason={viewer ? 'Viewer accounts cannot open a console' : !consoleEnabled ? 'Console relay disabled' : m.status?.phase !== 'Running' ? 'Machine is not Running' : !consoleEligible(m) ? `Needs the qemu backend (this one uses ${m.spec.runtime?.backend})` : ''}
                      />
                      <ToolRow
                        name="Text console"
                        desc="A serial-style terminal through the guest agent."
                        onOpen={() => setTextConsoleFor(refOf(m))}
                        reason={viewer ? 'Viewer accounts cannot open a console' : !consoleEnabled ? 'Console relay disabled' : !textConsoleEligible(m) ? 'Needs spec.guestAgent.console on a Running Machine' : ''}
                      />
                      <ToolRow
                        name="Exec"
                        desc="Run a command in the guest and see its output."
                        onOpen={() => setExecFor(refOf(m))}
                        reason={!consoleEnabled ? 'Console relay disabled' : !isAdmin() ? 'Administrators only' : !execEligible(m) ? 'Needs spec.guestAgent.enabled on a Running Machine' : ''}
                      />
                      <ToolRow
                        name="Files"
                        desc="Browse, upload and download guest files through the guest agent."
                        onOpen={() => setAgentFilesFor(refOf(m))}
                        reason={!consoleEnabled ? 'Console relay disabled' : !isAdmin() ? 'Administrators only' : !textConsoleEligible(m) ? 'Needs spec.guestAgent.console on a Running Machine' : ''}
                      />
                      <ToolRow
                        name="Logs"
                        desc="The hypervisor log for this VM from the node."
                        onOpen={() => setLogsFor(refOf(m))}
                        reason={!consoleEnabled ? 'Console relay disabled' : !logsEligible(m) ? 'Machine has no runtime yet' : ''}
                      />
                    </ul>
                  </Section>
                  {consoleEnabled && hasBeenPlaced(m) && <MachineOps key={refOf(m)} namespace={nsOf(m)} name={m.metadata.name} part="agent" agentExec={agentExecBlock(m)} />}
                </>
              )}

              {tab === 'disks' && (
                <>
                  <KV rows={(m.spec.volumes ?? []).map((v) => [v.name, v.claimName ? `PVC ${v.claimName}` : 'volume'] as [string, string])} />
                  {!(m.spec.volumes ?? []).length && <p className="help">Boot disk: {bootDisk(m) || 'n/a'}.{diskRows(m).length === 0 && ' No extra volumes attached.'}</p>}
                  <DeviceList key={`disks ${refOf(m)}`} kind="disks" namespace={nsOf(m)} name={m.metadata.name} rows={diskRows(m)} onChanged={refresh} control={controlBlock(m)} />
                  <MachineActions key={`attach ${refOf(m)}`} namespace={nsOf(m)} name={m.metadata.name} running={m.status?.phase === 'Running'} onChanged={refresh} part="disks" control={controlBlock(m)} />
                </>
              )}

              {tab === 'network' && (
                <>
                  <Section title="How to reach this Machine" help={reach(m).hint}>
                    <KV
                      rows={[
                        ['Mode', m.spec.network?.mode],
                        ['Guest address', m.status?.guestIP],
                      ]}
                    />
                    <div className="rowactions left">
                      {consoleEnabled && logsEligible(m) && <button onClick={() => setNetworkFor(refOf(m))}>Open network details</button>}
                      <button onClick={() => setTab('capture')}>Capture packets</button>
                    </div>
                  </Section>
                  <PortForwards key={`forwards ${refOf(m)}`} machine={m} onChanged={refresh} />
                  <DeviceList key={`nics ${refOf(m)}`} kind="nics" namespace={nsOf(m)} name={m.metadata.name} rows={nicRows(m)} onChanged={refresh} control={controlBlock(m)} />
                  <MachineActions key={`add ${refOf(m)}`} namespace={nsOf(m)} name={m.metadata.name} running={m.status?.phase === 'Running'} onChanged={refresh} part="nics" control={controlBlock(m)} />
                  {consoleEnabled && hasBeenPlaced(m) && guestFamily(m) !== 'linux' && <MachineOps key={refOf(m)} namespace={nsOf(m)} name={m.metadata.name} part="network" qga={qgaBlock(m)} />}
                </>
              )}

              {tab === 'capture' &&
                (consoleEnabled && hasBeenPlaced(m) ? (
                  <MachineOps key={refOf(m)} namespace={nsOf(m)} name={m.metadata.name} part="capture" />
                ) : (
                  <p className="help">{!consoleEnabled ? 'Packet capture needs the console relay (console.enabled=true in the Helm values).' : 'Packet capture needs a Machine that has been placed on a node.'}</p>
                ))}

              {tab === 'backup' && (
                <>
                  <Section title="Snapshots" help="Point-in-time copies kept in the cluster. Manage them under Lifecycle, Snapshots.">
                    <div className="rowactions left">
                      {!viewer && nsOf(m) === currentNamespace() && <button disabled={!!snapshotBlock(m)} onClick={() => onSnapshot(m.metadata.name)}>Create snapshot</button>}
                    </div>
                    {snapshotBlock(m) && <p className="help">{snapshotBlock(m)}{!unplacedReason(m) && ' A VM-state checkpoint (below) works without one.'}</p>}
                  </Section>
                  <MachineCheckpoints key={refOf(m)} namespace={nsOf(m)} name={m.metadata.name} phase={machinePhase(m)} consoleEnabled={consoleEnabled} hasRuntime={!!m.status?.runtimeID} control={controlBlock(m)} restoring={restoreInProgress(m)} />
                  <MachineActions key={`backup ${refOf(m)}`} namespace={nsOf(m)} name={m.metadata.name} running={m.status?.phase === 'Running'} onChanged={refresh} part="backup" node={m.spec.nodeName} backupBlock={backupNowBlock(m)} />
                  {consoleEnabled && hasBeenPlaced(m) && <GuestFreeze key={`fsfreeze ${refOf(m)}`} machine={m} onChanged={refresh} />}
                </>
              )}

              {tab === 'danger' && (
                <>
                  <Section title="Power" help="Halt cuts power without a clean shutdown. Hibernate saves memory to disk and stops the VM.">
                    <div className="rowactions left">
                      <DangerPower m={m} pending={pending[refOf(m)]} onPower={(action) => power(refOf(m), action)} />
                    </div>
                    <PowerCycle key={`cycle ${refOf(m)}`} machine={m} consoleEnabled={consoleEnabled} onChanged={refresh} />
                  </Section>
                  <SuspendProcess key={`suspend ${refOf(m)}`} machine={m} consoleEnabled={consoleEnabled} />
                  <Section title="Delete this Machine" help={`${deleteMachineBody(m)} You will be asked to type the name.`}>
                    <div className="rowactions left">
                      <button className="danger" onClick={() => remove(refOf(m))}>{isDeleting(m) ? 'Deleting…' : 'Delete machine'}</button>
                    </div>
                  </Section>
                </>
              )}
              </fieldset>
            </Tabs>
          </MachinePage>
        ) : (
          <MachineMissing machineRef={route.ref} error={outside?.ref === route.ref ? outside.error : undefined} />
        )}
        {overlays}
      </div>
    );
  }

  return (
    <div>
      <div className="toolbar" style={{ justifyContent: 'space-between' }}>
        <span className="usageHint">{items.length} machine{items.length === 1 ? '' : 's'}</span>
        {!viewer && (
          <button className="primary" onClick={() => setCreating(true)}>
            <Plus size={14} style={{ verticalAlign: -2 }} /> New machine
          </button>
        )}
      </div>
      {checkedItems.length > 0 && (
        <div className="toolbar" role="region" aria-label="Bulk actions">
          <span className="usageHint">{checkedItems.length} selected</span>
          <button className="sm" disabled={bulkBusy} onClick={() => bulkPower('start')}>Start</button>
          <button className="sm" disabled={bulkBusy} onClick={() => bulkPower('stop')}>Stop</button>
          <button className="sm ghost" onClick={() => setChecked(new Set())}>Clear</button>
        </div>
      )}
      {load.error && <p role="alert" className="msg error">{load.error}</p>}
      <ActionError error={msg} />
      {loaded && items.length === 0 && !msg && !load.error ? (
        <div className="card">
          <EmptyState title="No machines yet">{viewer ? 'Your account is read-only; an operator can create one.' : 'Create one to get started — pick an image and a size.'}</EmptyState>
        </div>
      ) : (
        <ResourceTable
          loading={!loaded}
          failed={!!load.error}
          items={items}
          columns={columns}
          keyFn={refOf}
          emptyText={<EmptyHint what="machines" hint={viewer ? undefined : 'Use New machine above.'} />}
          onRowClick={(x) => setSelected(refOf(x))}
          selectedKey={selected ?? undefined}
          csvName="kairon-machines"
          checked={viewer ? undefined : checked}
          onCheckedChange={viewer ? undefined : setChecked}
        />
      )}

      {m && (
        <Inspector
          title={m.metadata.name}
          subtitle={`${m.metadata.namespace} · ${m.spec.nodeName || m.status?.nodeName || 'unscheduled'}`}
          status={<Status phase={shownPhase(m, pending[refOf(m)])} />}
          onClose={() => setSelected(null)}
          actions={actionsFor(m)}
        >
          <FullPageLink machineRef={refOf(m)} />
          <ActionError error={msg} />
          <SuspendedBanner key={`suspended ${refOf(m)}`} machine={m} consoleEnabled={consoleEnabled} />
          <MachineProblems key={`problems ${refOf(m)}`} machine={m} onChanged={refresh} onRecreate={() => openRecreate(m)} onDelete={() => remove(refOf(m))} />
          {mayBeStuck(m) && <WhyStuck key={`why ${refOf(m)}`} kind="machine" namespace={nsOf(m)} name={m.metadata.name} version={`${m.status?.phase} ${m.status?.message}`} />}
          <MachineCommands key={`commands ${refOf(m)}`} machine={m} />
          <MachineExpiry key={`expiry ${refOf(m)}`} machine={m} namespace={nsOf(m)} onChanged={refresh} />
          <KV
            rows={[
              ['Phase', shownPhase(m, pending[refOf(m)])],
              ['Reach', reach(m).label === '-' ? undefined : reach(m).label],
              ['CPU', m.spec.resources.cpu],
              ['Memory', m.spec.resources.memory],
              ['Image', bootDisk(m)],
              ['Disk size', m.status?.phase === 'Error' && !m.status?.runtimeID ? undefined : m.spec.image.diskSize],
              ['Created', <Time ts={m.metadata.creationTimestamp} />],
            ]}
          />
        </Inspector>
      )}

      {overlays}
    </div>
  );
}
