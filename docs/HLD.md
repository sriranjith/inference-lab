# Inference Lab architecture

Inference Lab is a local learning environment for serving models on Kubernetes. It ships a Go operator, a web UI and platform API, an inference gateway, and two benchmark tools. The intended environment is a local kind cluster for experiments with model preparation, reconciliation, request routing, and inference performance.

Start with the [README](../README.md) to run the lab. Use the [learning path](learning-path.md) to observe each component in action.

## System context

| Area | What it owns |
| --- | --- |
| Control plane | The Admin UI sends changes to the platform API. The API stores model declarations in Kubernetes. The operator turns those declarations into preparation Jobs, serving Deployments, and Services. |
| Data plane | The platform's inference gateway admits and routes chat requests. The selected runtime loads the model weights and generates the response. |
| Experiments | The Playground sends individual chat requests. The built-in benchmark and GuideLLM generate workloads and store results on a separate volume. |

## Model lifecycle and control plane

The Kubernetes API stores desired state as three namespaced custom resources in `inference.local/v1alpha1`. A Custom Resource Definition (CRD) defines each resource's schema.

| Kind | What it represents |
| --- | --- |
| [`Model`](../api/v1alpha1/model_types.go) | A catalog entry with a stable ID. Hosted entries record the source and runtime family. External entries identify an OpenAI model. |
| [`ModelArtifact`](../api/v1alpha1/modelartifact_types.go) | A request to prepare files from a specific repository and revision. Status records preparation progress and, once ready, the resolved revision, digest, size, and storage path. |
| [`ModelDeployment`](../api/v1alpha1/modeldeployment_types.go) | Desired serving state, including the artifact reference, runtime profile, image, replica count, and CPU and memory settings. Status includes the observed generation and a `Ready` condition. |

```mermaid
flowchart TD
    API["Admin UI and platform API"] --> Model["Model"]
    API --> Artifact["ModelArtifact"]
    API --> Serving["ModelDeployment"]
    Artifact -->|"watched by"| Prepare["Artifact controller"]
    Prepare --> Job["Preparation Job"]
    Job -->|"writes files"| Volume["Artifact PVC"]
    Serving -->|"watched by"| Deploy["Deployment controller"]
    Artifact -->|"ready artifact"| Deploy
    Deploy --> Workload["Deployment and Service"]
    Workload --> Pod["Runtime Pods"]
    Pod -->|"read-only mount"| Volume
```

1. **Register.** The platform creates a `Model` so the catalog can refer to it by ID. Serving compute starts when you deploy it.
2. **Prepare.** The operator creates a Job for the `ModelArtifact`. The preparer resolves the Hugging Face revision to a commit, downloads the supported files, validates their layout, and publishes the files and a manifest on persistent storage. The recorded digest identifies the prepared bytes. Repository ownership and runtime compatibility require separate checks.
3. **Deploy.** The API checks that the artifact is ready and matches the selected profile, then copies the profile and image into a `ModelDeployment`. An engine adapter supplies arguments, environment variables, mounts, and probe settings. The controller creates or updates the owned Deployment and Service.
4. **Observe.** Runtime Pods load the weights and report health through startup and readiness probes. The operator sets `Ready=True` after the Deployment has observed its current generation and all requested replicas are ready. When that stalls, read the custom resource status, Pod events, and runtime logs.

If you delete a generated Deployment while its `ModelDeployment` still exists, the operator recreates it. Stopping the model through Admin deletes its `ModelDeployment`, so Kubernetes garbage-collects the owned workload and retains the prepared files. Artifact deletion has a separate finalizer and cleanup Job. It waits for serving references and active preparation Jobs to clear.

### Runtime profiles

The lab's [profile catalog](../internal/engine/profiles.go) defines the image, artifact format, node architecture, and initial resource settings for each runtime.

| Runtime | Prepared artifact | Linux CPU profile |
| --- | --- | --- |
| llama.cpp | GGUF file | AMD64 and ARM64. A separate ARM64 profile is also available. |
| vLLM | Hugging Face snapshot | ARM64. The deployment can set context length, concurrent sequences, KV-cache size, and CPU threads. |
| SGLang | Hugging Face snapshot | Experimental ARM64. Build and load the runtime image for the source-build cluster with `make sglang-image`. |

For the Admin flow, register a snapshot model under vLLM with the `FP32` catalog setting. Select the vLLM or SGLang profile when deploying that prepared snapshot. The profile determines which engine actually runs. The snapshot preparer supports a subset of Transformers layouts with Safetensors weights and tokenizer files. Check model and runtime compatibility before comparing engines.

The repository also ships a [legacy llama.cpp sample](../config/samples/inference_v1alpha1_modeldeployment.yaml) for inspecting the operator directly. Its runtime downloads a GGUF model at startup. The Admin workflow uses a prepared artifact.

## Inference data plane

The Playground and API clients submit an OpenAI-compatible request to `POST /v1/chat/completions`. The `model` field can name a catalog entry or a gateway route. This diagram shows the authenticated path for a hosted model.

```mermaid
sequenceDiagram
    participant C as Client
    participant G as Platform gateway
    participant K as Kubernetes API
    participant S as Model Service
    participant P as Runtime Pod
    C->>G: Submit chat request with client key
    G->>G: Check access and apply limits
    G->>K: Read catalog and readiness
    K-->>G: Model and workload status
    G->>S: Forward to the selected model
    S->>P: Route to a ready Pod
    P-->>G: Stream response through Service
    G-->>C: Relay the response as SSE
```

A route chooses the model target. For a hosted target, that model's Kubernetes Service routes the request to a ready Pod. An OpenAI-backed target instead receives the prompt through a provider call made with server-side credentials. Prompts sent to an external target leave the cluster.

Gateway clients have model or route permissions, request and estimated-token rate limits, a request-body limit, an output-token cap, a concurrency cap, and a timeout. Estimated token admission counts serialized request bytes plus requested output tokens. The gateway records actual usage separately when the upstream reports it. Admission and usage counters live in the platform process and reset at restart or when the gateway configuration reloads.

### Routing policies

| Policy | How it picks a target |
| --- | --- |
| Round robin | Rotates across ready targets. |
| Priority order | Picks the first ready target in the configured list. |
| Least active requests | Picks the target with the fewest routed requests currently in flight in this process. |
| Shortest runtime queue | Samples vLLM metrics and ranks targets by waiting requests, then running requests, then local in-flight requests. Missing or invalid metrics fall back to least active requests for that decision. |
| Prompt prefix affinity | Uses the route, client, and first submitted message to prefer the same ready target across requests. The Service may send later requests to a different Pod. |

For example, shortest runtime queue picks a ready vLLM target with zero waiting and two running requests over one with four waiting and one running. A Service scrape can see a single Pod's metrics even when the target has several replicas. Treat those measurements as snapshots. Once the gateway selects a target, an upstream error or interrupted stream ends the attempt.

### Dynamic loading

Admin can enable idle scale-to-zero for supported vLLM and SGLang deployments. The platform's idle suspender sets `ModelDeployment.spec.replicas` to zero and the operator applies that change to the Deployment. The artifact PVC and serving configuration remain in place.

Routes prefer ready targets. When a route has none, it can select a dynamically managed target. An authenticated request to such a target can restore the configured replicas and wait for readiness. Request leases stored on the custom resource coordinate wake-up and suspension, and stale leases expire. A cold start loads the weights back into memory and can exceed the request timeout.

Use the gateway for dynamically managed models. Direct Service traffic bypasses its activity tracking, so direct benchmark modes reject those targets. Disable dynamic loading before resizing a managed deployment.

## Benchmarking and observability

| Tool | What it measures | Where results live |
| --- | --- | --- |
| Built-in benchmark | Short streaming runs at fixed concurrency, through the gateway or directly against a ready backend. Reports show first-content latency, total latency, throughput, and failed or interrupted requests. | SQLite on the `benchmark-history` PVC |
| GuideLLM | Longer workloads run as Kubernetes Jobs. Each Job benchmarks up to six ready, cluster-hosted models sequentially. Gateway mode uses a dedicated benchmark credential. | Report files on the same benchmark PVC |

The benchmark labels first-content latency as TTFT. It measures time until the first content arrives in the client stream. SSE events may contain multiple tokens. Some runtimes also report token usage or timing details. The Admin runtime panel shows point-in-time vLLM queue and KV-cache metrics. Its configured CPU and memory values come from the workload spec.

For a comparison, record the model revision, artifact digest, runtime image, precision, machine resources, concurrency, prompts, warm-up, and request path. Change one variable at a time and repeat the run. Use nonsensitive benchmark prompts because run records or Job data can include them.

## Persistence and configuration

| Data | Location |
| --- | --- |
| Catalog, desired state, and observed status | Kubernetes custom resources |
| Prepared model files and manifests | `model-artifacts` PVC, mounted read-only by serving Pods that use prepared artifacts |
| Benchmark reports | `benchmark-history` PVC |
| Gateway configuration and generated client key hashes | `inference-gateway` Secret |
| Optional provider credentials | `inference-openai` Secret |
| GuideLLM gateway credential | `inference-gateway-benchmark` Secret |

## Operational scope

The documented setup uses one platform replica. Gateway credentials protect inference. Keep the default Admin UI and API on trusted local access. The optional [model-server NetworkPolicy](../config/network-policy/model-servers.yaml) requires a CNI that enforces NetworkPolicy.

The runtime profiles use Linux CPU containers. A kind node on macOS cannot use Metal through these profiles. Check node architecture and memory before choosing a profile. A model can pass readiness and still run out of resources under load. Production ingress, high availability, tenant isolation, distributed quotas, and billing are outside this lab's scope.

## Code map

See [Find the code](development.md#find-the-code) for source entry points and the development commands that exercise them.
