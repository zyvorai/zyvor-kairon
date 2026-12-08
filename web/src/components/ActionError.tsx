// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useRef } from 'react';

// Why the last action failed: announced, and scrolled into view when the button
// that caused it is further down the page than the message.
export default function ActionError({ error }: { error: string }) {
  const ref = useRef<HTMLParagraphElement>(null);
  useEffect(() => {
    if (error) ref.current?.scrollIntoView({ block: 'nearest' });
  }, [error]);
  if (!error) return null;
  return (
    <p ref={ref} role="alert" className="msg error actionerror">
      {error}
    </p>
  );
}
