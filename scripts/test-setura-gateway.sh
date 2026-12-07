#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
#
# Tests the Setura paths: what the chart renders (ui.gateway,
# machineGateway.gateway) and what scripts/install*.sh run, the latter against
# fake kubectl, helm and setura. Needs helm and bash; no cluster.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
chart="$here/../charts/kairon"
d="$(mktemp -d)"; trap 'rm -rf "$d"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
render() { helm template kairon "$chart" --namespace kairon-system --set ui.enabled=true --set ui.token=ci "$@"; }
has() { grep -qF -- "$2" "$1" || fail "$3: missing '$2'"; }
lacks() { ! grep -qF -- "$2" "$1" || fail "$3: unexpected '$2'"; }
refused() { # message, helm args...
  local msg="$1"; shift
  if render "$@" >"$d/out" 2>&1; then fail "render accepted: $*"; fi
  has "$d/out" "$msg" "refusal of $*"
}

# Default off: no Gateway API object, no generated certificate.
render >"$d/off.yaml"
for s in 'gateway.networking.k8s.io' 'kairon-ui-backend-tls' 'kairon-ui-ca'; do lacks "$d/off.yaml" "$s" default; done

# Dashboard through a chart-created Setura Gateway.
gw=(--set ui.gateway.enabled=true --set 'ui.gateway.hostnames[0]=kairon.example.com')
render "${gw[@]}" --set ui.gateway.tlsSecretName=edge-tls >"$d/gw.yaml"
for s in 'kind: Gateway' 'gatewayClassName: "setura"' 'hostname: "kairon.example.com"' 'port: 7443' \
  'type: RequestRedirect' 'kind: BackendTLSPolicy' 'hostname: "kairon-ui.kairon-system.svc"' \
  '{group: "", kind: ConfigMap, name: kairon-ui-ca}' 'name: kairon-ui-backend-tls' \
  'secretName: kairon-ui-backend-tls' 'value: /etc/kairon/ui-tls/tls.crt'; do has "$d/gw.yaml" "$s" setura; done

# Your own pod certificate: nothing generated, and the trust anchor is required.
own=(--set ui.tls.secretName=mine --set ui.gateway.backendTLS.hostname=dash --set ui.gateway.backendTLS.wellKnownCACertificates=System)
render "${gw[@]}" --set ui.gateway.plainHttp=true "${own[@]}" >"$d/own.yaml"
lacks "$d/own.yaml" kairon-ui-backend-tls own-cert
lacks "$d/own.yaml" RequestRedirect plain-http
has "$d/own.yaml" 'wellKnownCACertificates: "System"' own-cert
refused 'caCertificateRefs or wellKnownCACertificates' "${gw[@]}" --set ui.gateway.plainHttp=true --set ui.tls.secretName=mine --set ui.gateway.backendTLS.hostname=dash
refused 'tlsSecretName' "${gw[@]}"
refused 'mutually exclusive' "${gw[@]}" --set ui.gateway.plainHttp=true --set ui.gateway.tlsSecretName=edge-tls

# An existing Gateway: route and policy only.
render "${gw[@]}" --set ui.gateway.parentRef.name=edge >"$d/existing.yaml"
lacks "$d/existing.yaml" 'kind: Gateway' existing
has "$d/existing.yaml" 'kind: BackendTLSPolicy' existing

# Machine access listeners.
m=(--set machineGateway.enabled=true --set machineGateway.gateway.create=true)
l=(--set 'machineGateway.gateway.listeners[0].name=ssh-vm1' --set 'machineGateway.gateway.listeners[0].port=2201'
  --set 'machineGateway.gateway.listeners[0].namespace=team-a')
render "${m[@]}" "${l[@]}" >"$d/machines.yaml"
for s in 'name: "kairon-machines"' 'protocol: TCP' 'kind: TCPRoute}]' 'kubernetes.io/metadata.name: "team-a"' \
  '--machine-gateway-parent-name=kairon-machines' '--machine-gateway-parent-namespace=kairon-system'; do
  has "$d/machines.yaml" "$s" machines
done
render "${m[@]}" "${l[@]}" --set machineGateway.routeKind=TLSRoute >"$d/tls.yaml"
has "$d/tls.yaml" 'tls: {mode: Passthrough}' tlsroute
refused 'at least one entry' "${m[@]}"
refused 'listed twice' "${m[@]}" "${l[@]}" --set 'machineGateway.gateway.listeners[1].name=ssh-vm2' \
  --set 'machineGateway.gateway.listeners[1].port=2201' --set 'machineGateway.gateway.listeners[1].namespace=team-a'
refused 'parentRef.name is required' --set machineGateway.enabled=true

# Installers, against fakes that record their arguments.
bin="$d/bin"; mkdir "$bin"
cat >"$bin/kubectl" <<'FAKE'
#!/bin/sh
echo "kubectl $*" >>"$LOG"
case "$*" in
  "get gatewayclass"*"metadata.name"*) [ -z "$HAS_SETURA" ] || echo "zyvor.dev/setura-gateway edge-class" ;;
  "get gatewayclass"*) [ -z "$HAS_SETURA" ] || echo "zyvor.dev/setura-gateway" ;;
  "get crd"*) exit 1 ;;
  *"get svc setura-gateway"*) echo "80 443 7443" ;;
  "apply -f -") cat >/dev/null ;;
esac
FAKE
cat >"$bin/helm" <<'FAKE'
#!/bin/sh
echo "helm $*" >>"$LOG"
[ "$1" != status ]
FAKE
cat >"$bin/setura" <<'FAKE'
#!/bin/sh
echo "setura $*" >>"$LOG"
FAKE
chmod +x "$bin"/*
export LOG="$d/log" HAS_SETURA="" PATH="$bin:$PATH"
unset KAIRON_GATEWAY_HOST KAIRON_GATEWAY_TLS_SECRET KAIRON_GATEWAY_PLAIN_HTTP KAIRON_GATEWAY_HTTPS_PORT KAIRON_NAMESPACE KAIRON_CHART HELM_EXTRA_ARGS SETURA_IMAGE SETURA_SERVICE_TYPE GATEWAY_API_VERSION GATEWAY_API_CHANNEL
run() { : >"$LOG"; "$here/install.sh" >"$d/out" 2>&1; }

run || fail "plain install: $(cat "$d/out")"
lacks "$LOG" ui.gateway 'install without a host'
lacks "$LOG" gatewayclass 'install without a host'

export KAIRON_GATEWAY_HOST=kairon.example.com
if run; then fail "a host without a certificate was accepted"; fi
lacks "$LOG" 'helm upgrade' 'refused install'

export KAIRON_GATEWAY_TLS_SECRET=edge-tls
HAS_SETURA=1 run || fail "gateway install: $(cat "$d/out")"
lacks "$LOG" 'setura gateway install' 'cluster that already has Setura'
for s in ui.gateway.enabled=true ui.gateway.className=edge-class 'ui.gateway.hostnames[0]=kairon.example.com' ui.gateway.tlsSecretName=edge-tls; do
  has "$LOG" "$s" 'gateway install'
done
has "$d/out" 'https://kairon.example.com:7443' 'gateway install'

: >"$LOG"; "$here/install-setura-gateway.sh" >"$d/out" 2>&1 || fail "setura install: $(cat "$d/out")"
has "$LOG" 'setura gateway install --namespace setura-system --expose-gateway-ports' 'empty cluster'
has "$LOG" '/v1.7.0/standard-install.yaml' 'empty cluster'

echo "test-setura-gateway: OK"
