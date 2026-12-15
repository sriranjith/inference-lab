# Inference Lab

Run open-weight language models on local Kubernetes, explore the inference stack, and benchmark serving behavior. The lab includes a Go operator, model catalog, inference gateway, admin UI, and model comparison tools. It is an educational prototype, not a production platform.

## Quick start

Prerequisites: Docker with Buildx, kind, kubectl, make, Go 1.27, Node.js 22+, and internet access. Allow at least 2 CPUs, 4 GiB RAM, and 12 GiB free disk; larger models need more.

```sh
make up
```

`make up` creates the `inference-lab` kind cluster, builds and loads the images, deploys the operator and platform, and keeps a port-forward open. Visit [http://127.0.0.1:8081](http://127.0.0.1:8081). The first model start may take several minutes to download its image and weights.

All targets use the `kind-inference-lab` context. Creating the cluster may change your current kubectl context. Model Pods run on Linux CPU and do not use a Mac's Metal GPU.

Released launcher bundles (`inference-lab up`) run the same manifests on a separate `inference-lab-local` cluster without a source checkout.

## Repository layout

The layout follows [Kubebuilder](https://book.kubebuilder.io) conventions.

| Path | Contents |
| --- | --- |
| `api/v1alpha1` | `Model`, `ModelArtifact` and `ModelDeployment` types. Their kubebuilder markers define the CRD schemas. |
| `cmd/manager` | The operator binary: controller manager with health probes, metrics and leader election. |
| `cmd/platform-api` | The platform API binary: HTTP API, OpenAI-compatible inference, gateway and UI. |
| `cmd/preparer` | Artifact preparation Job binary. |
| `cmd/inference-lab` | The local launcher CLI. |
| `internal/controller` | ModelDeployment and ModelArtifact reconcilers. |
| `internal/engine` | Runtime adapters (llama.cpp, vLLM, SGLang) and pinned runtime profiles. |
| `internal/apiserver` | HTTP handlers, routing, public-access middleware. |
| `internal/platform` | Domain layer: catalog, status mapping, provider settings, upstream requests. |
| `internal/gateway` | Authenticated gateway, routing policies and its admin API. |
| `internal/dynamicload` | Scale-to-zero leases and the idle suspender. |
| `internal/benchmark` | Streaming benchmark runner, SQLite history and GuideLLM arguments. |
| `internal/preparer` | Hugging Face resolution, download, validation and publication. |
| `internal/lab` | Launcher implementation: kind cluster, install, playground. |
| `config/` | Kustomize tree: `crd/bases` and `rbac/role.yaml` are generated; `default` is the full install. |
| `build/` | Dockerfiles for each image. |
| `web/` | React UI (`src/features/*`, shared `components`, `hooks` and `api` client). |

## Development

```sh
make help              # list targets
make test              # unit tests with -race
make lint              # golangci-lint
make manifests generate  # after changing api/ or RBAC markers
make deploy            # rebuild install manifest and roll out to kind
make web               # build the UI into web/dist
```

The API types are the source of truth for the CRDs. After editing `api/v1alpha1` or `+kubebuilder:rbac` markers in `internal/controller`, run `make manifests generate` and commit the results; CI runs `make verify-generated`.

Run the operator out of cluster against the current context with `make install run`.

## Using the API

Send a request through the port-forward to a deployed model:

```sh
curl http://127.0.0.1:8081/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"qwen-demo","messages":[{"role":"user","content":"Explain a Kubernetes operator in two sentences."}],"max_tokens":64}'
```

Inspect resources with `make status`, or `kubectl --context kind-inference-lab -n inference-lab describe md <name>`. Apply the sample ModelDeployment with `make sample`.

To restrict model server ingress to the platform API and GuideLLM Jobs, run `make network-policy` (requires a CNI that enforces NetworkPolicy).

To remove the lab run `make undeploy`; to delete the cluster run `kind delete cluster --name inference-lab`.

## Learn

- [HLD](docs/HLD.md): components, model lifecycle, inference gateway, routing, dynamic loading, benchmarks, and system limits.
- [Learning path](docs/learning-path.md): hands-on exercises from Kubernetes reconciliation through inference performance and runtime extensions.
