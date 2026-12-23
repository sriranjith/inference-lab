# Inference Lab build and development targets. Run `make help` for a summary.

# Image references; override IMAGE_TAG and IMAGE_REGISTRY for releases.
IMAGE_REGISTRY ?=
IMAGE_TAG ?= local
OPERATOR_IMG ?= $(IMAGE_REGISTRY)inference-operator:$(IMAGE_TAG)
PLATFORM_IMG ?= $(IMAGE_REGISTRY)inference-platform:$(IMAGE_TAG)
PREPARER_IMG ?= $(IMAGE_REGISTRY)inference-preparer:$(IMAGE_TAG)
SGLANG_IMG ?= inference-sglang:arm64-9a309d1e
KIND_OPERATOR_IMG = $(if $(IMAGE_REGISTRY),$(OPERATOR_IMG),docker.io/library/inference-operator:$(IMAGE_TAG))
KIND_PLATFORM_IMG = $(if $(IMAGE_REGISTRY),$(PLATFORM_IMG),docker.io/library/inference-platform:$(IMAGE_TAG))
KIND_PREPARER_IMG = $(if $(IMAGE_REGISTRY),$(PREPARER_IMG),docker.io/library/inference-preparer:$(IMAGE_TAG))

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -s -w -X inference.local/lab/internal/version.Version=$(VERSION) -X inference.local/lab/internal/version.Commit=$(COMMIT)

KIND_CLUSTER ?= inference-lab
KUBECTL ?= kubectl
KIND ?= kind
KUBE := $(KUBECTL) --context kind-$(KIND_CLUSTER)
CONTAINER_TOOL ?= docker
PLATFORMS ?= linux/amd64,linux/arm64
PORT ?= 8081

# Tools are installed into ./bin at pinned versions.
LOCALBIN ?= $(CURDIR)/bin
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
GOLANGCI_LINT ?= $(LOCALBIN)/golangci-lint
CONTROLLER_TOOLS_VERSION ?= v0.22.0
GOLANGCI_LINT_VERSION ?= v2.16.0

SHELL := /usr/bin/env bash -o pipefail
.SHELLFLAGS := -ec
.DEFAULT_GOAL := help

##@ General

.PHONY: help
help: ## Show this help.
	@awk 'BEGIN {FS = ":.*##"; printf "Usage: make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) }' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate CRDs and the operator ClusterRole from markers.
	$(CONTROLLER_GEN) crd paths="./api/..." output:crd:artifacts:config=config/crd/bases
	$(CONTROLLER_GEN) rbac:roleName=inference-lab-operator paths="./internal/controller/..." output:rbac:artifacts:config=config/rbac

.PHONY: generate
generate: controller-gen ## Generate DeepCopy methods.
	$(CONTROLLER_GEN) object paths="./api/..."

.PHONY: verify-generated
verify-generated: generate manifests ## Fail if generated code or manifests are stale.
	git diff --exit-code -- api config

.PHONY: fmt
fmt: ## Run go fmt.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet.
	go vet ./...

.PHONY: test
test: ## Run unit tests with the race detector and coverage.
	go test -race -coverprofile cover.out ./...

.PHONY: lint
lint: golangci-lint ## Run golangci-lint.
	$(GOLANGCI_LINT) run

.PHONY: lint-fix
lint-fix: golangci-lint ## Run golangci-lint with fixes.
	$(GOLANGCI_LINT) run --fix

##@ Build

.PHONY: build
build: generate ## Build all binaries into ./bin.
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(LOCALBIN)/manager ./cmd/manager
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(LOCALBIN)/platform-api ./cmd/platform-api
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o $(LOCALBIN)/preparer ./cmd/preparer
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o $(LOCALBIN)/inference-lab ./cmd/inference-lab

.PHONY: web
web: ## Build the web UI into web/dist.
	cd web && npm ci --no-audit --no-fund && npm run build

.PHONY: run
run: manifests generate ## Run the operator against the current kubeconfig context.
	go run ./cmd/manager

.PHONY: docker-build
docker-build: ## Build the operator, platform and preparer images.
	$(CONTAINER_TOOL) buildx build --load --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) -f build/manager.Dockerfile -t $(OPERATOR_IMG) .
	$(CONTAINER_TOOL) buildx build --load --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) -f build/platform-api.Dockerfile -t $(PLATFORM_IMG) .
	$(CONTAINER_TOOL) buildx build --load -f build/preparer.Dockerfile -t $(PREPARER_IMG) .

.PHONY: docker-buildx
docker-buildx: ## Build and push multi-architecture images.
	$(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) -f build/manager.Dockerfile -t $(OPERATOR_IMG) .
	$(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) -f build/platform-api.Dockerfile -t $(PLATFORM_IMG) .
	$(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) -f build/preparer.Dockerfile -t $(PREPARER_IMG) .

.PHONY: sglang-image
sglang-image: ## Build the SGLang CPU runtime image and load it into kind.
	$(CONTAINER_TOOL) buildx build --load -f build/sglang.Dockerfile -t $(SGLANG_IMG) .
	$(KIND) load docker-image $(SGLANG_IMG) --name $(KIND_CLUSTER)

.PHONY: build-installer
build-installer: manifests ## Render a single install manifest into dist/install.yaml.
	mkdir -p dist
	$(KUBECTL) kustomize config/default \
	  | sed -e 's#inference-operator:local#$(OPERATOR_IMG)#g' -e 's#inference-platform:local#$(PLATFORM_IMG)#g' -e 's#inference-preparer:local#$(PREPARER_IMG)#g' \
	  > dist/install.yaml

##@ Deployment (kind)

.PHONY: kind-create
kind-create: ## Create the development kind cluster.
	$(KIND) get clusters | grep -qx $(KIND_CLUSTER) || $(KIND) create cluster --name $(KIND_CLUSTER) --image kindest/node:v1.35.0

.PHONY: kind-load
kind-load: docker-build ## Build images and load them into kind.
	# Podman keeps short-name aliases (for example localhost/name:tag) that can
	# shadow the freshly built docker.io/library/name:tag image. Use the fully
	# qualified names so kind imports the image produced by docker-build.
	$(KIND) load docker-image $(KIND_OPERATOR_IMG) $(KIND_PLATFORM_IMG) $(KIND_PREPARER_IMG) --name $(KIND_CLUSTER)

.PHONY: install
install: manifests ## Install CRDs into the cluster.
	$(KUBE) apply -k config/crd

.PHONY: uninstall
uninstall: ## Remove CRDs (and all custom resources) from the cluster.
	$(KUBE) delete -k config/crd --ignore-not-found

.PHONY: deploy
deploy: build-installer ## Deploy the full lab to the kind cluster.
	$(KUBE) apply -f dist/install.yaml
	$(KUBE) -n inference-lab rollout restart deployment/inference-operator deployment/platform-api
	$(KUBE) -n inference-lab rollout status deployment/inference-operator --timeout=180s
	$(KUBE) -n inference-lab rollout status deployment/platform-api --timeout=180s

.PHONY: undeploy
undeploy: ## Remove the lab from the cluster.
	$(KUBE) delete -k config/default --ignore-not-found

.PHONY: up
up: kind-create kind-load deploy forward ## Create, build, deploy and port-forward.

.PHONY: forward
forward: ## Port-forward the platform API to localhost:$(PORT).
	$(KUBE) -n inference-lab port-forward --address 127.0.0.1 service/platform-api $(PORT):8080

.PHONY: network-policy
network-policy: ## Restrict model-server ingress (requires a NetworkPolicy-enforcing CNI).
	$(KUBE) apply -k config/network-policy

.PHONY: sample
sample: ## Apply the sample ModelDeployment.
	$(KUBE) apply -k config/samples

.PHONY: status
status: ## Show lab resources.
	$(KUBE) -n inference-lab get models,modelartifacts,modeldeployments,deployments,pods,services

##@ Tools

$(LOCALBIN):
	mkdir -p $(LOCALBIN)

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Install controller-gen.
$(CONTROLLER_GEN): | $(LOCALBIN)
	GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Install golangci-lint.
$(GOLANGCI_LINT): | $(LOCALBIN)
	GOBIN=$(LOCALBIN) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
