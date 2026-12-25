#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
# Render kairon-banner.html to the light and dark README banners. Needs Google Chrome.
#   ./docs/social/build-banner.sh
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
CHROME="${CHROME:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}"
[[ -x "$CHROME" ]] || { echo "Google Chrome not found (set CHROME=...)" >&2; exit 1; }
for theme in light dark; do
  "$CHROME" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=2 \
    --default-background-color=00000000 --window-size=1280,520 \
    --screenshot="$HERE/kairon-banner-$theme.png" "file://$HERE/kairon-banner.html#$theme" >/dev/null 2>&1
  echo "wrote docs/social/kairon-banner-$theme.png"
done
