// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// The Kairon mark: an open ring (a cycle) with a single point sitting in the
// gap, kairos, "the right moment". The ring follows the text colour so it
// works on both themes; the dot is the accent. Keep in sync with
// public/kairon-favicon.svg.
export default function Logo({ size = 24, className }: { size?: number; className?: string }) {
  return (
    <svg className={className} width={size} height={size} viewBox="0 0 64 64" role="img" aria-label="Kairon" focusable="false">
      <path d="M52.67 24.48A22 22 0 1 1 39.52 11.33" fill="none" stroke="currentColor" strokeWidth="6" strokeLinecap="round" />
      <circle cx="47.56" cy="16.44" r="5.5" style={{ fill: 'var(--accent)' }} />
    </svg>
  );
}
