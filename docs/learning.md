# Learning by changing the system

1. Apply the sample and inspect `kubectl --context kind-inference-lab describe md qwen-small -n inference-lab`. Explain desired state (spec), observed state (status), and why a model needs a startup probe.
2. Delete the Deployment (`kubectl --context kind-inference-lab delete deployment qwen-small -n inference-lab`). Observe its recreation, then explain owner references, watch events and reconciliation.
3. Run the benchmark at concurrency 1, 2 and 4. Record CPU allocation, model digest, runtime image digest, hardware, memory and cluster settings alongside results. Compare TTFT, request throughput and errors.
4. Increase the prompt length in the benchmark; explain prefill versus decode. Increase max_tokens; compare end-to-end latency. These are different workloads and should not be combined into a direct comparison.
5. Review how the controller uses CreateOrUpdate, detects readiness and reports observedGeneration. Find what happens if an image cannot pull or the model download fails.

## Serving concepts

- Prefill processes prompt tokens; decode generates tokens one step at a time. KV cache retains attention state and grows with context and concurrency.
- Batching shares computation among requests. More concurrency can raise aggregate throughput while increasing queueing and latency.
- Quantization lowers model storage and memory demands, with potential quality and performance trade-offs.
- A model benchmark is only comparable when model, quantization, runtime, hardware, prompt and output lengths, concurrency, warmup and measurement method match. Streaming chunks are not necessarily tokens.

## Public benchmark comparison

Use an identified published result with a link and record model, quantization, engine and version, hardware, prompt and output lengths, batch/concurrency and measurement method. Label mismatched runs directional; do not compare Mac CPU Pod results to an NVIDIA GPU as an engine-only comparison. The SGLang traffic benchmark can target compatible OpenAI endpoints: https://docs.sglang.io/docs/developer_guide/bench_serving . Its own tokenization and workload must be matched for a meaningful comparison.
