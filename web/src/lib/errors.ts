// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Every uiapi route answers a failure with {"error": "..."}, and an error that
// came from the Kubernetes API embeds that API's own JSON Status inside it.
// Pages show errors with String(e), so ApiError reads as a sentence and keeps
// the raw body for callers that need its other fields.

const KUBE_ERROR = /^[\s\S]*?\bkubernetes [A-Z]+ \S+: HTTP (\d{3}): ([\s\S]*)$/;

export function readableError(body: string): string {
  let text = body.trim();
  try {
    const doc = JSON.parse(text);
    if (typeof doc?.error === 'string' && doc.error) text = doc.error;
  } catch {
    // not JSON: show it as it is
  }
  const kube = KUBE_ERROR.exec(text);
  if (!kube) return text;
  try {
    const status = JSON.parse(kube[2]);
    if (typeof status?.message === 'string' && status.message) return `Kubernetes: ${status.message} (HTTP ${kube[1]})`;
  } catch {
    // truncated or plain-text body: keep the whole message
  }
  return text;
}

export class ApiError extends Error {
  readonly status: number;
  readonly body: string;

  constructor(status: number, body: string) {
    super(readableError(body));
    this.name = 'ApiError';
    this.status = status;
    this.body = body;
  }

  toString(): string {
    return this.message;
  }
}

function serverMessage(body: string): string {
  try {
    const doc = JSON.parse(body);
    return typeof doc?.error === 'string' ? doc.error : '';
  } catch {
    return '';
  }
}

// A fetch that never got an answer throws a TypeError whose text differs by
// browser ("Failed to fetch", "NetworkError when...", "Load failed").
const NETWORK_ERROR = /failed to fetch|networkerror|load failed|network request failed/i;

// friendlyError is the sentence a page shows for anything a call can throw. The
// server's own message is kept (it names the field or resource); only failures
// that carry no useful message of their own are rewritten: no answer at all, and
// a gateway error without one.
export function friendlyError(e: unknown): string {
  if (e instanceof ApiError) {
    // A gateway status with no {"error": ...} body came from something in
    // front of kairon-ui; kairon-ui's own always says what failed.
    if ((e.status === 502 || e.status === 503 || e.status === 504) && !serverMessage(e.body)) {
      return 'The Kairon API is not answering right now. It may be restarting; try again in a moment.';
    }
    return e.message.trim() || `Request failed (HTTP ${e.status}).`;
  }
  const text = String(e instanceof Error ? e.message : e).trim();
  if (e instanceof TypeError && NETWORK_ERROR.test(text)) {
    return 'Cannot reach the Kairon API. Check your connection and that the dashboard server is running.';
  }
  return readableError(text) || 'Something went wrong.';
}
