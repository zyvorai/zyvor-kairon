// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { absoluteTime, relativeTime } from '../lib/time';

// Time shows a relative age ("3m ago") with the exact time as a tooltip, so
// lists scan quickly and the precise value is still one hover away.
export default function Time({ ts, empty = '-' }: { ts?: string; empty?: string }) {
  const abs = absoluteTime(ts);
  if (!abs) return <>{empty}</>;
  return (
    <time dateTime={ts} title={abs}>
      {relativeTime(ts)}
    </time>
  );
}
