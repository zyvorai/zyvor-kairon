#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
#
# kairon-ui-reset-password: set a new random password for the dashboard's
# built-in "admin" account on a host installed with scripts/deploy-remote.sh,
# restart kairon-ui, and print the password once. The value is never logged.
#
# Run on the host as root:   sudo kairon-ui-reset-password
# For a Kubernetes (Helm) install use: kaironctl ui reset-password
#
# Test hooks (not for normal use): KAIRON_UI_ENV, KAIRON_CREDS_FILE,
# KAIRON_SYSTEMCTL.
set -euo pipefail

ENV_FILE="${KAIRON_UI_ENV:-/etc/kairon/kairon-ui.env}"
CREDS_FILE="${KAIRON_CREDS_FILE:-/root/kairon-dashboard-credentials.txt}"
SYSTEMCTL="${KAIRON_SYSTEMCTL:-systemctl}"
KEY=KAIRON_UI_DEFAULT_ADMIN_PASSWORD

die() { printf 'error: %s\n' "$*" >&2; exit 1; }

case "${1:-}" in
  -h|--help)
    sed -n '5,10p' "$0" | sed 's/^# \{0,1\}//'
    exit 0 ;;
  "") ;;
  *) die "unexpected argument '$1' (try --help)" ;;
esac

if [[ -z "${KAIRON_UI_ENV:-}" && "$(id -u)" != "0" ]]; then
  die "run as root: sudo kairon-ui-reset-password"
fi
[[ -f "$ENV_FILE" ]] || die "$ENV_FILE not found: the dashboard is not installed on this host with deploy-remote.sh. For Kubernetes use: kaironctl ui reset-password"
grep -qE "^${KEY}=." "$ENV_FILE" || die "$ENV_FILE has no built-in admin account ($KEY is not set); nothing to reset"

if command -v openssl >/dev/null 2>&1; then
  pw="$(openssl rand -hex 12)"
else
  pw="$(LC_ALL=C tr -dc 'a-km-zA-HJ-NP-Z2-9' < /dev/urandom | head -c 24)"
fi
[[ ${#pw} -ge 24 ]] || die "could not generate a random password"

# Rewrite in place with cat so the file keeps its owner, group and mode.
tmp="$(mktemp)"
trap 'rm -f "$tmp"' EXIT
{ grep -vE "^#?${KEY}=" "$ENV_FILE" || true; printf '%s=%s\n' "$KEY" "$pw"; } > "$tmp"
cat "$tmp" > "$ENV_FILE"

# Keep the saved copy in step, only if one exists.
if [[ -f "$CREDS_FILE" ]]; then
  url="$(sed -n 's/^URL: *//p' "$CREDS_FILE" | head -n1)"
  (
    umask 077
    {
      echo "Kairon dashboard sign-in. Keep this file private."
      echo
      echo "URL:      ${url:-https://$(hostname):18082}"
      echo "Username: admin"
      echo "Password: $pw"
      echo
      echo "Forgot it? On this host run: sudo kairon-ui-reset-password"
    } > "$CREDS_FILE.new"
  )
  chmod 0600 "$CREDS_FILE.new"
  mv "$CREDS_FILE.new" "$CREDS_FILE"
fi

"$SYSTEMCTL" restart kairon-ui || die "the password was changed but 'systemctl restart kairon-ui' failed; restart it yourself"

printf '\nNew dashboard password for admin (shown only once, save it now):\n\n  %s\n\n' "$pw"
[[ -f "$CREDS_FILE" ]] && printf 'The saved copy in %s was updated.\n' "$CREDS_FILE"
printf 'kairon-ui was restarted; sign in again in a few seconds.\n'
