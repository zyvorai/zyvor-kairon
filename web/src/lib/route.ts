// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { isPage, Page } from './nav';

// Hash routing: #/machines, #/machines/default/web01 (the Machine's page, see
// machineRoute.ts).
// No router dependency -- the dashboard has ~20 flat pages.

export interface Route {
  page: Page;
  // Optional "namespace/name" the page should open.
  target?: string;
  // The address named a page that does not exist (page is then overview).
  unknown?: string;
}

// A malformed escape (a bare '%') must not throw during render.
function safeDecode(s: string): string {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
}

// A part that would change the API path it is put into ("..", "a/b") is not the
// name of anything.
const isName = (p: string) => p !== '.' && p !== '..' && !/[/\\]/.test(p);

// namesObject reports whether the parts after #/machines or #/migrations can
// name an object: [namespace/]name, then for a Machine its tab.
function namesObject(page: Page, parts: string[]): boolean {
  if (page !== 'machines' && page !== 'migrations') return true;
  if (!parts.slice(0, 2).every(isName)) return false;
  return page !== 'migrations' || parts.length <= 2;
}

export function parseHash(hash: string): Route {
  const raw = hash.replace(/^#\/?/, '');
  const [head, ...rest] = raw.split('/').filter(Boolean);
  if (head && isPage(head)) {
    const parts = rest.map(safeDecode);
    // "#/migrations/<namespace>/" names a namespace and no migration.
    const noName = head === 'migrations' && parts.length === 1 && raw.endsWith('/');
    if (noName || !namesObject(head, parts)) return { page: 'overview', unknown: raw };
    return { page: head, target: parts.length ? parts.join('/') : undefined };
  }
  // "#main" and the like are in-page anchors, not routes.
  if (head && hash.startsWith('#/')) return { page: 'overview', unknown: raw };
  return { page: 'overview' };
}

// migrationRef is the "namespace/name" a #/migrations/<namespace>/<name> link
// names (one part means the current namespace), or null.
export function migrationRef(hash: string, currentNs: string): string | null {
  const { page, target } = parseHash(hash);
  if (page !== 'migrations' || !target) return null;
  const [first, second] = target.split('/');
  return second ? `${first}/${second}` : `${currentNs}/${first}`;
}

// leavesMigration reports whether switching to nextView (a namespace, or
// "_all") leaves the open migration behind in the namespace being left.
export function leavesMigration(hash: string, currentNs: string, nextView: string): boolean {
  const ref = migrationRef(hash, currentNs);
  return !!ref && nextView !== '_all' && ref.split('/')[0] !== nextView;
}

export function formatHash(r: Route): string {
  const base = `#/${r.page}`;
  if (!r.target) return base;
  return `${base}/${r.target.split('/').map(encodeURIComponent).join('/')}`;
}
