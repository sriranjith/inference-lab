# Inference Lab

Run an open-weight language model on local Kubernetes and trace what happens between registering the model and streaming its first response. Inference Lab is a hands-on learning project for model serving, Kubernetes operators, gateway routing, and inference benchmarking. Production deployment is outside its scope.

- **Serve a model.** Start with Qwen and llama.cpp on CPU, then explore vLLM and SGLang on compatible Linux ARM64 nodes.
- **Watch a Kubernetes operator work.** Follow `Model`, `ModelArtifact`, and `ModelDeployment` from the catalog to persistent model files, a running Pod, and a Kubernetes Service.
- **Measure the request path.** Compare latency and throughput, try different gateway routes, or observe a cold start after scaling to zero.

| Start here | What you'll find |
| --- | --- |
| [Quick start](#quick-start) | Build the lab, deploy a small model, and send your first prompt |
| [Learning path](docs/learning-path.md) | Exercises for reconciliation, artifacts, runtimes, routing, and benchmarks |
| [High-level design](docs/HLD.md) | Control plane, inference data plane, and system boundaries |
| [Development guide](docs/development.md) | Source layout, validation commands, and release workflow |

## Quick start

Use Docker running Linux containers with Buildx, `kind`, `kubectl`, `make`, Bash, and Go 1.27 as used by CI. Allow internet access for build dependencies, images, and weights. For the starter model, a reasonable starting allocation is 2 CPUs, 4 GiB of RAM for Docker, and 12 GiB of free disk. Larger runtimes or models need more. On macOS, kind runs the model in a Linux CPU container.

```sh
git clone https://github.com/sriranjith/inference-lab.git
cd inference-lab
make up
```

`make up` creates the `inference-lab` kind cluster, builds and loads the images, installs the lab, and keeps a port-forward open. Creating the kind cluster can update your current kubeconfig context. The Makefile targets and `kubectl` examples below use `kind-inference-lab`.

1. Open [the local Playground](http://127.0.0.1:8081). The source install starts with an empty model catalog. Keep `make up` running in its terminal.
2. Open **Admin → Models → + Register model**. Choose **Cluster deployment** and **GGUF**, then enter the values below.

   | Field | Value |
   | --- | --- |
   | Model ID | `qwen-demo` |
   | Display name | `Qwen 2.5 0.5B` |
   | Hugging Face repository | `Qwen/Qwen2.5-0.5B-Instruct-GGUF` |
   | Quantization | `Q4_K_M` |

3. On the model card, choose **Prepare**. Use revision `9217f5db79a29953eb74d5343926648285ec7e67` and filename `qwen2.5-0.5b-instruct-q4_k_m.gguf`. Wait for the artifact to show **Ready**.
4. Choose **Deploy** and select **llama.cpp CPU** (`llama-cpp-cpu-v2`). Use one replica, 1 CPU, and `2Gi` of memory. Wait for the deployment to show **Ready**. The first run downloads model files and the serving image, which can take several minutes.
5. Go to **Admin → Secrets → Gateway clients → Create client**. Use a client ID such as `local-demo`, allow `qwen-demo`, and copy the generated key when it appears. The UI shows the key once.
6. Return to **Playground**, select the model, paste the **Gateway client key**, and choose **Run inference**. Try “Explain Kubernetes reconciliation in two sentences.”

Keep the Admin UI on localhost. Use test prompts and local client keys for experiments.

## Send a request from the terminal

The gateway accepts OpenAI-compatible chat requests. Use a key authorized for the model ID, or authorize a gateway route ID and pass that as `model`. In Bash, paste your key at the prompt below.

```bash
IFS= read -rs -p 'Gateway client key: ' INFERENCE_LAB_KEY
printf '\n'
curl --fail-with-body --no-buffer http://127.0.0.1:8081/v1/chat/completions \
  -H "Authorization: Bearer ${INFERENCE_LAB_KEY}" \
  -H 'Content-Type: application/json' \
  -d '{"model":"qwen-demo","messages":[{"role":"user","content":"Explain Kubernetes reconciliation in two sentences."}],"max_tokens":64,"stream":true}'
unset INFERENCE_LAB_KEY
```

The response arrives as server-sent events. A complete stream ends with `data: [DONE]`.

## Explore the runtimes

| Runtime | Artifact | Included CPU profile |
| --- | --- | --- |
| llama.cpp | GGUF | Linux x86-64 and ARM64. Start here for a small local model. |
| vLLM | Hugging Face snapshot | Linux ARM64. Register a snapshot model and choose the vLLM profile at deploy time. |
| SGLang | Hugging Face snapshot | Experimental Linux ARM64 profile. Build its image with `make sglang-image`, then choose SGLang when deploying a compatible snapshot model. |

Open **Admin → Operations → Serving engines** to inspect runtime profiles. The [learning path](docs/learning-path.md) shows how to trace model readiness, compare runtimes and concurrency, and experiment with scale-to-zero.

## Troubleshooting

| What you see | What to check |
| --- | --- |
| The browser can't reach the lab | Resume the port-forward with `make forward`. If port 8081 is occupied, use `make forward PORT=8082` and open `http://127.0.0.1:8082`. |
| The catalog is empty | Register a model through Admin. The standalone `make sample` target creates a controller exercise named `qwen-small`, separate from the Playground catalog. |
| The artifact or deployment is stuck | Run `make status`. Check the artifact and deployment messages in Admin, then inspect events for the local namespace. |
| The gateway rejects a request | Check that the client is active, its key is current, and its allowed models include the exact model or route ID in the request. |

```sh
make status
kubectl --context kind-inference-lab -n inference-lab describe modeldeployment qwen-demo
kubectl --context kind-inference-lab -n inference-lab get events --sort-by=.metadata.creationTimestamp
```

Use Ctrl+C to close the port-forward and retain lab state. To remove the source-built lab and its local data, delete its dedicated cluster with `kind delete cluster --name inference-lab`.

For packaged builds, see [GitHub Releases](https://github.com/sriranjith/inference-lab/releases) and follow the instructions for the version you download. The source quick start above covers the current gateway and UI.
