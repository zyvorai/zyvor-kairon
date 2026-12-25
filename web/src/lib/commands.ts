// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// The kaironctl or kubectl command equivalent to a dashboard action, built
// from the very request the button sends. commands.fixtures.json is checked
// twice: commands.test.ts against this file, and
// internal/uiapi/commandparity_test.go by running each command and comparing
// what it writes with what the API route writes. Add a case to the fixtures
// with every new command.

export interface Cli {
  /** True when running the command does what the button does. */
  exact: boolean;
  /** Absent when there is no usable equivalent; note then says why. */
  command?: string;
  note?: string;
}

export interface CliRequest {
  method: string;
  /** The API path the button calls, without a query string. */
  path: string;
  body?: unknown;
  /** Namespace for paths that do not carry one. */
  ns?: string;
  /** The Machine as shown, for edits that replace a whole list. */
  machine?: { spec: { network?: { forwards?: { hostPort: number; guestPort: number; protocol?: string }[] } } };
}

// shellQuote makes s one literal word in sh, bash and zsh. A leading "=" or
// "~" is expanded by some shells, so it is never left bare.
export function shellQuote(s: string): string {
  if (/^[A-Za-z0-9_./:@%+,-][A-Za-z0-9_./:=@%+,-]*$/.test(s)) return s;
  return `'${s.replace(/'/g, `'\\''`)}'`;
}

// flag renders "--name value"; a value starting with "-" is joined with "=" so
// that it cannot be read as another flag.
const flag = (name: string, value: string | number): string => {
  const v = String(value);
  return v.startsWith('-') ? `${name}=${shellQuote(v)}` : `${name} ${shellQuote(v)}`;
};

const line = (...parts: (string | false | undefined)[]) => parts.filter(Boolean).join(' ');

const exact = (command: string, note?: string): Cli => ({ exact: true, command, note });
const close = (command: string, note: string): Cli => ({ exact: false, command, note });
const none = (note: string): Cli => ({ exact: false, note });

// A positional argument that starts with "-" would be parsed as a flag.
const unsafeArg = (...args: string[]) => args.some((a) => a === '' || a.startsWith('-'));
const BAD_NAME = 'This name cannot be passed to the command line safely.';

const UI_RELAY = 'Goes through kairon-ui like the button: set KAIRON_UI_URL and KAIRON_UI_TOKEN (an administrator\'s token) first.';

const duration = (seconds: number) => (seconds % 3600 === 0 ? `${seconds / 3600}h` : `${seconds}s`);

const PUBLIC_KEY = /^(ssh-|ecdsa-sha2-|sk-ssh-|sk-ecdsa-)\S* +\S/;

type Obj = Record<string, unknown>;
const str = (v: unknown) => (typeof v === 'string' ? v : '');
const num = (v: unknown) => (typeof v === 'number' ? v : 0);
const list = (v: unknown) => (Array.isArray(v) ? v : []);

function deviceSpec(d: Obj): string | null {
  const values = [str(d.name), str(d.vendor), str(d.model), str(d.class)];
  if (values.some((v) => v.includes(','))) return null;
  const alignment = list(d.alignment);
  return [
    `class=${str(d.class)}`,
    d.name && `name=${str(d.name)}`,
    d.count && `count=${num(d.count)}`,
    d.vendor && `vendor=${str(d.vendor)}`,
    d.model && `model=${str(d.model)}`,
    d.virtualFunction && 'vf',
    alignment.includes('sameNuma') && 'same-numa',
    alignment.includes('samePcieRoot') && 'same-pcie-root',
  ]
    .filter(Boolean)
    .join(',');
}

// A registry image has no kaironctl create flag, so the Machine is given as
// the manifest the server builds. The heredoc is quoted: nothing in it is
// expanded by the shell.
function ociManifest(b: Obj, ns: string, keys: string[]): string {
  const forwards = list(b.forwards);
  const cloudInit: Obj = {};
  if (b.hostname) cloudInit.hostname = b.hostname;
  if (b.guestUser) cloudInit.user = b.guestUser;
  if (keys.length) cloudInit.sshAuthorizedKeys = keys;
  if (list(b.packages).length) cloudInit.packages = b.packages;
  const resources: Obj = { cpu: str(b.cpu) || '2', memory: str(b.memory) || '2Gi' };
  if (b.hugepages) resources.hugepages = true;
  if (b.cpuPinning) resources.cpuPinning = true;
  const spec: Obj = {
    image: { digest: str(b.digest), source: { oci: str(b.ociImage) } },
    resources,
    runtime: { backend: str(b.backend) || 'qemu' },
    network: { mode: str(b.network) || 'user', ...(b.netns ? { netns: true } : {}), ...(forwards.length ? { forwards } : {}) },
    cloudInit,
    powerState: 'Running',
  };
  if (b.topology) spec.topology = b.topology;
  if (list(b.devices).length) spec.devices = b.devices;
  if (num(b.maxLifetimeSeconds) > 0) spec.lifecycle = { maxLifetimeSeconds: b.maxLifetimeSeconds };
  const manifest = { apiVersion: 'kairon.zyvor.dev/v1', kind: 'Machine', metadata: { name: str(b.name), namespace: ns }, spec };
  return `kubectl create -f - <<'EOF'\n${JSON.stringify(manifest, null, 2)}\nEOF`;
}

function createMachine(b: Obj, ns: string): Cli {
  const name = str(b.name);
  if (!name) return none('Enter a name to see the command.');
  if (unsafeArg(name)) return none(BAD_NAME);
  const given = [b.image, b.imageRef, b.catalogName, b.uploadedImage, b.ociImage].filter(Boolean).length;
  if (given !== 1) return none('Choose one image to see the command.');
  if (b.uploadedImage) return none('No command: the server fills in the uploaded image\'s URL and digest, which this page does not have. `kaironctl image upload` prints them when you upload.');

  // Only public keys are printed, so that a private key pasted by mistake is not.
  const all = list(b.sshAuthorizedKeys).map((k) => str(k).trim());
  const keys = all.filter((k) => PUBLIC_KEY.test(k));
  const omitted: string[] = [];
  if (keys.length !== all.length) omitted.push('text that is not an SSH public key');
  // A first-boot command can carry a token or a password.
  if (list(b.runCmd).length) omitted.push('the first-boot commands (they can hold secrets)');
  const omittedNote = omitted.length ? `Left out: ${omitted.join(' and ')}. Add them yourself.` : undefined;

  if (b.ociImage) {
    const command = ociManifest(b, ns, keys);
    return omittedNote ? close(command, omittedNote) : exact(command);
  }

  const image = b.imageRef ? `image:${str(b.imageRef)}` : b.catalogName ? `catalog:${str(b.catalogName)}` : str(b.image);
  if (b.image && /^(image|catalog):/.test(image)) return none('No command: kaironctl would read this path as an image reference.');
  const devices: string[] = [];
  for (const d of list(b.devices)) {
    const spec = deviceSpec(d as Obj);
    if (spec === null) return none('No command: a device value holds a comma, which --device cannot express.');
    devices.push(spec);
  }
  const topology = (b.topology ?? {}) as Obj;
  const command = line(
    'kaironctl create', shellQuote(name), flag('-n', ns), flag('--image', image),
    flag('--cpu', str(b.cpu) || '2'), flag('--memory', str(b.memory) || '2Gi'),
    flag('--backend', str(b.backend) || 'qemu'), flag('--network', str(b.network) || 'user'),
    !!b.netns && '--netns',
    ...list(b.forwards).map((f) => {
      const p = f as Obj;
      return flag('--forward', `${num(p.hostPort)}:${num(p.guestPort)}${p.protocol ? `/${str(p.protocol)}` : ''}`);
    }),
    !!b.hostname && flag('--hostname', str(b.hostname)),
    !!b.guestUser && flag('--user', str(b.guestUser)),
    ...keys.map((k) => flag('--ssh-key', k)),
    ...list(b.packages).map((p) => flag('--package', str(p))),
    !!b.hugepages && '--hugepages',
    !!b.cpuPinning && '--cpu-pinning',
    !!topology.policy && flag('--topology-policy', str(topology.policy)),
    !!topology.hugepageSize && flag('--hugepage-size', str(topology.hugepageSize)),
    ...devices.map((d) => flag('--device', d)),
    num(b.maxLifetimeSeconds) > 0 && flag('--max-lifetime', duration(num(b.maxLifetimeSeconds))),
  );
  return omittedNote ? close(command, omittedNote) : exact(command);
}

function createMigration(b: Obj, ns: string): Cli {
  const machine = str(b.machine);
  if (!machine) return none('Choose a Machine to see the command.');
  if (unsafeArg(machine)) return none(BAD_NAME);
  const adaptive = str(b.strategy) === 'adaptive' || !!b.adaptive;
  const a = (b.adaptive ?? {}) as Obj;
  const autoConverge = a.autoConverge as Obj | undefined;
  const postCopy = a.postCopy as Obj | undefined;
  const compression = a.compression as Obj | undefined;
  const command = line(
    'kaironctl migrate', shellQuote(machine), flag('-n', ns),
    flag('--strategy', adaptive ? 'adaptive' : str(b.strategy) || 'auto'),
    !!b.targetNode && flag('--target-node', str(b.targetNode)),
    !!b.mode && b.mode !== 'pre-copy' && flag('--mode', str(b.mode)),
    !!b.bandwidthMbps && flag('--bandwidth-mbps', num(b.bandwidthMbps)),
    !!b.maxDowntimeMs && flag('--max-downtime-ms', num(b.maxDowntimeMs)),
    !!b.multifdChannels && flag('--multifd-channels', num(b.multifdChannels)),
    !!b.migrationNetwork && flag('--migration-network', str(b.migrationNetwork)),
    !!autoConverge && `--auto-converge=${autoConverge.enabled ? 'true' : 'false'}`,
    !!postCopy && `--post-copy=${postCopy.enabled ? 'true' : 'false'}`,
    !!a.progressTimeout && flag('--progress-timeout', str(a.progressTimeout)),
    !!compression && flag('--compression', str(compression.algorithm)),
  );
  return exact(command);
}

function createSnapshot(b: Obj, ns: string): Cli {
  const machine = str(b.machine);
  if (!machine) return none('Choose a Machine to see the command.');
  if (unsafeArg(machine)) return none(BAD_NAME);
  if (b.requireQuiesce) return none('No command: kaironctl snapshot cannot require a filesystem freeze. Set spec.requireQuiesce in a MachineSnapshot manifest.');
  return exact(line('kaironctl snapshot', shellQuote(machine), flag('-n', ns), !!b.name && flag('--name', str(b.name)), !!b.class && flag('--class', str(b.class))));
}

const POWER: Record<string, string> = { start: 'start', stop: 'stop', pause: 'pause', resume: 'resume', halt: 'halt', hibernate: 'hibernate', restart: 'restart' };

function machineAction(req: CliRequest, ns: string, name: string, verb: string, tail: string | undefined): Cli {
  const m = shellQuote(name);
  const n = flag('-n', ns);
  const b = (req.body ?? {}) as Obj;
  const kubectl = `kubectl annotate machine.kairon.zyvor.dev ${m} ${n}`;
  if (POWER[verb]) return exact(line('kaironctl', POWER[verb], m, n));
  switch (verb) {
    case 'soft-reboot':
      return exact(line('kaironctl soft-reboot', m, n), UI_RELAY);
    case 'discard-hibernation':
      return exact(`${kubectl} kairon.zyvor.dev/discard-hibernation=true --overwrite`, 'kaironctl has no command for this. The dashboard also refuses when there is no saved state.');
    case 'rearm-health-restarts':
      return exact(`${kubectl} kairon.zyvor.dev/health-restarts- kairon.zyvor.dev/health-restarts-exhausted-`, 'kaironctl has no command for this.');
    case 'priority':
      return exact(line('kaironctl edit machine', m, n, `--priority=${num(b.priority)}`));
    case 'lifetime':
      return exact(line('kaironctl edit machine', m, n, b.keepForever ? '--keep-forever' : flag('--extend-lifetime', duration(num(b.extendSeconds)))));
    case 'fork':
      return exact(line('kaironctl fork', m, n, flag('--count', num(b.count) || 1), '--no-wait'), 'The copies get a random name prefix, as with the button.');
    case 'disks':
    case 'nics': {
      const device = str(b.name);
      if (unsafeArg(device)) return none(device ? BAD_NAME : 'Enter a name to see the command.');
      const d = shellQuote(device);
      if (verb === 'disks') {
        if (b.action !== 'attach') return exact(line('kaironctl disk detach', m, d, n));
        return b.claim ? exact(line('kaironctl disk attach', m, d, flag('--claim', str(b.claim)), n)) : none('Enter a claim to see the command.');
      }
      if (b.action !== 'add') return exact(line('kaironctl nic remove', m, d, n));
      return b.bridge ? exact(line('kaironctl nic add', m, d, flag('--bridge', str(b.bridge)), !!b.mac && flag('--mac', str(b.mac)), n)) : none('Enter a bridge to see the command.');
    }
    case 'forwards': {
      if (!req.machine) return none('No command without the Machine\'s current port forwards.');
      const proto = (p?: string) => (p || 'tcp').toLowerCase();
      const want = { hostPort: num(b.hostPort), guestPort: num(b.guestPort), protocol: proto(str(b.protocol)) };
      if (!want.hostPort || !want.guestPort) return none('Enter both ports to see the command.');
      let next = req.machine.spec.network?.forwards ?? [];
      next =
        b.action === 'add'
          ? [...next, want]
          : next.filter((f) => !(f.hostPort === want.hostPort && f.guestPort === want.guestPort && proto(f.protocol) === want.protocol));
      const patch = JSON.stringify({ spec: { network: { forwards: next } } });
      return close(
        `kubectl patch machine.kairon.zyvor.dev ${m} ${n} --type merge -p ${shellQuote(patch)}`,
        'Not the same as the button: this replaces the whole list with the one shown now, without the dashboard\'s checks, and would undo a change made meanwhile. kaironctl has no command for port forwards.',
      );
    }
    case 'backups': {
      const q = str(b.quiesce);
      return exact(line('kaironctl backup create', m, n, !!q && flag('--quiesce', q)));
    }
    case 'freeze':
      return exact(line('kaironctl guest freeze', m, n), `Asks first. ${UI_RELAY}`);
    case 'thaw':
      return exact(line('kaironctl guest thaw', m, n), UI_RELAY);
    case 'fsfreeze':
      return exact(line('kaironctl freeze', m, n, '--no-wait'));
    case 'fsthaw':
      return exact(line('kaironctl unfreeze', m, n, '--no-wait'), 'Sends nothing when no freeze was asked for.');
    case 'vm-snapshot':
    case 'vm-restore-snapshot': {
      const tag = str(b.tag);
      if (unsafeArg(tag)) return none(tag ? BAD_NAME : 'Enter a tag to see the command.');
      return exact(line('kaironctl guest', verb === 'vm-snapshot' ? 'vm-snapshot' : 'vm-restore', m, shellQuote(tag), n), verb === 'vm-snapshot' ? UI_RELAY : `Asks first. ${UI_RELAY}`);
    }
    case 'vm-snapshots': {
      const tag = tail ? decodeURIComponent(tail) : '';
      if (req.method !== 'DELETE' || unsafeArg(tag)) return none('No command for this.');
      return exact(line('kaironctl guest vm-snapshot-delete', m, shellQuote(tag), n), `Asks first. ${UI_RELAY}`);
    }
    case 'qga': {
      const port = num(b.port);
      const rule = str(b.name);
      if (unsafeArg(rule)) return none(rule ? BAD_NAME : 'Enter a rule name to see the command.');
      if (tail === 'firewall/open') {
        return port ? exact(line('kaironctl guest firewall open', m, shellQuote(rule), String(port), !!b.protocol && flag('--protocol', str(b.protocol)), n), UI_RELAY) : none('Enter a port to see the command.');
      }
      if (tail === 'firewall/close') return exact(line('kaironctl guest firewall close', m, shellQuote(rule), n), UI_RELAY);
      return none('No command for this.');
    }
  }
  return none('No command line equivalent.');
}

export function cliFor(req: CliRequest): Cli {
  const body = (req.body ?? {}) as Obj;
  const ns = req.ns || 'default';
  const [, , , kind, a, b, c, ...rest] = req.path.split('/');
  const dec = (s: string) => decodeURIComponent(s);
  const method = req.method.toUpperCase();

  if (method === 'POST' && !a) {
    if (kind === 'machines') return createMachine(body, ns);
    if (kind === 'migrations') return createMigration(body, ns);
    if (kind === 'snapshots') return createSnapshot(body, ns);
  }
  if (kind === 'migrations' && a === 'evacuate') {
    const node = str(body.node);
    if (unsafeArg(node)) return none('Choose a node to see the command.');
    return close(
      line('kaironctl evacuate', shellQuote(node), flag('--strategy', str(body.strategy) || 'cold')),
      'Not the same as the button: kaironctl asks first and leaves out Machines that a disruption budget protects or that are already migrating.',
    );
  }
  if (!a || !b) return none('No command line equivalent.');
  const namespace = dec(a);
  const name = dec(b);
  if (unsafeArg(name, namespace)) return none(BAD_NAME);
  const n = flag('-n', namespace);
  const q = shellQuote(name);

  if (method === 'DELETE' && !c) {
    const noun: Record<string, string> = { machines: 'machine', snapshots: 'snapshot', restores: 'restore' };
    if (noun[kind]) return exact(line('kaironctl delete', noun[kind], q, n), kind === 'machines' ? 'Asks first (--yes skips the question).' : undefined);
  }
  if (kind === 'machines' && c) return machineAction(req, namespace, name, c, rest.length ? rest.join('/') : undefined);
  if (kind === 'migrations' && c === 'cancel') return exact(line('kaironctl cancel-migration', q, n));
  if (kind === 'migrations' && c === 'recover') {
    if (!body.action || !body.acknowledgedDiagnosis || !body.reason) return none('Fill in all three fields to see the command.');
    return exact(line('kaironctl recover', q, n, flag('--action', str(body.action)), flag('--diagnosis', str(body.acknowledgedDiagnosis)), flag('--reason', str(body.reason))));
  }
  return none('No command line equivalent.');
}
