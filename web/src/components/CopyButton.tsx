// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { Check, Copy } from 'lucide-react';
import { useState } from 'react';

// CopyButton copies a value (a name, an ID, a command) and says so, for text
// an operator would otherwise have to select by hand.
export default function CopyButton({ value, label }: { value: string; label?: string }) {
  const [done, setDone] = useState(false);
  async function copy(e: React.MouseEvent) {
    e.stopPropagation();
    try {
      await navigator.clipboard.writeText(value);
      setDone(true);
      setTimeout(() => setDone(false), 1500);
    } catch {
      // clipboard blocked (http, permissions): nothing useful to do
    }
  }
  return (
    <button type="button" className="icon ghost" onClick={copy} aria-label={done ? 'Copied' : label ?? `Copy ${value}`} title={done ? 'Copied' : 'Copy'}>
      {done ? <Check size={13} /> : <Copy size={13} />}
    </button>
  );
}
