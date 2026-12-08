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
  /** running, done, failed or interrupted. */
  state?: string;
  startedUnix?: number;
  packets?: number;
  error?: string;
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
  return `${length}${what}: ${result}${c.error ? ` (${c.error})` : ''}`;
}

export function captureOutcome(c: Capture | undefined): { text: string; failed: boolean } {
  switch (c?.state) {
    case 'done':
      return { text: `Capture finished with ${c.packets ?? 0} packets.`, failed: false };
    case 'failed':
      return { text: `Capture failed: ${c.error || 'FluxVM gave no reason'}`, failed: true };
    case 'interrupted':
      return { text: 'Capture was interrupted before FluxVM recorded a result.', failed: true };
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
