# Operations and benchmarks

The admin view shows artifact and deployment status separately. The controller reports image pull, unschedulable and crash failures; inspect Pod events and logs for details. A deployment that references an unavailable artifact reports ArtifactNotReady. Reconciliation checks periodically, so updates can take up to 30 seconds.

The artifact finalizer runs a cleanup Job when an artifact is deleted. The API and controller block cleanup while ModelDeployment resources reference it. Stop all referencing deployments before clicking Delete artifact in Admin. Cleanup retains the model catalog record; it removes files under that artifact ID, not orphaned staging directories. If cleanup fails, the resource stays deleting: inspect the cleanup Job and its logs. Deletion is irreversible. The safety check is not a distributed transaction or admission policy; do not use concurrent out-of-band Kubernetes writes while deleting in this single-admin lab. Existing artifacts acquire their finalizer when the upgraded controller reconciles them.

## Benchmark experiments

The Benchmarks page sends a fixed-concurrency streaming workload directly to the model Service. Each worker sends the next request after its current stream finishes. One warm-up runs first. Timings include the network between the platform and the model Service, runtime queueing and model execution. Use `bench/benchmark.py` against port 8081 `/v1/chat/completions` to measure through the inference proxy, with matching workload settings.

| To learn about | Run the baseline and variant | Look for |
| --- | --- | --- |
| Prefix cache reuse | Compare the runtime default with cache bypass on llama.cpp | Compare cached and uncached input tokens, runtime prefill and time to first content. |
| Request overlap | Change concurrency from 1 to 4 | Compare output throughput, p95 first-content latency and p95 end-to-end latency. Throughput can rise while individual requests slow down. |
| Prefill | Add the supplied background context | Check reported input tokens and first-content latency. Repeated prompts can reuse cached prefixes. |
| Decode | Raise the output cap from 64 to 128 | Check actual output tokens, finish reasons, time per output token and end-to-end latency. The cap is an upper bound. |

First-content latency approximates TTFT. End-to-end latency stops at the SSE `[DONE]` marker. Time per output token estimates decode cadence from the interval between the first and last visible chunks divided by reported output tokens minus one. The UI reports coverage because usage and visible chunks vary by engine and request. Output throughput measures aggregate successful output tokens over the timed run, including time spent on failed requests. Percentiles use successful requests and nearest rank. With fewer than 20 successes, p95 equals the slowest successful request. Repeat experiments to check whether differences persist. [NVIDIA inference metric definitions](https://docs.nvidia.com/nim/benchmarking/llm/metrics)

Each saved report includes the workload, requested deployment settings, artifact metadata and individual request outcomes. The SQLite database lives on the `benchmark-history` PVC and the UI shows the 30 most recent runs. The expanded metrics release starts with an empty history. New reports retain the warm-up separately and include cached input tokens and engine prefill/decode timings where reported. The cache reuse percentage uses only successful requests with both input and cache counts. Keep the PVC to retain history across platform pod replacements. Record host load, machine or VM resources and runtime image digest separately for comparisons. Use nonsensitive prompts because the report stores the prompt.

The only implemented runtime is llama.cpp with a single GGUF file. SGLang and vLLM require runtime-specific model formats, image, execution flags and compatible hardware. The current Mac kind cluster runs on Linux CPU; it does not expose Apple Metal. Do not label GGUF/llama.cpp measurements as vLLM or SGLang. Supporting a new engine requires a format-aware artifact schema, runtime adapter and a compatible environment; these are future work. Public benchmark comparisons must record exact source, date, hardware, model revision, quantization, workload, runtime version and metrics. No public benchmark numbers are bundled or inferred.
