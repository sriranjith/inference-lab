# What this lab teaches

Inference Lab is a small working system for learning how model serving fits together. Use the UI to run the lifecycle, then inspect the Kubernetes resources and measurements behind each action. The goal is to understand the trade-offs and failure modes, not just get a chat response.

## Learning outcomes

By completing the lab, you should be able to explain:

1. **The serving path:** a client sends an OpenAI-compatible chat request; the platform resolves a catalog model and routes it to either a cluster-hosted runtime or an external OpenAI model; streaming responses flow back to the client.
2. **Desired state and reconciliation:** the API creates Kubernetes custom resources; the operator watches them and creates or repairs workloads; `spec` is requested state, `status` is observed state, and readiness is more than a running Pod.
3. **The model lifecycle:** registration describes a model, preparation resolves and downloads an artifact, validation and hashing record what was prepared, and deployment mounts that artifact into a runtime. Catalog metadata, artifact state and deployment state are separate concerns.
4. **Runtime differences:** engines accept different artifact formats, flags, resource needs and hardware. A runtime profile packages those choices. Switching engines is a controlled deployment change, not simply changing a label.
5. **Inference performance:** prefill processes prompt tokens; decode generates output tokens; the KV cache retains attention state. Quantization can reduce memory needs with quality trade-offs. Batching and concurrency can improve aggregate throughput while increasing queueing and per-request latency.
6. **Benchmark discipline:** results depend on the model and revision, artifact and quantization, engine and version, hardware, prompt/output lengths, concurrency, warmup and measurement method. Streaming chunks are not necessarily tokens, and first-content latency is an approximation of TTFT.
7. **Operational boundaries:** Kubernetes readiness, resource requests, image pulls, model downloads, persistent volumes and runtime metrics each describe different parts of system health. A local demo does not provide production security, multi-tenant isolation or capacity guarantees.

## Follow one model end to end

1. Start the lab using the [setup guide](../README.md#build-from-source), then open the Playground and Admin.
2. Register a model in Admin. Note which fields describe the model and which identify its source, artifact format or runtime.
3. Prepare a hosted artifact. Inspect the resulting `ModelArtifact` and Job, and note the resolved source revision, checksum and persistent volume. See [model artifacts](model-artifacts.md).
4. Deploy the model with a runtime profile. Follow the `ModelDeployment` to its Deployment, Service and Pods. Inspect status and events while it becomes ready. See [deployment operations](deployment-operations.md).
5. Send a streaming chat request from the Playground. Trace the request to the model endpoint and observe how streaming completion differs from waiting for one complete response.
6. Run a benchmark and open its saved report. Identify workload settings, per-request outcomes, aggregate throughput, first-content and end-to-end latency, and which metrics the runtime supplied. See [operations and benchmarks](operations-and-benchmarks.md).

## Operator exercise

Use the sample resource and explicitly target the lab context:

```sh
kubectl --context kind-inference-lab describe md qwen-small -n inference-lab
kubectl --context kind-inference-lab delete deployment qwen-small -n inference-lab
kubectl --context kind-inference-lab get deployment qwen-small -n inference-lab -w
```

Explain the fields in `spec` and `status`, why the deleted Deployment returns, how owner references and watches contribute, and why the model needs a startup probe. Review the controller's CreateOrUpdate flow and `observedGeneration`; inspect controller logs and Pod events when image pulls or model downloads fail.

## Benchmark experiments

Change one factor at a time and retain the report for each run.

| Question | Experiment | Interpret |
| --- | --- | --- |
| What does concurrency change? | Compare concurrency 1, 2 and 4 with the same prompt and output cap. | Aggregate throughput may rise while queueing and tail latency worsen. |
| What does prompt length change? | Increase input context but keep output cap and concurrency fixed. | More prefill work can increase time to first content. |
| What does output length change? | Raise the output cap while holding the input constant. | Decode takes longer; the cap is a maximum, not a guaranteed output size. |
| Does prefix caching help? | Compare cache enabled and bypassed for repeated prompts, where supported. | Inspect cached-token counts and runtime prefill/first-content timings. |
| Do engines differ? | Use the same compatible model, precision, prompt, output cap and hardware where possible. | If any of these differ, describe the result as a whole-configuration comparison, not an engine-only result. |

For every comparison, record machine or VM resources, model revision and checksum, quantization or precision, runtime image digest and version, workload, warmup and measurement path. Repeat runs to see whether a difference persists. Do not compare a CPU Pod with a GPU result as if the engine alone caused the difference. GGUF Q4 and Hugging Face FP32 weights are different precision configurations.

## Architecture and next reading

Use the [architecture diagrams](architecture/README.md) to trace the platform, artifact lifecycle, deployment readiness, chat streaming and benchmark execution. Then read [the platform guide](platform.md) for catalog behavior, OpenAI configuration and runtime profiles.

As an extension exercise, add a runtime profile and its operator adapter. Consider what must change for a different artifact format, resource model, readiness signal and benchmark metric. The lab intentionally leaves production concerns such as authentication, authorization, admission validation, multi-tenant resource governance, high availability and durable distributed coordination outside its scope.
