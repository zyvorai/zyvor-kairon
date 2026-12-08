// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Why an action is disabled: one short line, with the whole reason on demand.
// A disclosure rather than a tooltip, so it also works on touch and keyboard.
export default function ActionNote({ short, detail }: { short: string; detail: string }) {
  return (
    <details className="help actionnote">
      <summary>{short}</summary>
      <p>{detail}</p>
    </details>
  );
}
