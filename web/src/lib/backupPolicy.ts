// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

export interface PolicyForm {
  name: string;
  selector: string; // "k=v, k2=v2"
  incrementalEvery: string;
  fullEvery: string;
  endpoint: string;
  bucket: string;
  prefix: string;
  credentialsSecretRef: string;
  keySecretRef: string;
  daily: string;
}

export const EMPTY_POLICY: PolicyForm = { name: '', selector: '', incrementalEvery: '24h', fullEvery: '168h', endpoint: '', bucket: '', prefix: '', credentialsSecretRef: '', keySecretRef: '', daily: '7' };

// parseSelector reads "k=v, k2=v2"; null when it is not that.
export function parseSelector(text: string): Record<string, string> | null {
  const out: Record<string, string> = {};
  for (const part of text.split(',').map((p) => p.trim()).filter(Boolean)) {
    const i = part.indexOf('=');
    if (i <= 0) return null;
    out[part.slice(0, i).trim()] = part.slice(i + 1).trim();
  }
  return Object.keys(out).length ? out : null;
}

// policyRequest is the body of POST /api/v1/machinebackuppolicies/{ns}; the
// server validates the spec.
export function policyRequest(f: PolicyForm) {
  const selector = parseSelector(f.selector);
  if (!selector) throw new Error('Selector must be label=value pairs, e.g. tier=web.');
  const daily = Number(f.daily || 0);
  if (!Number.isInteger(daily) || daily < 0) throw new Error('Daily copies to keep must be a whole number.');
  return {
    name: f.name.trim(),
    spec: {
      selector,
      incrementalEvery: f.incrementalEvery.trim(),
      ...(f.fullEvery.trim() && { fullEvery: f.fullEvery.trim() }),
      target: { s3: { endpoint: f.endpoint.trim(), bucket: f.bucket.trim(), credentialsSecretRef: f.credentialsSecretRef.trim(), ...(f.prefix.trim() && { prefix: f.prefix.trim() }) } },
      ...(f.keySecretRef.trim() && { encryption: { keySecretRef: f.keySecretRef.trim() } }),
      ...(daily > 0 && { retention: { daily } }),
    },
  };
}

// The form labels, by the spec field a server message names: the API says
// `incrementalEvery`, the form says "Back up every".
const FIELD_LABELS: [string, string][] = [
  ['incrementalEvery', 'Back up every'],
  ['fullEvery', 'New full chain every'],
  ['credentialsSecretRef', 'Credentials Secret'],
  ['keySecretRef', 'Encryption key Secret'],
  ['selector', 'Machine labels'],
];

// fieldNames rewrites spec field names in a server message to the labels on the form.
export function fieldNames(msg: string): string {
  return FIELD_LABELS.reduce((m, [key, label]) => m.replace(new RegExp(`(?:spec\\.)?${key}\\b`, 'g'), label), msg);
}
