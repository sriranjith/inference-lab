# Inference Lab: high-level design

## Purpose and scope

Inference Lab is an educational Kubernetes system for preparing model artifacts, deploying local inference runtimes, sending OpenAI-compatible chat requests, routing requests through a configurable gateway, and measuring workloads. It combines a Go platform API and UI with Kubernetes custom resources and controllers. It is a local learning prototype, not a production multi-tenant platform.

The design supports local hosted models and optional OpenAI-backed catalog entries. Runtime and artifact support vary by profile: llama.cpp uses GGUF, while the vLLM and SGLang paths use prepared Hugging Face snapshots. CPU profiles are experimental and depend on compatible Linux architecture and resources. The platform can also run GuideLLM comparison Jobs and manage gateway routes, request limits, and scale-to-zero for supported hosted workloads.

## System context

```mermaid
flowchart LR
  Client["Playground or API client"] --> Platform["Platform API and UI"]
  Admin["Admin UI"] --> Platform
  Platform --> Catalog["Kubernetes catalog and custom resources"]
  Catalog --> Operator["Inference operator"]
  Operator --> Workload["Model Deployment and Service"]
  Workload --> Runtime["llama.cpp, vLLM, or SGLang"]
  Platform -->|"optional provider request"| OpenAI["OpenAI API"]
  Platform --> History["Benchmark SQLite on PVC"]
  Platform --> Artifacts["Model artifact PVC"]
  Client -->|"chat request / stream"| Platform
```

### Main components

| Component | Responsibility |
| --- | --- |
| `cmd/platform-api` | Builds the Kubernetes client, composes gateway, public-access and logging middleware, runs the idle suspender, and serves HTTP with graceful shutdown. |
| `internal/apiserver`, `internal/platform` | HTTP handlers over a domain layer that owns catalog operations, status mapping, provider settings, upstream requests and Kubernetes persistence. |
| `internal/gateway`, `internal/dynamicload` | Gateway authentication, limits and routing; scale-to-zero leases and suspension. |
| `web/src` | Playground, benchmark workflows, model catalog, gateway and Kubernetes admin pages. |
| `api/v1alpha1` | Custom resource types; kubebuilder markers generate the CRDs. |
| `cmd/manager`, `internal/controller`, `internal/engine` | Controller-runtime manager reconciling ModelArtifact and ModelDeployment resources into Jobs, Deployments, Services and status, using per-runtime engine adapters. |
| `cmd/preparer`, `internal/preparer` | Resolves public model sources, validates supported artifact layouts, computes hashes, and publishes prepared files. |
| `internal/benchmark` | Sends streaming workloads and computes request and aggregate metrics. |
| GuideLLM Job | Runs longer model-comparison experiments independently of the browser and stores reports on the benchmark PVC. |
| Kubernetes | Supplies scheduling, service discovery, workload lifecycle, persistent volumes, and custom-resource storage. |

The platform currently runs as a single replica in the documented local setup. SQLite benchmark history, the artifact volume, and model workloads are separate persistence and execution concerns.

## Model lifecycle and control plane

The Kubernetes API is the source of truth for model declarations and serving desired state. The platform API validates user actions and writes custom resources; the operator reconciles those resources into native Kubernetes objects and reports observed state.

```mermaid
flowchart TD
  Register["Register model"] --> Model["Model catalog resource"]
  Model --> Prepare["Prepare source revision"]
  Prepare --> Artifact["ModelArtifact resource and preparation Job"]
  Artifact --> PVC["Validated files and manifest on artifact PVC"]
  Model --> Deploy["Deploy with runtime profile"]
  Artifact --> Deploy
  Deploy --> MD["ModelDeployment resource"]
  MD --> Reconcile["Operator reconciliation"]
  Reconcile --> Native["Deployment and Service"]
  Native --> Ready["Readiness and status"]
```

1. **Register:** create a namespaced Model entry with a stable model ID and source/runtime metadata.
2. **Prepare:** a ModelArtifact and Job resolve a source revision, fetch supported files, validate structure, compute hashes, and publish to the artifact PVC. Supported public Hugging Face layouts are intentionally limited; validation does not authenticate the source or prove model/runtime compatibility.
3. **Deploy:** the platform resolves a versioned runtime profile and creates a ModelDeployment with the chosen artifact, image, and resource settings.
4. **Reconcile:** the operator creates or updates the serving Deployment and Service. Pods mount artifacts read-only where applicable and run the profile's engine adapter.
5. **Observe:** readiness is reflected in custom-resource status and Admin. Kubernetes events and logs provide detail for scheduling, pull, preparation, or runtime failures.

Stopping a deployment retains prepared artifacts. Artifact cleanup uses a finalizer and cleanup Job, and is blocked while a ModelDeployment refers to the artifact. Changing source, format, runtime, or precision generally requires stopping the deployment and replacing its artifact. Runtime profile changes are copied into the deployment spec; changing the catalog profile does not mutate an existing deployment.

## Inference data plane

The standard chat endpoint is `POST /v1/chat/completions`. Inference can be sent directly to a registered model or to a configured gateway route ID. Streaming responses are relayed using server-sent events; the browser or client receives chunks until the `[DONE]` marker.

```mermaid
sequenceDiagram
  participant C as Client
  participant G as Gateway
  participant Cat as Catalog and Kubernetes
  participant S as Selected model Service
  participant R as Runtime or provider
  C->>G: POST chat completion with client key
  G->>G: Authenticate, authorize model, enforce limits
  G->>Cat: Resolve route targets and readiness
  Cat-->>G: Ready target set
  G->>S: Forward request (or call provider)
  S->>R: Runtime request
  R-->>C: Streamed completion through gateway
```

For a hosted model, the platform resolves the catalog model to its Kubernetes Service. For an OpenAI-backed model, the platform uses server-side credentials and sends the prompt to the configured provider. Gateway routes can select among registered targets; target selection does not evaluate model quality, cost, residency, or task suitability. An external model can therefore receive prompts if configured as a route target.

### Gateway authentication and limits

- Chat completion URLs require a gateway client key and fail closed when no gateway configuration is loaded. New client keys are shown once and stored as SHA-256 hashes.
- A client has explicit model or route permissions, request-rate and estimated-token budgets, maximum request body size, output-token cap, concurrent request limit, and timeout.
- Request-rate and estimated-token buckets are separate. Estimated usage is based on serialized request bytes plus requested output tokens; it is not tokenizer-exact billing. Rejected or failed requests do not necessarily refund reservations.
- Limits, in-flight counters, route counters, and usage accounting are in memory and per platform process. They reset at restart/configuration reload and are not coordinated across replicas.
- Admin manages credentials and routes. The existing Admin API and local UI are not protected as a production identity boundary; keep them local or behind trusted access controls.

### Routing policies

Each route has a stable ID, an ordered set of registered targets, and a policy. The route ID must also be allowed for the client.

| Policy | Selection behavior | Main limitation |
| --- | --- | --- |
| Least active requests | Chooses the target with the fewest in-flight routed requests observed by this process; ties rotate. | Local in-flight counts are not distributed. |
| Round robin | Rotates across ready targets. | Does not account for request duration or load. |
| Priority order | Selects the first ready target in configured order. | Can concentrate traffic on the first target. |
| Shortest runtime queue | Queries vLLM metrics concurrently and selects by waiting requests, running requests, then local active requests. | A missing/invalid metric on any ready target falls back for the decision; Service metrics may sample one replica and do not represent a reservation. |
| Prompt prefix affinity | Hashes client, route, first message and targets to select consistently when ready sets agree. | Does not inspect KV-cache contents, balance load, or guarantee cache reuse; Service load balancing can still pick a different runtime Pod. |

Ready targets are preferred. For supported dynamically managed vLLM/SGLang workloads, a route may select an unloaded target and trigger scale-up. The gateway does not retry another target after upstream errors or partial streams. Selection and execution are subject to readiness races. Route changes replace in-memory configuration; existing requests can complete on the prior configuration.

### Dynamic loading

An administrator can set an idle timeout for supported hosted vLLM or SGLang deployments. The platform scales the Kubernetes workload to zero while retaining its artifact and deployment configuration, then an authenticated gateway request restores configured replicas and waits for readiness. The idle controller polls periodically; request markers on ModelDeployment resources coordinate acquisition and scale-down and expire if a platform process exits.

This is workload scale-to-zero, not in-process model swapping or memory-budget eviction. Direct Service traffic is not observed by gateway activity accounting. Cold starts can exceed a client's timeout. Resource changes require disabling dynamic loading. Built-in direct benchmark modes are rejected for managed models, but network isolation must be enforced separately if other workloads must not bypass the gateway.

## Benchmarking and observability

The built-in benchmark sends fixed-concurrency streaming requests and records per-request outcomes plus aggregate latency and throughput. It can measure direct Service traffic or the gateway path. First-content latency approximates TTFT; SSE chunks are not guaranteed to represent individual tokens. Reports may include server-reported token usage and runtime prefill/decode timings when available. SQLite history is persisted on the benchmark-history PVC; the UI exposes recent reports and supports export.

GuideLLM comparison runs in a Kubernetes Job, measures up to six ready cluster-hosted deployments sequentially, and stores report files on the benchmark PVC. Gateway mode uses a separately managed benchmark client Secret and a local credential-injecting proxy. Use nonsensitive prompts: workload prompts are present in job metadata/PVC and built-in report records may also include prompts.

Runtime metric panels are point observations. vLLM queue/KV metrics can reflect direct and gateway traffic reaching the sampled backend, but may represent only one replica. Configured CPU and memory values are Kubernetes reservations, not measured consumption. Neither path is a time-series monitoring or alerting system.

For meaningful comparisons, record hardware/VM limits, architecture, model revision and artifact hash, precision/quantization, engine and image digest, workload, warm-up, measurement path, and software versions. Compare one variable at a time and repeat runs. Small samples and different model formats or precision do not establish an engine-only performance difference.

## Persistence and configuration

| Data | Storage | Lifecycle |
| --- | --- | --- |
| Model catalog and desired deployment state | Kubernetes custom resources | Reconciled by operator; delete and update through Admin/API or Kubernetes. |
| Prepared model files and manifests | Model-artifacts PVC | Retained when deployment stops; removed by guarded artifact cleanup. |
| Benchmark history | SQLite database on benchmark-history PVC | Recent runs shown in UI; older reports remain in the database. GuideLLM jobs/files are retained until separately cleaned. |
| OpenAI credentials | `inference-openai` Secret | Read by platform service account; API exposes configured status, not the key. |
| Gateway config and client key hashes | `inference-gateway` Secret / process memory | Admin updates Secret and reloads gateway; counters reset on reload. |
| GuideLLM gateway credential | `inference-gateway-benchmark` Secret | Referenced by benchmark Job; rotate/revoke separately from gateway client config. |

Do not commit secrets. Keep the UI and Admin private. The optional model NetworkPolicy is a starting point only; enforcement depends on the CNI and workload identity/RBAC configuration.

## Reliability, security, and explicit limits

- The documented environment is a local kind cluster, typically one Linux node inside a VM. It does not expose macOS Metal to Linux model Pods.
- The platform/API is designed and configured as a single instance. Gateway quotas and counters, benchmark coordination, and some admin operations are process-local. Multi-replica correctness is not guaranteed.
- Authentication and authorization for the general Admin/catalog APIs, production ingress, tenant isolation, admission policy, distributed quota enforcement, durable queueing, billing, high availability, and capacity governance are outside the prototype's scope.
- Model pulls and source downloads require network access. Initial model loads can take minutes and consume substantial memory, CPU, disk, and network bandwidth.
- Readiness does not guarantee inference success under load. Resource requests are estimates; runtime OOMs, unsupported architectures, image pull failures, and model incompatibility remain possible.
- Gateway routing has no automatic retry/fallback after a target is selected. Dynamic loading can incur cold starts. Runtime queue metrics are best-effort observations.
- Local artifact hashes identify downloaded bytes but do not authenticate repository ownership. Snapshot validation supports a subset of public repository layouts and does not execute remote code.

## Code map

| Path | Main design area |
| --- | --- |
| `cmd/platform-api`, `internal/apiserver`, `internal/platform` | HTTP APIs, catalog, inference proxy, Kubernetes integration, benchmarks. |
| `internal/gateway`, `internal/dynamicload` | Gateway, routing policies, scale-to-zero. |
| `api/v1alpha1`, `cmd/manager`, `internal/controller`, `internal/engine` | Custom resource types, reconciliation and runtime adapters. |
| `cmd/preparer`, `internal/preparer` | Artifact fetch, validation and publication. |
| `internal/benchmark` | Built-in request execution, metric calculation and history store. |
| `cmd/inference-lab`, `internal/lab` | Local launcher. |
| `web/src` | Playground, benchmark UI and administration. |
| `config` | Kustomize tree: generated CRDs and operator role, RBAC, workloads, storage, optional network policy. |
| `build` | Container image definitions. |

## Local entry point

For prerequisites, safe local-cluster setup, and commands, start with the repository [README](../README.md). `make up` builds, deploys and port-forwards the lab; on an installed cluster, `make forward` exposes it at `http://127.0.0.1:8081` by default.
