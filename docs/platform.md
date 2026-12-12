# GenAI Platform

[Explore the platform architecture and request flows](architecture/README.md).

The customer UI and admin UI are served by the Go API. Registering a model creates a Model custom resource; it does not create a Pod. Deploying creates a ModelDeployment custom resource; the existing operator creates the Deployment and Service. The API obtains readiness from that resource and forwards OpenAI-compatible chat requests to the model service. Model metadata and benchmark reports persist in the Kubernetes API; the platform API is intentionally one replica.

Run on the existing local kind cluster after the operator is installed:

```sh
export KUBECONFIG=/tmp/inference-lab-kubeconfig
make platform-install
make platform-forward
```

Open http://localhost:8081 . Register a model with ID `qwen-small`, repository `Qwen/Qwen2.5-0.5B-Instruct-GGUF`, quantization `Q4_K_M`, and a display name. If the existing `qwen-small` CR is running, its status appears immediately; registering does not create or change it. For a separate experiment use a new ID, register it, and click Deploy. Check status using `kubectl --context kind-inference-lab get modeldeployments,pods -n inference-lab`.

Admin and customer endpoints have no authentication and are suitable only for the local lab. The local UI is served through port forwarding; never expose it publicly. The local cluster and its artifact volume need backups. Model and image downloads require a working network and suitable proxy configuration; model artifacts are prepared before deployment. A READY status reflects controller-reported readiness, not an inference guarantee. External providers, per-user authorization, quotas and production hardening remain future work.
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

Model metadata is stored in namespaced `Model` resources, and benchmark reports in `BenchmarkRun` resources. Model files remain on the artifact volume. View the resources with `kubectl --context kind-inference-lab get models,benchmarkruns -n inference-lab`. Use **Admin → Registered models → Edit metadata** to update the display name, description, source repository or quantization. Playground lists ready deployments and shows read-only details for the selected model. Admin shows deployment readiness by serving profile and CPU and memory reservations by cluster node. Platform developers add a versioned runtime profile in `internal/platform/runtime_profiles.go` and add an operator adapter when a new engine needs one. The Admin page is read-only for profiles.

Benchmark reports in CRs suit this learning lab, not high-volume production telemetry: Kubernetes API objects and etcd have size and scaling limits. The benchmark API exposes the latest 30 runs but does not automatically delete older runs. Back up the cluster and the artifact volume separately.
