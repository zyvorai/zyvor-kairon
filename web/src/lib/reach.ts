// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// How to reach a Machine. QEMU user-mode (slirp) networking hands every
// guest the same private address (10.0.2.15), so showing it as "the IP"
// tells the operator nothing: the only way in is a forwarded port on the
// node. reach() turns spec + status into a short, honest label.

import type { Machine } from '../types';

export interface Reach {
  kind: 'forwards' | 'nat' | 'ip' | 'unknown';
  /** Short text for the table cell. */
  label: string;
  /** Longer explanation for a tooltip / the Network tab. */
  hint: string;
  ports: { hostPort: number; guestPort: number; protocol: string }[];
}

// QEMU user-mode networking always uses 10.0.2.0/24 for the guest.
export function isNatAddress(ip?: string): boolean {
  return !!ip && /^10\.0\.2\.\d{1,3}$/.test(ip);
}

export function reach(m: Machine): Reach {
  const net = m.spec.network;
  const ip = m.status?.guestIP || m.status?.network?.guestIP || '';
  const ports = (net?.forwards ?? []).map((f) => ({ hostPort: f.hostPort, guestPort: f.guestPort, protocol: f.protocol || 'tcp' }));
  const user = net?.mode === 'user' || (!net?.mode && isNatAddress(ip));
  if (user || isNatAddress(ip)) {
    if (ports.length > 0) {
      const first = `${ports[0].hostPort}→${ports[0].guestPort}`;
      const more = ports.length > 1 ? ` +${ports.length - 1}` : '';
      return {
        kind: 'forwards',
        label: `NAT · ${first}${more}`,
        hint: `User-mode NAT (guest sees ${ip || '10.0.2.15'}). Reach it on the node: ${ports.map((p) => `:${p.hostPort} → guest ${p.guestPort}/${p.protocol}`).join(', ')}.`,
        ports,
      };
    }
    return {
      kind: 'nat',
      label: 'NAT only',
      hint: `User-mode NAT (guest sees ${ip || '10.0.2.15'}), no port forwards: it is not reachable from outside. Add a port forward such as 2222:22 (Network tab), or use the console or exec.`,
      ports,
    };
  }
  if (ip) return { kind: 'ip', label: ip, hint: `Guest address ${ip}.`, ports };
  return { kind: 'unknown', label: '-', hint: 'No address reported yet (the guest agent or DHCP lease has not reported one).', ports };
}
