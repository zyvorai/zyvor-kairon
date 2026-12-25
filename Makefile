# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

SHELL := /bin/sh
GO ?= go
IMAGE ?= ghcr.io/zyvorai/kairon
TAG ?= dev
VERSION ?= $(shell cat VERSION)
LDFLAGS := -s -w -X main.version=$(VERSION)
COVERAGE_THRESHOLD ?= 50

.PHONY: rbac-bundle all fmt fmt-check vet lint test test-race cover cover-check build clean validate rbac-coverage helm-check docker-build smoke krew-package krew-index stdlib-boundary license-headers test-macos-node docs-gen docs-check \
	migration-env migration-preflight migration-dry-run migration-matrix migration-audit-ci lab-secrets-checklist
all: fmt-check vet lint test-race cover-check build validate rbac-coverage helm-check smoke stdlib-boundary

stdlib-boundary:
	python3 scripts/check_stdlib_boundary.py

license-headers:
	python3 scripts/check_license_headers.py

test-macos-node:
	scripts/test-macos-node.sh

fmt:
	gofmt -w $$(find cmd internal -name '*.go' -type f)

fmt-check:
	test -z "$$(gofmt -l cmd internal)"

vet:
	$(GO) vet ./...

lint:
	golangci-lint run ./...

test:
	$(GO) test ./...

test-race:
	$(GO) test -race ./...

# Allocation and latency baselines for the control-plane paths. Compare
# repeated runs on the same machine; this is not a VM runtime benchmark.
.PHONY: bench-controlplane
bench-controlplane:
	$(GO) test -run '^$$' -bench 'BenchmarkFileLogRead|BenchmarkClientListMachines|BenchmarkLimiterAllow' -benchmem -count=5 ./internal/agentplane ./internal/kube ./internal/ratelimit

cover:
	$(GO) test -coverprofile=coverage.out ./internal/...

cover-check: cover
	@$(GO) tool cover -func=coverage.out | tee /dev/stderr | tail -1 | \
	awk -v m=$(COVERAGE_THRESHOLD) '{ pct=$$3; sub("%","",pct); \
	if (pct+0 < m) { printf "coverage %.1f%% is below threshold %d%%\n", pct, m; exit 1 } \
	else { printf "coverage %.1f%% meets threshold %d%%\n", pct, m } }'

build:
	mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/kairon-controller ./cmd/kairon-controller
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/kairon-node ./cmd/kairon-node
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/kaironctl ./cmd/kaironctl
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/kubectl-kairon ./cmd/kubectl-kairon
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/kairon-ui ./cmd/kairon-ui
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/kairon-csi-node ./cmd/kairon-csi-node
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/kairon-csi-controller ./cmd/kairon-csi-controller

smoke: build
	test "$$($(CURDIR)/bin/kaironctl version)" = "$(VERSION)"
	test "$$($(CURDIR)/bin/kubectl-kairon version)" = "$(VERSION)"
	test "$$($(CURDIR)/bin/kairon-controller --version)" = "$(VERSION)"
	test "$$($(CURDIR)/bin/kairon-node --version)" = "$(VERSION)"
	test "$$($(CURDIR)/bin/kairon-ui --version)" = "$(VERSION)"
	test "$$($(CURDIR)/bin/kairon-csi-node --version)" = "$(VERSION)"
	test "$$($(CURDIR)/bin/kairon-csi-controller --version)" = "$(VERSION)"
	$(CURDIR)/bin/kaironctl network --help >/dev/null
	$(CURDIR)/bin/kaironctl network status --help >/dev/null
	$(CURDIR)/bin/kaironctl selftest --help >/dev/null
	$(CURDIR)/bin/kaironctl selftest --list | grep -q '^boot '

docs-gen:
	python3 scripts/gen-docs-reference.py

docs-check:
	python3 scripts/check_docs.py
	python3 scripts/gen-docs-reference.py --check

validate: docs-check
	python3 scripts/validate.py
	python3 scripts/stability-check.py
	python3 -m unittest discover -s scripts/lib -p 'test_*.py'

crds:
	python3 scripts/gen-crd-bundle.py

rbac-coverage:
	python3 scripts/check_rbac_coverage.py

rbac-bundle:
	python3 scripts/gen-rbac-bundle.py

helm-check:
	python3 scripts/gen-rbac-bundle.py --check
	helm lint charts/kairon
	helm lint charts/kairon -f charts/kairon/values-production.yaml
	@# ui.rateLimit.rps/burst: no flag by default, rps=0 is passed through (it disables the limiter).
	@if helm template kairon charts/kairon --namespace kairon-system --set ui.enabled=true --set ui.token=ci | grep -q -- '-rate-limit-'; then \
		echo "helm-check: -rate-limit-* rendered with default values" >&2; exit 1; fi
	@helm template kairon charts/kairon --namespace kairon-system --set ui.enabled=true --set ui.token=ci \
		--set ui.rateLimit.rps=0 --set ui.rateLimit.burst=7 | grep -q -- '"-rate-limit-rps=0"'
	@# ui.service.nodePort: absent by default, rendered for NodePort, ignored for ClusterIP.
	@if helm template kairon charts/kairon --namespace kairon-system --set ui.enabled=true --set ui.token=ci | grep -q 'nodePort'; then \
		echo "helm-check: nodePort rendered with default values" >&2; exit 1; fi
	@helm template kairon charts/kairon --namespace kairon-system --set ui.enabled=true --set ui.token=ci \
		--set ui.service.type=NodePort --set ui.service.nodePort=31653 | grep -q 'nodePort: 31653'
	@if helm template kairon charts/kairon --namespace kairon-system --set ui.enabled=true --set ui.token=ci \
		--set ui.service.nodePort=31653 | grep -q 'nodePort'; then \
		echo "helm-check: nodePort rendered for ClusterIP" >&2; exit 1; fi
	@# migration.requireEncryptedDataPlane / heartbeatTTL: absent by default, rendered when set.
	@if helm template kairon charts/kairon --namespace kairon-system --set migration.enabled=true 2>/dev/null | grep -q -e '--migration-require-encrypted' -e '--migration-heartbeat-ttl'; then \
		echo "helm-check: migration node flags rendered with default values" >&2; exit 1; fi
	@helm template kairon charts/kairon --namespace kairon-system --set migration.enabled=true \
		--set migration.requireEncryptedDataPlane=true --set migration.heartbeatTTL=30m 2>/dev/null \
		| grep -q -e '"--migration-heartbeat-ttl=30m"'
	@# node.pressureReport / node.memoryReclaim.interval: no extra flags by default, rendered when set.
	@if helm template kairon charts/kairon --namespace kairon-system | grep -q -e '--pressure-report' -e '--memory-reclaim-interval'; then \
		echo "helm-check: pressure/reclaim interval flags rendered with default values" >&2; exit 1; fi
	@helm template kairon charts/kairon --namespace kairon-system --set node.pressureReport.enabled=false \
		--set node.pressureReport.interval=1m --set node.memoryReclaim.interval=5s \
		| grep -q -e '"--pressure-report-interval=1m"'
	@# node.guestMetadataGuard: on by default, a switch turns it off, denyCidrs is overridable.
	@helm template kairon charts/kairon --namespace kairon-system \
		| grep -q -e '"--guest-deny-cidrs=169.254.169.254/32,fd00:ec2::254/128,168.63.129.16/32"'
	@if helm template kairon charts/kairon --namespace kairon-system --set node.guestMetadataGuard.enabled=false | grep -q -e '--guest-deny-cidrs'; then \
		echo "helm-check: --guest-deny-cidrs rendered with node.guestMetadataGuard.enabled=false" >&2; exit 1; fi
	@helm template kairon charts/kairon --namespace kairon-system \
		--set 'node.guestMetadataGuard.denyCidrs={169.254.169.254/32}' | grep -q -e '"--guest-deny-cidrs=169.254.169.254/32"'
	@# tolerations: absent by default, rendered on kairon-node when set.
	@if helm template kairon charts/kairon --namespace kairon-system | grep -q 'tolerations:'; then \
		echo "helm-check: tolerations rendered with default values" >&2; exit 1; fi
	@helm template kairon charts/kairon --namespace kairon-system \
		--set 'node.tolerations[0].key=kairon.zyvor.dev/kvm' --set 'node.tolerations[0].operator=Exists' \
		| grep -q 'key: kairon.zyvor.dev/kvm'
	@# cloud examples render.
	@for f in eks gke aks; do \
		helm lint charts/kairon -f charts/kairon/examples/values-$$f.yaml >/dev/null && \
		helm template kairon charts/kairon --namespace kairon-system -f charts/kairon/examples/values-$$f.yaml >/dev/null \
		|| { echo "helm-check: examples/values-$$f.yaml does not lint or render" >&2; exit 1; }; done
	helm template kairon charts/kairon --namespace kairon-system \
		-f charts/kairon/values-production.yaml \
		--set webhook.tlsSecretName=ci-webhook-tls \
		--set webhook.caBundle=Y2ktY2EtYnVuZGxl \
		--set migration.dataplaneTlsSecretName=ci-migration-dataplane \
		>/dev/null
	@# runtime.managed: nothing privileged by default, refused without an image digest, opt-in label when enabled.
	@if helm template kairon charts/kairon --namespace kairon-system | grep -q -e 'kairon-runtime' -e 'fluxvm-managed-token-file'; then \
		echo "helm-check: managed runtime rendered with default values" >&2; exit 1; fi
	@if helm template kairon charts/kairon --namespace kairon-system --set runtime.managed.enabled=true >/dev/null 2>&1; then \
		echo "helm-check: managed runtime accepted without an image digest" >&2; exit 1; fi
	@out="$$(helm template kairon charts/kairon --namespace kairon-system --set runtime.managed.enabled=true \
		--set runtime.managed.image.digest=sha256:0000000000000000000000000000000000000000000000000000000000000000)" && \
		printf '%s\n' "$$out" | grep -q 'kairon.zyvor.dev/runtime: managed' && \
		printf '%s\n' "$$out" | grep -q -- '--fluxvm-managed-token-file=' && \
		printf '%s\n' "$$out" | grep -q 'kubernetes.io/arch: amd64'
	@# node.imageMaxDownloadBytes: absent by default, passed through as a plain integer when set.
	@if helm template kairon charts/kairon --namespace kairon-system | grep -q -- '--image-max-download-bytes'; then \
		echo "helm-check: --image-max-download-bytes rendered with default values" >&2; exit 1; fi
	@helm template kairon charts/kairon --namespace kairon-system --set node.imageMaxDownloadBytes=107374182400 \
		| grep -q -- '"--image-max-download-bytes=107374182400"'
	@# node.uefiFirmware: absent by default.
	@if helm template kairon charts/kairon --namespace kairon-system | grep -q -- '--uefi-firmware'; then \
		echo "helm-check: --uefi-firmware rendered with default values" >&2; exit 1; fi
	@helm template kairon charts/kairon --namespace kairon-system --set node.uefiFirmware=/usr/share/OVMF/OVMF_CODE_4M.fd \
		| grep -q -- '"--uefi-firmware=/usr/share/OVMF/OVMF_CODE_4M.fd"'
	@# node.diskDirs: nothing mounted by default; a directory shared with console.vmSocketDir is mounted once.
	@if helm template kairon charts/kairon --namespace kairon-system | grep -q -e 'vm-disks-'; then \
		echo "helm-check: node.diskDirs mounts rendered with default values" >&2; exit 1; fi
	@# The MachineExport scratch volume is writable with any values: the root filesystem is read-only.
	@for set in node.diskDirs=null console.enabled=true console.vmSocketDir=/var/lib/fluxvm/instances 'node.diskDirs={/srv/disks}' node.exportScratch=null; do \
		out="$$(helm template kairon charts/kairon --namespace kairon-system --set "$$set")" || exit 1; \
		test "$$(printf '%s\n' "$$out" | grep -c -- '- {name: export-scratch, mountPath: /var/lib/kairon-node/exports}$$')" = 1 && \
		test "$$(printf '%s\n' "$$out" | grep -A1 -- '- name: export-scratch$$' | grep -c 'emptyDir: {}')" = 1 || \
		{ echo "helm-check: export-scratch wrong with $$set" >&2; exit 1; }; done
	@helm template kairon charts/kairon --namespace kairon-system --set node.exportScratch.sizeLimit=50Gi \
		| grep -q 'emptyDir: {sizeLimit: "50Gi"}'
	@helm template kairon charts/kairon --namespace kairon-system --set node.exportScratch.hostPath=/srv/kairon-exports \
		--set node.exportScratch.sizeLimit=50Gi | grep -A3 -- '- name: export-scratch$$' | grep -q 'path: "/srv/kairon-exports"'
	@test "$$(helm template kairon charts/kairon --namespace kairon-system --set ui.enabled=true --set ui.token=ci --set console.enabled=true \
		--set console.vmSocketDir=/var/lib/fluxvm/instances --set 'node.diskDirs={/var/lib/fluxvm/instances,/var/lib/fluxvm/images}' \
		| grep -c 'mountPath: "/var/lib/fluxvm/instances"')" = 1
	@# The console and dashboard TLS Secrets are mode 0440: both pods need fsGroup.
	@test "$$(helm template kairon charts/kairon --namespace kairon-system --set ui.enabled=true --set ui.token=ci \
		--set console.enabled=true | grep -c 'fsGroup: 65532')" = 2
	@helm template kairon charts/kairon --namespace kairon-system --set ui.enabled=true --set ui.token=ci \
		--set ui.tls.secretName=ci-ui-tls | grep -q 'fsGroup: 65532'
	@# migration-adapter-tls (busybox, image user root) must set runAsUser or runAsNonRoot refuses it.
	@helm template kairon charts/kairon --namespace kairon-system --set migration.enabled=true \
		--set migration.adapterHostPath=/var/lib/kairon/migration-adapter --set migration.dataplaneTls=true \
		| grep -q 'securityContext: {runAsUser: 65532, runAsGroup: 65532, allowPrivilegeEscalation: false'
	@# adapter.hostEnvFile: adapter.env with data-plane TLS on, no adapter DaemonSet.
	@helm template kairon charts/kairon --namespace kairon-system --set migration.enabled=true \
		--set migration.adapterHostPath=/var/lib/kairon/migration-adapter --set migration.dataplaneTls=true \
		--set migration.adapter.hostEnvFile=true > $(CURDIR)/.helm-check-host-adapter.yaml
	@grep -q 'KAIRON_MIGRATION_DATA_TLS=true' $(CURDIR)/.helm-check-host-adapter.yaml
	@if grep -q 'name: kairon-migration-adapter,' $(CURDIR)/.helm-check-host-adapter.yaml; then \
		echo "helm-check: hostEnvFile rendered the adapter DaemonSet" >&2; rm -f $(CURDIR)/.helm-check-host-adapter.yaml; exit 1; fi
	@rm -f $(CURDIR)/.helm-check-host-adapter.yaml
	@# Setura: dashboard route, machine listeners and installer scripts (default off).
	scripts/test-setura-gateway.sh

# Multi-host migration matrix (docs/runbook-migration-matrix.md). Inputs come
# from the environment or LAB_ENV (a KEY=value file, keep it 0600).
# PROFILE=core is cold + live + live-ebpf; PROFILE=full is every case.
PROFILE ?= core
LAB_ENV ?=
MATRIX_FLAGS ?=
MATRIX_ENV = $(if $(LAB_ENV),--env-file=$(LAB_ENV))

migration-env:
	./scripts/migration-matrix.sh env $(MATRIX_ENV)

migration-preflight:
	./scripts/migration-matrix.sh preflight --profile=$(PROFILE) $(MATRIX_ENV) $(MATRIX_FLAGS)

# Inputs only, no network: each missing input with its `gh secret/variable set`
# line, then which rows would run or be "not run", and the exact command.
migration-dry-run:
	./scripts/migration-matrix.sh run --dry-run --profile=$(PROFILE) $(MATRIX_ENV) $(MATRIX_FLAGS)

migration-matrix: build
	./scripts/migration-matrix.sh run --profile=$(PROFILE) $(MATRIX_ENV) $(MATRIX_FLAGS)

# gh commands (no values) for the nightly inputs the repository still lacks.
# CHECKLIST_FLAGS passes through, e.g. CHECKLIST_FLAGS="--profile=core --offline".
CHECKLIST_FLAGS ?=
lab-secrets-checklist:
	./scripts/lab-secrets-checklist.sh $(CHECKLIST_FLAGS)

migration-audit-ci:
	./scripts/migration-matrix.sh audit-ci

# Multi-arch kubectl-kairon tarballs + filled dist/krew/kairon.yaml checksums.
# The committed deploy/krew/kairon.yaml stays the placeholder template.
krew-package:
	./scripts/krew-package.sh

# Copy a filled manifest into plugins/kairon.yaml (this repo's custom Krew index).
# Default source is dist/krew/kairon.yaml. To download a published release asset:
#   ./scripts/krew-index-sync.sh vX.Y.Z
# Only commit plugins/kairon.yaml when its checksums match the published archives.
krew-index:
	./scripts/krew-index-sync.sh

docker-build:
	docker build --target controller -t $(IMAGE)-controller:$(TAG) .
	docker build --target node -t $(IMAGE)-node:$(TAG) .

dist: all
	mkdir -p dist
	tar --exclude='./dist' --exclude='./bin' -czf dist/kairon-$(VERSION)-src.tar.gz .

clean:
	rm -rf bin dist coverage.out
