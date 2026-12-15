# Inference Lab: advanced learning path

This path uses the repository as a hands-on inference systems course. It assumes backend and Kubernetes experience. Each stage produces an observable result and builds toward understanding inference performance, runtime integration, and serving-platform trade-offs. Use the [HLD](HLD.md) as the system map and the [README](../README.md) to set up the local cluster.

## Setup and lab safety

1. Review README prerequisites and verify the selected Kubernetes context before creating the local kind cluster. Use the explicit `kind-inference-lab` context for examples.
2. Create the cluster and deploy the lab with `make kind-create`, `make kind-load` and `make deploy`, then start the sample with `make sample` and `make status`.
3. Expose the platform with `make forward` and inspect the Playground and Admin pages.
4. Record machine/VM CPU, memory, architecture, storage, Go/Node versions, and container runtime. The Linux model Pod does not use macOS Metal.

**Checkpoint:** Explain which commands create cluster infrastructure, install CRDs/controllers, create a ModelDeployment, and expose the platform locally.

## Stage 1: Trace the end-to-end serving path

Follow a request from `POST /v1/chat/completions` through model lookup to the Kubernetes Service and runtime. Use the Playground, then inspect the model catalog, deployment status, Service, Pods, and logs.

```sh
kubectl --context kind-inference-lab get models,modeldeployments,deployments,services,pods -n inference-lab
kubectl --context kind-inference-lab describe md qwen-small -n inference-lab
kubectl --context kind-inference-lab logs deployment/qwen-small -n inference-lab
```

**Exercise:** Draw the request and response path. Identify where streaming begins, how cancellation propagates, and which component owns each decision.

**Checkpoint:** Distinguish catalog identity, Kubernetes Service identity, runtime model identity, and the requested model field.

## Stage 2: Learn Kubernetes desired state and reconciliation

Read the CRD and operator entry points. Compare `spec`, observed `status`, owner references, watches, `observedGeneration`, readiness probes, and generated Deployment fields. Watch the operator repair a deleted child Deployment:

```sh
kubectl --context kind-inference-lab delete deployment qwen-small -n inference-lab
kubectl --context kind-inference-lab get deployment qwen-small -n inference-lab -w
kubectl --context kind-inference-lab logs deployment/inference-operator -n inference-lab
```

**Exercise:** Change a safe field in `config/samples/inference_v1alpha1_modeldeployment.yaml`, reapply it, and trace the change from the API object through reconciliation. Inspect events for an intentionally invalid or unschedulable configuration in a disposable local cluster.

**Checkpoint:** Explain why controllers must be idempotent, why events/status/logs serve different purposes, and how eventual consistency appears in the UI.

## Stage 3: Trace artifact preparation and deployment

Follow registration, source revision resolution, preparation Job, artifact validation and hashing, PVC publication, deployment reference, read-only mount, and guarded cleanup. Inspect ModelArtifact, Job, PVC, and ModelDeployment objects while a model is prepared.

**Exercises:**

- Prepare a public GGUF model at a pinned revision and compare the manifest hash with the deployed artifact.
- Trace a Hugging Face snapshot path used by vLLM/SGLang and note the supported file-layout constraints.
- Stop a deployment and confirm the artifact remains. Then inspect the finalizer and cleanup Job lifecycle in a disposable model.

**Checkpoint:** Explain why source revision, artifact bytes, runtime format, and deployment profile must be represented separately. Identify what a SHA-256 hash proves and what it does not prove.

## Stage 4: Understand the inference workload

Study prefill, decode, KV cache, batching, quantization, sequence limits, context length, and queueing. Use runtime settings exposed by the deployment UI and inspect vLLM metrics where available.

**Exercises:**

- Compare concurrency 1, 2, and 4 while holding prompt, output cap, model, and runtime constant.
- Increase prompt length to emphasize prefill; increase output cap to observe decode time.
- Compare cache enabled and bypassed for repeated prefixes where the engine supports it.
- Observe how CPU/memory requests, runtime memory use, context length, and KV-cache allocation interact.

**Checkpoint:** Explain why aggregate throughput can improve while p95 latency worsens, why requested output tokens are only a cap, and why model weights plus KV cache determine memory pressure.

## Stage 5: Build benchmark discipline

Run the built-in benchmark and `hack/benchmark.py`; compare direct-to-runtime and through-gateway paths. Then run a GuideLLM model comparison when suitable hosted models are ready.

For each run, record model revision/hash, runtime and image digest, artifact/precision, architecture, VM/node resources, prompt and output lengths, concurrency, warm-up, sample count, and path. Inspect individual outcomes as well as aggregates.

**Exercises:**

- Compare first-content latency, end-to-end latency, output tokens/second, failure rate, and reported runtime prefill/decode metrics.
- Repeat runs and compare distributions. For small samples, treat tail percentiles cautiously.
- Compare quantized GGUF and Hugging Face FP32 only as whole configurations; do not attribute the result to the engine alone.
- Export reports and inspect which fields are measured, inferred, or absent.

**Checkpoint:** Explain that visible SSE chunks are not token counts, first-content latency is an approximation of TTFT, and server metrics may not cover every request.

## Stage 6: Study gateway auth, policy, and routing

Create a dedicated gateway client in Admin, grant only the model IDs/routes it needs, and call the standard `/v1/chat/completions` endpoint with an OpenAI-compatible client. Test rate, estimated-token, body-size, output, concurrency, and timeout behavior with nonsensitive prompts.

**Exercises:**

- Create a route across compatible hosted targets and compare least-active, round-robin, priority, runtime-queue, and prefix-affinity policies.
- Inspect response headers and Admin counters to identify selected routes, targets, runtime queue decisions, and fallback behavior.
- Compare direct and gateway measurements to understand the extra proxy and policy overhead.
- Inspect the Kubernetes Secret update/reload path and confirm the credential is not present in benchmark reports or Job specs.

**Checkpoint:** Explain why client limits and route counts are per process, why estimated token budget is not exact billing, and why a route policy cannot guarantee model quality or cache hits.

## Stage 7: Explore dynamic loading and capacity

Enable idle scale-to-zero for a supported vLLM/SGLang deployment, wait for scale-down, then send an authenticated gateway request and observe cold-start behavior. Inspect ModelDeployment request markers, readiness, gateway timeout, and operator events. Compare configured resource reservations with node allocatable capacity.

**Checkpoint:** Explain how expiring request markers reduce scale-down races, why they do not account for direct Service traffic, and why cold-start latency can exceed a request timeout. Describe the limits of current capacity estimates and runtime metric sampling.

## Stage 8: Extend the runtime or controller

Choose a contained extension and follow it through tests and observable behavior:

1. Add a runtime profile with a versioned image, artifact format, architecture constraints, and default resources.
2. Implement or extend its operator adapter: command/arguments, environment, mounts, probes, ports, and readiness semantics.
3. Add validation for catalog/deployment inputs and clear status/events for unsupported combinations.
4. Ensure the artifact preparer produces the exact format and the runtime can load it offline.
5. Add a reproducible benchmark workload and report metadata for the new engine.
6. Document failure modes and local-environment prerequisites in HLD and this path.

**Checkpoint:** Demonstrate one prepared model serving end to end and explain how the new runtime differs in artifact, scheduling, startup, metrics, and performance behavior.

## Stage 9: Readiness for production design discussions

Use the prototype's limits as design prompts. Propose concrete designs for:

- Admin authentication, tenant authorization, secret rotation, ingress, and network isolation.
- Distributed rate limits, quotas, idempotency, request accounting, and durable usage records.
- Multi-replica gateway routing, cache-aware scheduling, model pool capacity, retries, and backpressure.
- Artifact provenance/signature verification, private source access, garbage collection, and multi-node storage.
- High availability, controller leader election, upgrade compatibility, rollout strategy, and disaster recovery.
- Metrics/traces/logs, SLOs, alerts, load tests, and safe benchmark data handling.

For each proposal, state the failure mode it addresses, the state it adds, and the consistency or latency trade-off. The current lab does not implement these production guarantees.

## Suggested completion checklist

- [ ] Trace a chat request and streamed response through every component.
- [ ] Explain a reconciliation loop and recover a deleted child resource.
- [ ] Prepare an artifact, verify its metadata, deploy it, and clean it up safely.
- [ ] Run repeatable workload comparisons and interpret latency/throughput trade-offs.
- [ ] Configure a scoped gateway client and explain route policy behavior and limitations.
- [ ] Observe scale-to-zero and a cold start on a supported deployment.
- [ ] Add or propose a runtime adapter with explicit validation and observability.
- [ ] Distinguish the prototype's guarantees from a production system design.
