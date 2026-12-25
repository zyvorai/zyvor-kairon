#!/usr/bin/env bash
# Copyright 2026 Zyvor AI Labs · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

# Render kairon-social-preview.html to a 1280x640 PNG with Google Chrome.
#   ./docs/social/build-social-preview.sh
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
CHROME="${CHROME:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}"
[[ -x "$CHROME" ]] || { echo "Google Chrome not found (set CHROME=...)" >&2; exit 1; }

"$CHROME" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=1 \
  --window-size=1280,640 --screenshot="$HERE/kairon-social-preview.png" \
  "file://$HERE/kairon-social-preview.html" >/dev/null 2>&1
echo "wrote docs/social/kairon-social-preview.png"
