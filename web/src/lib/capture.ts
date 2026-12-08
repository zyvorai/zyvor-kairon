// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Packet capture sessions as FluxVM reports them. Its limits are repeated here
// only to explain a bad value before sending it; FluxVM checks them again.

export const MAX_CAPTURE_SECONDS = 30;
const MAX_FILTER_BYTES = 512;

export interface Capture {
  token: string;
  seconds?: number;
  filter?: string;
  /** running, done, failed, interrupted or expired. */
  state?: string;
  startedUnix?: number;
  packets?: number;
  error?: string;
  /** tcpdump or qemu-filter-dump; newer FluxVM only. */
  method?: string;
  /** Something to know about the pcap, such as an early stop. */
  note?: string;
}

// Whether FluxVM would accept a capture now, from the list answer.
export interface CaptureSupport {
  supported: boolean;
  method?: string;
  filter?: boolean;
  reason?: string;
}

// captureSupport is undefined for a FluxVM that does not report it: unknown,
// so a start is still offered and its refusal shown.
export function captureSupport(answer: unknown): CaptureSupport | undefined {
  const support = (answer as { support?: CaptureSupport } | undefined)?.support;
  return typeof support?.supported === 'boolean' ? support : undefined;
}

// There is nothing to download while a capture runs or once its file is gone.
export function downloadBlocked(c: Capture): string | undefined {
  if (c.state === 'running') return 'Still capturing';
  if (c.state === 'expired') return 'FluxVM deleted the file';
  return undefined;
}

export function secondsError(value: string, min = 1): string {
  const n = Number(value);
  return value.trim() !== '' && Number.isInteger(n) && n >= min && n <= MAX_CAPTURE_SECONDS ? '' : `Seconds must be a whole number from ${min} to ${MAX_CAPTURE_SECONDS}.`;
}

export function filterError(filter: string): string {
  if (new TextEncoder().encode(filter).length > MAX_FILTER_BYTES) return `The filter can be at most ${MAX_FILTER_BYTES} bytes.`;
  // eslint-disable-next-line no-control-regex
  return /[\u0000-\u001f\u007f]/.test(filter) ? 'The filter cannot contain line breaks or other control characters.' : '';
}

// crypto.randomUUID is missing on a dashboard served over plain HTTP;
// getRandomValues is not.
export function captureToken(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');
}

// captureList reads either shape of the list answer, newest first.
export function captureList(answer: Capture[] | { items?: Capture[] } | undefined): Capture[] {
  const items = Array.isArray(answer) ? answer : answer?.items ?? [];
  return [...items].sort((a, b) => (b.startedUnix ?? 0) - (a.startedUnix ?? 0));
}

export function captureSummary(c: Capture): string {
  const what = c.filter ? `filter "${c.filter}"` : 'no filter';
  const length = c.seconds ? `${c.seconds}s, ` : '';
  // FluxVM omits a zero packet count.
  const result = c.state === 'done' ? `done, ${c.packets ?? 0} packets` : c.state || 'state unknown';
  const method = c.method ? `, via ${c.method}` : '';
  return `${length}${what}: ${result}${c.error ? ` (${c.error})` : ''}${method}${c.note ? `. Note: ${c.note}` : ''}`;
}

export function captureOutcome(c: Capture | undefined): { text: string; failed: boolean } {
  const note = c?.note ? ` Note: ${c.note}` : '';
  switch (c?.state) {
    case 'done':
      return { text: `Capture finished with ${c.packets ?? 0} packets.${note}`, failed: false };
    case 'failed':
      return { text: `Capture failed: ${c.error || 'FluxVM gave no reason'}`, failed: true };
    case 'interrupted':
      return { text: c.note ? `Capture was interrupted.${note}` : 'Capture was interrupted before FluxVM recorded a result.', failed: true };
    case 'expired':
      return { text: 'The capture has expired and FluxVM deleted its file.', failed: true };
    case 'running':
      return { text: 'The capture is still reported as running. Refresh the list later.', failed: false };
    case undefined:
      return { text: 'FluxVM no longer reports this capture.', failed: true };
    default:
      return { text: `Capture state: ${c?.state || 'unknown'}.`, failed: false };
  }
}

export interface FollowOptions {
  token: string;
  seconds: number;
  list: () => Promise<Capture[]>;
  onTick: (captures: Capture[] | undefined, secondsLeft: number) => void;
  /** True once nobody is looking any more. */
  stopped: () => boolean;
  sleep?: (ms: number) => Promise<void>;
  now?: () => number;
}

// followCapture polls until the session stops running. It gives up some time
// past FluxVM's own 30s grace for marking a session interrupted, and throws the
// last list error if it never got an answer by then.
export async function followCapture({ token, seconds, list, onTick, stopped, sleep = (ms) => new Promise((r) => setTimeout(r, ms)), now = Date.now }: FollowOptions): Promise<Capture | undefined> {
  const started = now();
  for (;;) {
    await sleep(1000);
    if (stopped()) return undefined;
    const elapsed = (now() - started) / 1000;
    const late = elapsed > seconds + 40;
    let captures: Capture[] | undefined;
    try {
      captures = await list();
    } catch (e) {
      if (late) throw e;
    }
    const mine = captures?.find((c) => c.token === token);
    onTick(captures, Math.max(0, Math.ceil(seconds - elapsed)));
    if (captures && (mine?.state !== 'running' || late)) return mine;
  }
}
