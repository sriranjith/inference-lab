# Inference Lab

Learn inference serving and Kubernetes operators by running a small open-weight model locally, changing the desired state, and benchmarking the endpoint. This is an educational prototype, not a production-ready serving platform.

[Visit the project site](https://sriranjith.github.io/inference-lab/) for setup guides and interactive architecture diagrams.

## Architecture

[Explore the Archify diagrams](docs/architecture/README.md) for the platform, artifact lifecycle, deployment readiness, chat streaming, and benchmarks.

`ModelDeployment` → Go controller → Kubernetes Deployment + Service → llama.cpp server → Qwen 0.5B GGUF.

The operator watches custom resources and owned workloads, reconciles the declared image/model/resources, and reports readiness in status. The first model is downloaded by each Pod at startup. The local kind cluster uses Linux CPU; it does not pass the Mac's Metal GPU into the model Pod. No cloud inference service is involved; downloading images and weights requires network access.

## Run a packaged release

Download and extract the archive for your operating system and CPU from [Releases](https://github.com/sriranjith/inference-lab/releases). Keep the bundled `tools` directory next to the launcher.

| Host | Archive |
| --- | --- |
| macOS, Apple Silicon | `inference-lab-darwin-arm64.tar.gz` |
| macOS, Intel | `inference-lab-darwin-amd64.tar.gz` |
| Linux, x86-64 | `inference-lab-linux-amd64.tar.gz` |
| Linux, ARM64 | `inference-lab-linux-arm64.tar.gz` |
| Windows, x86-64 | `inference-lab-linux-amd64.tar.gz` inside WSL2 with Docker integration |

Start Docker with Linux containers. Allocate at least 2 CPUs and 3 GiB of RAM to Docker, with 4 GiB RAM and 12 GiB available disk recommended. The first run downloads container images and the starter model.

```sh
./inference-lab up
```

Open **http://127.0.0.1:8081** when the launcher reports that the Playground is ready. Use `up --port 8082` if the default port is occupied. The launcher creates the `inference-lab-local` kind cluster with its own kubeconfig and verifies a streamed response from Qwen on CPU.

- `./inference-lab status` lists the lab workloads and model artifact.
- Ctrl+C closes the local connection. Run `./inference-lab stop` to stop the cluster and preserve the catalog, model cache, and benchmark history. Run `up` to resume.
- `./inference-lab reset --yes` deletes the packaged lab cluster and its data.

The CPU release workflow validates streamed chat, benchmarking, and persistence after restart on Linux x86-64 and ARM64 before publishing a GitHub Release. vLLM and SGLang remain available as separate runtime experiments.

If you use a private build, sign in with `docker login ghcr.io -u YOUR_GITHUB_USERNAME` before running the launcher. Enter a GitHub classic personal access token with `read:packages` when Docker prompts for a password.

## Build from source

## Prerequisites

Apple Silicon Mac, Docker-compatible daemon, kind, kubectl, Go, Python 3, internet and several GB free RAM/disk. Docker must be reachable from the shell. `docker info` checks this. A kind cluster requires a Docker-compatible daemon that works with kind; Podman compatibility varies. The model and runtime image are third-party downloads; review their licenses before publishing or commercial use.

All Kubernetes commands below explicitly name `kind-inference-lab`. Never substitute an existing remote context. Inspect `kubectl config get-contexts` first. Creating kind may update your current kubectl context; the commands here do not rely on it.

## Run

From this directory:

```sh
make cluster
make install
make sample
make status
kubectl --context kind-inference-lab describe md qwen-small -n inference-lab
kubectl --context kind-inference-lab logs deployment/qwen-small -n inference-lab
```

The first model start may take several minutes to pull an image and download the GGUF file. If it fails, check Pod events with `kubectl --context kind-inference-lab describe pod -n inference-lab -l inference.local/model=qwen-small`. The sample image is intentionally unpinned for exploration; pin a tested digest for reproducible runs.

In a separate terminal, run `make port-forward`, then:

```sh
curl http://127.0.0.1:8080/v1/chat/completions -H 'Content-Type: application/json' -d '{"model":"Qwen/Qwen2.5-0.5B-Instruct-GGUF","messages":[{"role":"user","content":"Explain a Kubernetes operator in two sentences."}],"max_tokens":64}'
python3 bench/benchmark.py --requests 10 --concurrency 1 --output results/c1.json
python3 bench/benchmark.py --requests 10 --concurrency 4 --output results/c4.json
```

The benchmark warms up once and reports request throughput, streaming first-content latency, end-to-end latency, failures and output token throughput when supplied by the server. It records raw results. First-content latency is a client-side approximation of TTFT; SSE chunks are not token counts. Use more than 10 requests for meaningful percentiles and record hardware, image digest, model file hash and software versions separately. Results may contain error messages and the benchmark prompt; review before sharing.

## Learn and experiment

Follow [the learning guide](docs/learning.md). Modify `samples/qwen.yaml`, reapply it and inspect what changes. Delete the generated Deployment and observe the operator recreate it. Check operator logs with `kubectl --context kind-inference-lab logs deployment/inference-operator -n inference-lab`.

## Further work and limitations

- This is a single-controller teaching example, with no leader election, authentication, persistent model cache, metrics, admission webhook, load shedding, model-integrity verification or production hardening. Replicas download their own models; storage and network needs multiply.
- Errors during reconciliation appear in controller logs; status currently reports readiness, not detailed failure causes. CPU and memory inputs use a restricted format. Pin images, dependencies and model revision before publishing a benchmark.
- SGLang's native Apple Metal/MLX backend is a separate experiment: https://docs.sglang.io/docs/hardware-platforms/apple_metal . It runs on the Mac rather than inside this Linux kind Pod. vLLM/SGLang GPU deployments require supported hardware and are future work.
- External API providers would require network and credentials; they are not implemented.
- To remove the local lab cluster later, explicitly run `kind delete cluster --name inference-lab`; this deletes all workloads in that cluster.

## GenAI Platform

The local model catalog, admin UI and inference playground are documented in [docs/platform.md](docs/platform.md). Run `make platform-forward` and open http://localhost:8081 after installation.
