#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
#
# Test for scripts/kairon-ui-reset-password.sh against a temp env file and a
# fake systemctl. Uses only dummy values.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
tool="$here/kairon-ui-reset-password.sh"
d="$(mktemp -d)"; trap 'rm -rf "$d"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

printf '#!/bin/sh\necho "$@" >> "%s/systemctl.log"\n' "$d" > "$d/fakectl"; chmod +x "$d/fakectl"
printf 'KAIRON_UI_TOKEN=dummytoken\nKAIRON_UI_DEFAULT_ADMIN_PASSWORD=dummyoldpw\nKAIRON_UI_SESSION_SECRET=dummysess\n' > "$d/ui.env"
chmod 0640 "$d/ui.env"
printf 'URL:      https://example.test:18082\nUsername: admin\nPassword: dummyoldpw\n' > "$d/creds.txt"

export KAIRON_UI_ENV="$d/ui.env" KAIRON_CREDS_FILE="$d/creds.txt" KAIRON_SYSTEMCTL="$d/fakectl"
out="$("$tool")"

new="$(sed -n 's/^KAIRON_UI_DEFAULT_ADMIN_PASSWORD=//p' "$d/ui.env")"
[[ ${#new} -ge 24 && "$new" != dummyoldpw ]] || fail "password not regenerated"
[[ "$(grep -c '^KAIRON_UI_DEFAULT_ADMIN_PASSWORD=' "$d/ui.env")" == 1 ]] || fail "key duplicated"
grep -q '^KAIRON_UI_TOKEN=dummytoken$' "$d/ui.env" || fail "other keys must be kept"
grep -q '^KAIRON_UI_SESSION_SECRET=dummysess$' "$d/ui.env" || fail "session secret must be kept"
[[ "$(wc -c < "$d/ui.env" | tr -d ' ')" -gt 0 ]] || fail "env emptied"
grep -qx 'restart kairon-ui' "$d/systemctl.log" || fail "kairon-ui not restarted"
grep -q "$new" <<<"$out" || fail "new password must be printed once"
[[ "$(grep -o "$new" <<<"$out" | wc -l | tr -d ' ')" == 1 ]] || fail "password printed more than once"
grep -q "^Password: $new$" "$d/creds.txt" || fail "saved copy not updated"
grep -q 'https://example.test:18082' "$d/creds.txt" || fail "saved URL lost"
perm="$(stat -c %a "$d/creds.txt" 2>/dev/null || stat -f %Lp "$d/creds.txt")"
[[ "$perm" == 600 ]] || fail "credentials file mode is $perm, want 600"
perm="$(stat -c %a "$d/ui.env" 2>/dev/null || stat -f %Lp "$d/ui.env")"
[[ "$perm" == 640 ]] || fail "env file mode changed to $perm"

# Refuses an env file without the built-in admin; leaves it untouched.
printf 'KAIRON_UI_TOKEN=dummytoken\n' > "$d/ui2.env"
if KAIRON_UI_ENV="$d/ui2.env" "$tool" >/dev/null 2>&1; then fail "must refuse without the admin key"; fi
[[ "$(cat "$d/ui2.env")" == "KAIRON_UI_TOKEN=dummytoken" ]] || fail "refused run modified the file"
if KAIRON_UI_ENV="$d/missing.env" "$tool" >/dev/null 2>&1; then fail "must refuse a missing env file"; fi

echo "ok: kairon-ui-reset-password"
