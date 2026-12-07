#!/usr/bin/env bash
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

# Install Setura (Zyvor's Gateway API controller and built-in proxy) and the
# `setura` GatewayClass, but only when the cluster has no Setura yet. A cluster
# that already has one is left exactly as it is. Creates the setura-system
# namespace and controller, and the Gateway API CRDs if they are missing.
# Needs kubectl and, only when installing, the `setura` CLI on PATH
# (https://github.com/zyvorai/zyvor-setura-gateway/releases).
#
#   ./scripts/install-setura-gateway.sh
#
# Env (all optional):
#   SETURA_IMAGE          controller image (default: the one matching the CLI)
#   SETURA_SERVICE_TYPE   ClusterIP (Setura's default), NodePort or LoadBalancer
#   GATEWAY_API_VERSION   CRD release applied when the CRDs are missing (v1.7.0)
#   GATEWAY_API_CHANNEL   standard (default) or experimental; machine access
#                         (TCPRoute/TLSRoute v1alpha2) needs experimental
set -euo pipefail

GATEWAY_API_VERSION="${GATEWAY_API_VERSION:-v1.7.0}"
GATEWAY_API_CHANNEL="${GATEWAY_API_CHANNEL:-standard}"
CONTROLLER=zyvor.dev/setura-gateway

command -v kubectl >/dev/null 2>&1 || { echo "kubectl is required but not installed" >&2; exit 1; }

classes="$(kubectl get gatewayclass -o jsonpath='{range .items[*]}{.spec.controllerName}{"\n"}{end}' 2>/dev/null || true)"
if grep -qx "$CONTROLLER" <<<"$classes"; then
  echo "Setura is already installed in this cluster, leaving it as is."
  exit 0
fi

command -v setura >/dev/null 2>&1 || {
  echo "the setura CLI is required to install Setura: https://github.com/zyvorai/zyvor-setura-gateway/releases" >&2
  exit 1
}

if ! kubectl get crd gateways.gateway.networking.k8s.io >/dev/null 2>&1; then
  echo "Installing the Gateway API ${GATEWAY_API_VERSION} ${GATEWAY_API_CHANNEL} CRDs ..."
  kubectl apply --server-side -f "https://github.com/kubernetes-sigs/gateway-api/releases/download/${GATEWAY_API_VERSION}/${GATEWAY_API_CHANNEL}-install.yaml"
  kubectl wait --for=condition=Established crd/gateways.gateway.networking.k8s.io --timeout=60s
fi

# --expose-gateway-ports: Setura's Service carries 80 and 443 only; with this the
# controller adds a port for every other listener (the dashboard's 7443, machine
# SSH/RDP listeners).
args=(gateway install --namespace setura-system --expose-gateway-ports)
[[ -n "${SETURA_IMAGE:-}" ]] && args+=(--image "$SETURA_IMAGE")
[[ -n "${SETURA_SERVICE_TYPE:-}" ]] && args+=(--service-type "$SETURA_SERVICE_TYPE")

echo "Installing Setura ..."
manifest="$(setura "${args[@]}")"
kubectl apply -f - <<<"$manifest"
kubectl -n setura-system rollout status deploy/setura-gateway --timeout=180s
kubectl wait --for=condition=Accepted gatewayclass/setura --timeout=60s
