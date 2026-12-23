# Development guide

Use the [quick start](../README.md#quick-start) to install the lab and send a prompt. The [high-level design](HLD.md) explains the component boundaries. This guide covers the source layout and checks for testing changes.

## Find the code

| Area | Paths | What to look for |
| --- | --- | --- |
| Kubernetes API | [api/v1alpha1](../api/v1alpha1), [config/crd](../config/crd) | Go types and generated CRDs for the model catalog, artifact, and desired workload |
| Operator and runtimes | [cmd/manager](../cmd/manager), [internal/controller](../internal/controller), [internal/engine](../internal/engine) | Controller setup, reconciliation, runtime profiles, and engine-specific launch settings |
| Model artifacts | [cmd/preparer](../cmd/preparer), [internal/preparer](../internal/preparer) | Download, validation, publication, and cleanup of prepared files |
| HTTP API and routing | [cmd/platform-api](../cmd/platform-api), [internal/apiserver](../internal/apiserver), [internal/platform](../internal/platform), [internal/gateway](../internal/gateway), [internal/dynamicload](../internal/dynamicload) | Catalog, admin endpoints, gateway policy, streaming, and scale-to-zero |
| Benchmarks and UI | [internal/benchmark](../internal/benchmark), [web/src](../web/src) | Streaming workloads, SQLite history, GuideLLM comparison jobs, and React screens |
| Packaging and deployment | [cmd/inference-lab](../cmd/inference-lab), [internal/lab](../internal/lab), [config](../config), [build](../build) | Local launcher, Kustomize overlays, and container images |

## Run the checks

Use Go 1.27 to match CI. Use Node.js 22 or newer for local frontend builds. CI uses Node.js 24, and the platform image builds the frontend in a Node.js 24 container.

```sh
make help
make vet
make test
make lint
make web
```

`make test` runs the Go tests with the race detector and writes coverage to `cover.out`. For a focused change, run the owning package with `go test ./internal/controller` or the relevant package path.

The Go types in [api/v1alpha1](../api/v1alpha1) and the RBAC markers in [internal/controller](../internal/controller) define the generated manifests. Regenerate these files after editing the types or markers and include the output in the same change.

```sh
make manifests generate
kubectl kustomize config/default
kubectl kustomize config/samples
kubectl kustomize config/network-policy
```

`make verify-generated` regenerates the files and checks for a Git diff under `api` and `config`. CI runs it against a clean checkout. If you are editing generated files locally, review the regenerated changes alongside the source edits.

## Reload a source-built lab

With the source-built cluster already running, rebuild and load the images before redeploying. Reopen the port-forward after the rollout if your existing session ends.

```sh
make kind-load
make deploy
make forward
```

The Makefile targets use `kind-inference-lab` by default. `KIND_CLUSTER` and `PORT` let you select a different local cluster or listening port. Set the same cluster name for each command when overriding it.

Use `make sample` for a standalone controller exercise. It applies [a ModelDeployment named qwen-small](../config/samples/inference_v1alpha1_modeldeployment.yaml). Use the [README catalog workflow](../README.md#quick-start) for a model that appears in the Playground.

## Packaged releases

The [release workflow](../.github/workflows/release.yml) builds platform images for Linux x86-64 and ARM64. It packages the launcher, kind, and kubectl for macOS and Linux. The [Linux smoke jobs](../hack/smoke-release.sh) check authenticated streaming on a fresh install and confirm that the model, gateway client, and benchmark history survive a restart. The workflow publishes archives with checksums after those jobs pass. Use the instructions for your version on [GitHub Releases](https://github.com/sriranjith/inference-lab/releases).

The packaged launcher uses a separate `inference-lab-local` cluster and a private kubeconfig. Ctrl+C closes the port-forward. `./inference-lab stop` stops the cluster node and preserves lab data. `./inference-lab reset --yes` deletes the packaged cluster and its data.

The launcher prepares and deploys `qwen-demo`, then verifies a complete chat stream using a temporary gateway client scoped to that model. It removes the client before printing the Playground URL. Create your own client key in **Admin → Secrets → Gateway clients** to send prompts from the Playground or terminal.
