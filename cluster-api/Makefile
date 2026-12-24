# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

GO ?= go
VERSION ?= v0.1.0
IMAGE ?= ghcr.io/zyvorai/kairon-capi:$(VERSION)
CONTROLLER_GEN ?= $(GO) run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.21.0
ENVTEST ?= $(GO) run sigs.k8s.io/controller-runtime/tools/setup-envtest@release-0.25
OUT ?= out/infrastructure-kairon/$(VERSION)

.PHONY: generate test release image

generate:
	$(CONTROLLER_GEN) object:headerFile=boilerplate.go.txt crd paths=./api/... output:crd:dir=config/crd

test:
	KUBEBUILDER_ASSETS="$$($(ENVTEST) use 1.37.x -p path)" REQUIRE_ENVTEST=1 $(GO) test ./...

# A clusterctl local repository.
release:
	rm -rf $(OUT) && mkdir -p $(OUT)
	{ cat config/default/manager.yaml; for f in config/crd/*.yaml; do cat "$$f"; done; } | \
		sed 's|ghcr.io/zyvorai/kairon-capi:v0.1.0|$(IMAGE)|' > $(OUT)/infrastructure-components.yaml
	cp metadata.yaml templates/cluster-template*.yaml $(OUT)/

image:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE) .
