#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

# Install or upgrade Kairon with its dashboard, optionally served through Setura.
# Without KAIRON_GATEWAY_HOST nothing Gateway related is touched.
#
#   ./scripts/install.sh
#   KAIRON_GATEWAY_HOST=kairon.example.com KAIRON_GATEWAY_TLS_SECRET=kairon-edge-tls ./scripts/install.sh
#
# Env (all optional):
#   KAIRON_NAMESPACE           release namespace (kairon-system)
#   KAIRON_CHART               chart (default: charts/kairon of this checkout)
#   KAIRON_GATEWAY_HOST        serve the dashboard through Setura at this hostname
#                              (ui.gateway.*): installs Setura first only if the
#                              cluster has none (install-setura-gateway.sh)
#   KAIRON_GATEWAY_TLS_SECRET  kubernetes.io/tls Secret in the release namespace
#                              for the browser-facing HTTPS listener (port 7443)
#   KAIRON_GATEWAY_PLAIN_HTTP  1 = no certificate: plain HTTP on port 80, logins
#                              in clear text (labs only)
#   KAIRON_GATEWAY_HTTPS_PORT  HTTPS listener port (7443)
#   HELM_EXTRA_ARGS            extra arguments for `helm upgrade --install`
# plus the variables of install-setura-gateway.sh (SETURA_*, GATEWAY_API_*).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
NS="${KAIRON_NAMESPACE:-kairon-system}"
CHART="${KAIRON_CHART:-$here/../charts/kairon}"
HOST="${KAIRON_GATEWAY_HOST:-}"
TLS_SECRET="${KAIRON_GATEWAY_TLS_SECRET:-}"
HTTPS_PORT="${KAIRON_GATEWAY_HTTPS_PORT:-7443}"

for tool in kubectl helm; do
  command -v "$tool" >/dev/null 2>&1 || { echo "$tool is required but not installed" >&2; exit 1; }
done

args=(upgrade --install kairon "$CHART" --namespace "$NS" --create-namespace --set ui.enabled=true)
# Keep what an existing release was installed with.
if helm status kairon --namespace "$NS" >/dev/null 2>&1; then
  args+=(--reset-then-reuse-values)
fi

if [[ -n "$HOST" ]]; then
  if [[ -z "$TLS_SECRET" && "${KAIRON_GATEWAY_PLAIN_HTTP:-}" != "1" ]]; then
    echo "set KAIRON_GATEWAY_TLS_SECRET (or KAIRON_GATEWAY_PLAIN_HTTP=1 to send logins in clear text)" >&2
    exit 1
  fi
  if [[ -n "$TLS_SECRET" ]] && ! kubectl -n "$NS" get secret "$TLS_SECRET" >/dev/null 2>&1; then
    echo "Secret $NS/$TLS_SECRET not found; create it first:" >&2
    echo "  kubectl create namespace $NS; kubectl -n $NS create secret tls $TLS_SECRET --cert=CERT --key=KEY" >&2
    exit 1
  fi
  "$here/install-setura-gateway.sh"
  class="$(kubectl get gatewayclass -o jsonpath='{range .items[*]}{.spec.controllerName}{" "}{.metadata.name}{"\n"}{end}' |
    awk '$1 == "zyvor.dev/setura-gateway" && !found { print $2; found = 1 }')"
  [[ -n "$class" ]] || { echo "no Setura GatewayClass found" >&2; exit 1; }
  args+=(--set ui.gateway.enabled=true --set "ui.gateway.className=$class" --set "ui.gateway.hostnames[0]=$HOST"
    --set "ui.gateway.httpsPort=$HTTPS_PORT")
  if [[ -n "$TLS_SECRET" ]]; then
    args+=(--set "ui.gateway.tlsSecretName=$TLS_SECRET" --set ui.gateway.plainHttp=false)
  else
    args+=(--set ui.gateway.tlsSecretName= --set ui.gateway.plainHttp=true)
  fi
fi
# shellcheck disable=SC2206
[[ -n "${HELM_EXTRA_ARGS:-}" ]] && args+=(${HELM_EXTRA_ARGS})

echo "Installing Kairon into namespace $NS ..."
helm "${args[@]}"

if [[ -n "$HOST" ]]; then
  kubectl -n "$NS" rollout status deploy/kairon-ui --timeout=300s
  # Fail loudly rather than leave a route nobody serves.
  if ! kubectl -n "$NS" wait --for=jsonpath='{.status.parents[0].conditions[?(@.type=="Accepted")].status}'=True httproute/kairon-ui --timeout=90s; then
    echo "Setura did not accept HTTPRoute $NS/kairon-ui: kubectl -n $NS describe httproute kairon-ui" >&2
    exit 1
  fi
  if ! kubectl -n "$NS" wait --for=jsonpath='{.status.ancestors[0].conditions[?(@.type=="Accepted")].status}'=True backendtlspolicy/kairon-ui --timeout=90s; then
    echo "Setura did not accept BackendTLSPolicy $NS/kairon-ui: kubectl -n $NS describe backendtlspolicy kairon-ui" >&2
    echo "(a Setura install without RBAC for backendtlspolicies, such as the 0.9.1 Helm chart, cannot serve it)" >&2
    exit 1
  fi
  port=80
  [[ -n "$TLS_SECRET" ]] && port="$HTTPS_PORT"
  ports="$(kubectl -n setura-system get svc setura-gateway -o jsonpath='{.spec.ports[*].port}' 2>/dev/null || true)"
  if [[ " $ports " != *" $port "* ]]; then
    echo "WARNING: Service setura-system/setura-gateway does not expose port $port (it has: ${ports:-none found})." >&2
    echo "Run Setura with --expose-gateway-ports or add the port to its Service (docs/guides/setura-gateway.md)." >&2
  fi
  echo
  if [[ -n "$TLS_SECRET" ]]; then echo "Dashboard: https://$HOST:$port"; else echo "Dashboard: http://$HOST"; fi
  echo "Point $HOST at the address of: kubectl -n setura-system get svc setura-gateway"
fi
