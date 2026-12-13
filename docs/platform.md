# GenAI Platform

[Explore the platform architecture and request flows](architecture/README.md).

The Go API serves the Playground and Admin. Registering a model creates a Model custom resource. For a cluster-hosted model, deploying creates a ModelDeployment resource that the operator reconciles into a Deployment and Service. For an OpenAI model, the platform sends chat requests to OpenAI using server-side credentials. Both use the same model catalog, completion endpoint, and benchmark runner. Completed benchmark reports persist in SQLite on a PVC. The platform API runs as a single replica.

From the repo root, rebuild the platform and open the UI on an existing kind cluster with the operator installed.

```sh
make platform-up
```

The default cluster name is `inference-lab`. For the launcher-created cluster, run `make platform-up PLATFORM_CLUSTER=inference-lab-local`. To reopen an installed UI without rebuilding, use `make platform-forward` with the same cluster setting. Use `PLATFORM_PORT=8082` to change the local port.

Open [Inference Lab](http://127.0.0.1:8081/) while the command is running. Press **Ctrl+C** to close the connection. To add a model, open **Admin → Register model** and enter a model ID, repository, quantization, and display name. Models already deployed in the cluster show their current status.

The local UI is served through port forwarding and its endpoints are unauthenticated. Keep it local. Model and image downloads require network access. Back up the local cluster and its artifact volume.

## OpenAI models

1. In **Admin → OpenAI settings**, enter the project API key and save. Use the same panel to replace or remove the key. Changes apply to subsequent requests.
2. In **Admin → Register model**, choose **OpenAI API**. Enter a lab model ID and display name, then enter the ID of a text model that supports Chat Completions and streaming. The lab ID is the alias used by the Playground, benchmarks, and `POST /v1/chat/completions`.

OpenAI entries become selectable when the platform has a key. A successful completion confirms that the key can access the selected model. The platform sends prompts for these entries to OpenAI. **Allow OpenAI models in the public demo** is off by default. Enable it in **OpenAI settings** to include the models in the optional public gateway under its existing prompt and rate limits.

The platform installation creates the `inference-openai` Secret. The platform service account can read and patch that named Secret. The settings API returns only whether a key is configured and whether public use is enabled.

Benchmarks request streaming usage and report input, output, and cached tokens when the model service provides them. OpenAI benchmarks use the model's default temperature. Cluster-hosted benchmarks use temperature zero. Engine-only timings are available when reported by the serving runtime.

# Serving runtime profiles

The platform publishes its built-in profiles at `GET /api/admin/runtime-profiles`.
Each version identifies an engine, a digest-pinned container image, its artifact
format, platform and default resource requests. Profiles are defined in
`internal/platform/runtime_profiles.go`; add a new profile ID when changing a profile.
When an administrator deploys a prepared model, the platform validates its
artifact format and copies the resolved profile and image into the
`ModelDeployment` resource. Changing the catalog later does not change that
deployment. To switch profiles, stop and redeploy the model. The operator's
runtime adapters in `cmd/operator/runtime.go` produce engine-specific flags,
environment and mounts; Kubernetes handles container pulls and lifecycle.

The default llama.cpp CPU profile targets Linux x86-64 and ARM64 nodes. The vLLM and SGLang CPU profiles target Linux ARM64 nodes. CPU and memory values are starting
points, not guarantees that a particular model will fit. The scheduler uses
the profile's OS and eligible architectures. The image is selected by the profile; the
legacy image field on older catalog entries is not used for new deployments.
The admin deployment status reports Kubernetes image-pull errors.

The image reference uses a registry digest. A `kind load docker-image` import
may retain only a tag, so it is not proof that the digest reference is cached.
If the node cannot reach the registry, make the exact digest available through
a registry reachable by the kind node (or import an OCI image while preserving
the registry digest). Fix proxy settings on the container daemon/node if an
image pull reports proxy DNS failures. No Docker commands run in the operator.

The SGLang ARM64 CPU profile is experimental. Its adapter uses the same prepared Hugging Face snapshot as vLLM, so the existing `qwen-0-5b-vllm` model can be deployed on either engine (one deployment at a time). Its separate `qwen-prepared` entry is the same model in GGUF for llama.cpp; the quantization differs. Apple Silicon Linux VM compatibility has not been established by the Arm server documentation.

Build the image with `make sglang-image` after ensuring the container build has network access. This builds from the source revision pinned in `Dockerfile.sglang` and loads the result into kind; it requires several GB of disk space. Then in Admin, select Deploy on the prepared snapshot model and choose the SGLang profile. The SGLang image is a locally built tag rather than a registry digest; rebuilds can differ because build dependencies are not fully pinned. Tests of the generated spec do not prove inference on your CPU.

For comparison use identical prompts and output limits, record the engine and artifact formats, and run one model at a time if the cluster lacks CPU or memory. GGUF Q4 and the Hugging Face weights have different precision and are not a controlled precision comparison.


## Source layout

| Path | Responsibility |
| --- | --- |
| `cmd/platform` | Configures Kubernetes clients and starts the platform HTTP server. |
| `internal/platform` | Owns the HTTP API, catalog, artifact and deployment lifecycle, and Kubernetes persistence. |
| `internal/benchmark` | Runs streaming workloads and computes results. |
| `internal/inference` | Defines the Kubernetes resource identities shared by the API and operator. |
| `cmd/operator` | Reconciles serving workloads and artifact Jobs. |
| `cmd/preparer` | Downloads, validates, and publishes prepared artifacts. |
| `ui/src` | Playground, benchmarks, and Admin. |

The platform image builds the UI from source. For local UI builds, run `npm ci` and `npm run build` from `ui`. The generated assets are written to `ui/dist`.

## Kubernetes catalog

Model metadata is stored in namespaced `Model` resources and hosted model files are stored on the artifact volume. View models with `kubectl --context kind-inference-lab get models -n inference-lab`. Use **Admin → Registered models → Edit metadata** to update the display name and description or to update supported hosted model fields. Playground lists ready models. Admin shows deployment readiness by serving profile and CPU and memory reservations by cluster node. Platform developers add a versioned runtime profile in `internal/platform/runtime_profiles.go` and add an operator adapter when a new engine needs one. The Admin page is read-only for profiles.

Benchmark runs are completed measurements without controller reconciliation. SQLite stores them at `/var/lib/inference-lab/benchmarks.sqlite` on the `benchmark-history` PVC. The history endpoint returns the latest 30 runs and retains older reports in the database. The expanded metrics release clears old benchmark reports once during its first startup. Back up the benchmark PVC alongside the cluster and artifact volume.
