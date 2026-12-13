PLATFORM_CLUSTER ?= inference-lab
PLATFORM_PORT ?= 8081

define platform-kubeconfig
set -eu; \
kubeconfig=$$(mktemp "$${TMPDIR:-/tmp}/inference-lab-kubeconfig.XXXXXX"); \
trap 'unlink "$$kubeconfig"' EXIT; \
KIND_EXPERIMENTAL_PROVIDER=docker kind get kubeconfig --name "$(PLATFORM_CLUSTER)" > "$$kubeconfig"; \
export KUBECONFIG="$$kubeconfig";
endef

platform-kubectl = kubectl --context "kind-$(PLATFORM_CLUSTER)"

.PHONY: platform-install platform-forward platform-up
platform-install:
	@$(platform-kubeconfig) \
	docker buildx build --load -f Dockerfile.platform -t inference-platform:local .; \
	KIND_EXPERIMENTAL_PROVIDER=docker kind load docker-image inference-platform:local --name "$(PLATFORM_CLUSTER)"; \
	$(platform-kubectl) apply -f config/catalog.yaml; \
	$(platform-kubectl) apply -f config/platform.yaml; \
	$(platform-kubectl) rollout restart deployment/platform-api -n inference-lab; \
	$(platform-kubectl) rollout status deployment/platform-api -n inference-lab --timeout=180s

platform-forward:
	@$(platform-kubeconfig) \
	$(platform-kubectl) port-forward --address 127.0.0.1 -n inference-lab service/platform-api "$(PLATFORM_PORT):8080"

platform-up: platform-install
	$(MAKE) platform-forward

.PHONY: artifact-install
artifact-install:
	docker buildx build --load -f Dockerfile.preparer -t inference-preparer:local .
	kind load docker-image inference-preparer:local --name inference-lab
	kubectl --context kind-inference-lab apply -f config/artifact.yaml
	kubectl --context kind-inference-lab apply -f config/crd.yaml
	docker buildx build --load -t inference-operator:local .
	kind load docker-image inference-operator:local --name inference-lab
	kubectl --context kind-inference-lab apply -f config/operator.yaml
	kubectl --context kind-inference-lab rollout restart deployment/inference-operator -n inference-lab
	kubectl --context kind-inference-lab rollout status deployment/inference-operator -n inference-lab --timeout=180s
	$(MAKE) platform-install

.PHONY: sglang-image
sglang-image:
	docker buildx build --load -f Dockerfile.sglang -t inference-sglang:arm64-9a309d1e .
	kind load docker-image inference-sglang:arm64-9a309d1e --name inference-lab
