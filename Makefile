CONTEXT := kind-inference-lab
K := kubectl --context $(CONTEXT)

.PHONY: cluster install sample status port-forward test
cluster:
	kind create cluster --name inference-lab --image kindest/node:v1.35.0
install:
	docker buildx build --load -t inference-operator:local .
	kind load docker-image inference-operator:local --name inference-lab
	$(K) apply -f config/crd.yaml
	$(K) wait --for=condition=Established crd/modeldeployments.inference.local --timeout=60s
	$(K) apply -f config/operator.yaml
	$(K) rollout status deployment/inference-operator -n inference-lab --timeout=120s
sample:
	$(K) apply -f samples/qwen.yaml
status:
	$(K) get modeldeployments,deployments,pods,services -n inference-lab
port-forward:
	$(K) port-forward -n inference-lab service/qwen-small 8080:8080
test:
	go test ./...

include platform.mk
