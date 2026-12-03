// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useCallback, useState } from 'react';
import { friendlyError } from './errors';

export type LoadErrorMap = Record<string, string>;

// withLoadError records (or, with an empty message, clears) one source's
// failure, returning the same object when nothing changed.
export function withLoadError(prev: LoadErrorMap, key: string, message: string): LoadErrorMap {
  if ((prev[key] ?? '') === message) return prev;
  const next = { ...prev };
  if (message) next[key] = message;
  else delete next[key];
  return next;
}

// useLoadError holds the failures of a page's polled lists apart from the
// message of its last action: the next successful poll clears a load failure,
// and never wipes the answer to something the operator just did.
export function useLoadError() {
  const [errors, setErrors] = useState<LoadErrorMap>({});
  const ok = useCallback((key = 'list') => setErrors((p) => withLoadError(p, key, '')), []);
  const fail = useCallback((e: unknown, key = 'list') => setErrors((p) => withLoadError(p, key, friendlyError(e))), []);
  return { error: Object.values(errors)[0] ?? '', failed: (key = 'list') => !!errors[key], ok, fail };
}
