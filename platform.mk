.PHONY: platform-install platform-forward
platform-install:
	kubectl --context kind-inference-lab apply -f config/catalog.yaml
	docker buildx build --load -f Dockerfile.platform -t inference-platform:local .
	kind load docker-image inference-platform:local --name inference-lab
	kubectl --context kind-inference-lab apply -f config/platform.yaml
	kubectl --context kind-inference-lab rollout restart deployment/platform-api -n inference-lab
	kubectl --context kind-inference-lab rollout status deployment/platform-api -n inference-lab --timeout=180s
platform-forward:
	kubectl --context kind-inference-lab port-forward -n inference-lab service/platform-api 8081:8080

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
