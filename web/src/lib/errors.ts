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
