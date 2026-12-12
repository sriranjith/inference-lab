# vLLM CPU feasibility spike

Tested on 12 December 2026 using vLLM 0.35.0 on Linux ARM64 in the Podman VM on the Mac. This is a standalone container test, not yet a Kubernetes deployment or platform integration.

## Result

The server reached `/health` and a chat completion returned `Hello!` for `smollm2-spike`. The image was `docker.io/vllm/vllm-openai-cpu:v0.35.0-arm64` (repository digest `sha256:c3eb008c0ff31c675c057face076405c7a678fb29bb4fe27846c938b984c0511`). The model was `HuggingFaceTB/SmolLM2-135M-Instruct`, downloaded by vLLM into this container, not prepared by the platform artifact controller. The model revision was not pinned in this exploratory run.

The VM was allocated 16 GB (reported as approximately 14.9 GiB). The vLLM container had a 4 GiB memory limit, 2 CPU quota, 512 MiB shared memory, float32, 512-token context, one maximum sequence, 64 MB KV cache, and eager mode. A `docker stats` sample during a request showed about 2.62 GiB container memory use; this is one observation, not a peak measurement or minimum requirement. vLLM logged model loading of about 18.8 seconds and 1.03 GiB model-loading memory. No controlled performance benchmark was run.

## Important correction

The initial 1.2 GiB test caused severe VM memory pressure but the subsequent logs also revealed that the test used an invalid `VLLM_CPU_OMP_THREADS_BIND=all` value. Therefore the failed attempt does not establish that memory alone caused the startup failure. The successful run used `VLLM_CPU_OMP_THREADS_BIND=nobind` and `OMP_NUM_THREADS=1`.

## Try the running server

```sh
curl http://127.0.0.1:18000/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"smollm2-spike","messages":[{"role":"user","content":"Say hello in one short sentence."}],"max_tokens":24,"temperature":0}'
```

The disposable test container is `inference-vllm-spike2`. Its model cache lives inside the container and is not persistent if the container is removed. It is not automatically registered with GenAI Platform. Stop it with `docker stop inference-vllm-spike2` when finished; restart it with `docker start inference-vllm-spike2` while the image and container remain available.

Next: implement Hugging Face snapshot preparation, validate the exact snapshot on a pinned revision, and add a vLLM runtime adapter and Kubernetes deployment. Validate behavior under Kubernetes separately before treating this as a platform runtime.
