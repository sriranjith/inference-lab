# Inference gateway

The gateway protects the standard `POST /v1/chat/completions` endpoint. The prior `/gateway/v1/chat/completions` URL remains an authenticated compatibility alias. It routes configured model aliases to the same hosted and OpenAI model catalog used by the lab. This is a single-instance learning implementation, not a production gateway or a replacement for a properly secured ingress.

Both inference URLs require a gateway client key and fail closed when no gateway configuration is present. The Admin API remains under its existing access rules; do not expose local Admin to untrusted clients. When the public demo wrapper is enabled, its existing global inference rate/concurrency limits, input restrictions and provider-visibility rules also apply to gateway calls.

## Configuration

At startup the platform loads `INFERENCE_GATEWAY_CONFIG` as JSON. The Kubernetes deployment reads this value from key `config.json` of the Secret named `inference-gateway`. When absent, inference returns HTTP 503 until a client is created. Invalid configuration stops startup. In **Admin → Gateway**, create and edit clients, rotate keys, or revoke access. A generated key is shown only once. Saving a change updates the Secret and reloads the gateway without restarting; limits and counters reset on each change, and already-started requests can finish. External Secret edits require restarting the platform. Restrict Admin access: anyone with Admin access can manage inference credentials.

New credentials are stored as SHA-256 hashes. Existing plaintext keys in legacy configuration are converted to hashes on the first client change, without changing their values. The current process environment may still contain the original startup configuration until the next restart. Configure Secrets outside source control. Example legacy format (replace the placeholder with a random key):

```json
{
  "aliases": {"qwen-small": "qwen-2-5-0-5b-vllm"},
  "clients": [{
    "id": "support-app",
    "apiKey": "REPLACE-WITH-A-RANDOM-SECRET-AT-LEAST-32-CHARS",
    "models": ["qwen-small"],
    "requestsPerMinute": 60,
    "estimatedTokensPerMinute": 100000,
    "maxInputBytes": 16000,
    "maxOutputTokens": 256,
    "maxConcurrent": 2,
    "timeoutSeconds": 120
  }]
}
```

Model permissions apply to the requested alias or model ID. Aliases resolve to registered model IDs. Use distinct credentials per client. Example setup for the explicitly named local cluster, after creating a private configuration file:

```sh
kubectl --context kind-inference-lab -n inference-lab create secret generic inference-gateway --from-file=config.json=/path/to/private-gateway.json
kubectl --context kind-inference-lab -n inference-lab rollout restart deployment/platform-api
```

For an existing Secret, update it using your usual Kubernetes Secret management workflow. Changing a key requires updating the Secret and restarting the platform. Avoid passing secrets in command arguments or committing them to the repository.

After port-forwarding the platform, configure an OpenAI client with base URL `http://127.0.0.1:8081/v1` and its gateway credential. The Playground asks for a scoped client key and keeps it in page memory, not persistent browser storage. The gateway protects chat completions only; the existing model list and Admin API have their existing access rules.

## Intelligent routing across models

In **Admin → Gateway → Model routing**, create a route ID, select registered target models, and choose a policy. Add that route ID to the calling client's allowed model IDs under **Clients & keys**. Send the route ID in the `model` field, or select it in the Playground. Choose targets with compatible behavior and data-handling requirements: routing does not evaluate model quality, price, capabilities, or residency, and may send prompts to an external provider if configured as a target.

**Admin → Gateway → Model pools** shows the same routes as pools, with each target's readiness, runtime, configured replicas and per-replica CPU and memory requests. These are reservations, not measured CPU or memory consumption. The page also shows local routing counts and samples vLLM queue and KV-cache usage from one Service-selected runtime replica. In the Playground, a routed response displays the selected model and routing signal reported by the gateway; direct requests display the requested model. Model deployment remains separate for each model.

## On-demand loading for hosted models

For a deployed vLLM or SGLang model, use **Admin → Models → Dynamic loading** to enable an idle timeout (60–86400 seconds). The platform keeps the prepared artifact and deployment configuration and scales the workload to zero after the timeout. A subsequent authenticated gateway request restores the configured replica count and waits for readiness. The first request may fail with a timeout if startup exceeds the client's gateway timeout (maximum 180 seconds); retry once the model is ready. Disabling dynamic loading restores the configured replicas. A three-minute grace period protects requests already running when the feature is enabled. The idle controller polls every 15 seconds.

Gateway requests use expiring request markers on the ModelDeployment resource; resource-version checks coordinate acquisition and scale-down across platform replicas. Markers expire after ten minutes if a platform process dies, and active gateway requests have a maximum timeout of 180 seconds. These controls do not observe traffic sent directly to model Services. Keep all clients on the gateway and enforce network isolation if untrusted workloads can reach the model Services; built-in direct benchmark modes are rejected for managed models. Enablement is blocked while a local benchmark or GuideLLM experiment is active. The built-in benchmark coordination is local to a platform process; concurrent administrative actions across multiple platform replicas are not coordinated. Resource changes require disabling dynamic loading first.

For a route, ready targets are preferred. If none is ready, the gateway may choose an unloaded or loading dynamically managed target. This is scale-to-zero for separate vLLM or SGLang workloads, not a shared model-server process or a memory-budget eviction system. There is no automatic eviction of another model to make capacity for a cold start.

For every group request, the gateway checks the ready catalog and applies the selected policy:

- **Least active requests** (default for existing routes): choose the target with the fewest in-flight requests routed through groups by this process; ties rotate.
- **Round robin**: rotate across ready targets without considering their active request counts.
- **Priority order**: choose the first ready target in the configured order; reorder targets in the route form.
- **Shortest runtime queue** (`runtime-queue`): query the vLLM metrics endpoint for each ready target, choose the fewest waiting requests, then the fewest running requests, then locally active requests. Queries run concurrently with a two-second deadline. If any ready target lacks valid metrics, use local least-active routing for the whole decision. The `X-Inference-Routing-Signal` header reports `runtime-queue` or `least-inflight-fallback`; the Admin routing page also shows fallback counts.
- **Prompt prefix affinity** (`prefix-affinity`): consistently hash the client ID, route, first message and target to select a ready target. Identical prefixes for a client select the same target across platform processes when their ready sets agree. Prompts are not stored by this policy. It does not check runtime cache contents, balance traffic, or guarantee a cache hit.

Local counts include streaming until the response finishes or the handler returns. Runtime queue metrics reflect traffic from any source reaching the sampled vLLM backend, including direct traffic and other gateway replicas, but the Service may sample only one of multiple runtime replicas. They are a point-in-time observation, not a distributed reservation; SGLang and external providers currently trigger fallback. Prefix affinity selects a model Service, not a particular runtime replica, so Service load balancing may prevent cache reuse. If no target is ready, the request returns 503. The gateway does not retry another target on failure, including after partial streaming output. Readiness can change between selection and execution. Catalog lookup occurs on each group request and adds Kubernetes/API overhead. The response headers `X-Inference-Route` and `X-Inference-Target` identify the selected group and model; the upstream response model field can identify the selected model. Routing counts, fallback counts and per-target selection totals appear in Admin and reset with gateway configuration changes or process restart.

Saving a route replaces the route configuration, validates targets against registered model IDs, migrates legacy plaintext client keys to hashes, and reloads the gateway. Routes are distinct from static aliases; a route ID may not conflict with an existing alias or registered model at save time. Route IDs need explicit client authorization. Existing requests continue on the previous gateway instance during configuration changes.

## Benchmark paths and network isolation

Both the built-in benchmark and GuideLLM offer **Direct to runtime** and **Through gateway**. The built-in benchmark takes a client key in memory and excludes it from saved reports. Direct mode is an administrative diagnostic and calls the model service directly.

GuideLLM gateway mode requires a separate Kubernetes Secret named `inference-gateway-benchmark` with key `api-key`. Create a dedicated gateway client in Admin whose model permissions include every model to be tested, then securely create that Secret from its generated key. The benchmark pod receives a Secret reference, never the literal key in its spec. A local loopback proxy adds the credential to gateway requests; the GuideLLM subprocess does not receive it. Gateway measurements include this extra local proxy hop. The gateway's client limits also apply to warm-up and measured requests; use appropriately scoped benchmark limits and interpret 429 responses as policy rejections.

For example, after placing the one-time key in a private file without a trailing newline:

```sh
kubectl --context kind-inference-lab -n inference-lab create secret generic inference-gateway-benchmark --from-file=api-key=/path/to/private-key
```

When rotating or revoking that client, update or remove the benchmark Secret separately. A missing Secret prevents the gateway-mode pod from starting. Never use the `inference-gateway` configuration Secret as the benchmark credential Secret.

`config/model-network-policy.yaml` is an optional starting point for restricting model-server ingress to platform and GuideLLM pods in the same namespace. Apply it only after verifying that your CNI enforces Kubernetes NetworkPolicy and that all required clients and probes will continue to work. The documented kind environment may not enforce NetworkPolicy. Pod labels are not an identity boundary against a principal permitted to create or relabel pods; use appropriate namespace, RBAC, ingress and network controls. This file is not automatically applied and does not by itself make the lab production-secure.

## Policies and accounting

- Requests must have an allowed model, non-empty messages, and a valid output limit. If omitted, the platform's default of 256 output tokens is subject to the client's configured limit.
- `maxInputBytes` limits the **entire serialized request body**, including messages and tool definitions. It is a byte limit, not a tokenizer-enforced input-token limit.
- The estimated token budget reserves the input request's byte length plus the requested maximum output tokens before forwarding. This is a conservative *workload estimate*, not an exact tokenizer count or a guaranteed upper bound for every model and tokenizer. The reservation is not refunded for failures or shorter outputs. It uses a token bucket refilled continuously; the request-rate policy uses a separate token bucket. Requests rejected by the estimated budget may already have consumed a request-rate allowance.
- Request rate, estimated budget and concurrency are per client, per platform process. Counters and limits reset on restart and are not coordinated across replicas. There is no distributed quota, billing ledger, exact tokens-per-minute enforcement, queue, retries, or automatic fallback. Excess requests receive HTTP 429. The gateway retries no inference request, including interrupted streams.
- Timeouts include upstream streaming and propagate cancellation through the HTTP request context. After response headers or stream content have been delivered, an interruption cannot be converted into a new HTTP error; the client must treat an incomplete stream as interrupted.
- The gateway records successful, failed, rejected and interrupted requests and reported provider token usage in memory. `GET /api/admin/gateway/metrics` returns counters by configured client ID while the gateway is enabled. Usage totals cover only responses that actually include compatible usage fields; missing usage is not zero usage. Logs contain client IDs, requested model IDs, status, duration and reported usage, but not prompts or credentials. Use the existing admin protections when exposing metrics.
