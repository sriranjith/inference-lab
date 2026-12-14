# Inference Lab

Run open-weight language models on local Kubernetes, explore the inference stack, and benchmark serving behavior. The lab includes a Go operator, model catalog, inference gateway, admin UI, and model comparison tools. It is an educational prototype, not a production platform.

## Quick start

Prerequisites: Docker with Buildx, kind, kubectl, make, and internet access. Allow at least 2 CPUs, 4 GiB RAM, and 12 GiB free disk; more resources may be needed for larger models.

```sh
make cluster
make install
make sample
make status
make platform-up
```

`make platform-up` builds and installs the platform, then keeps a local port-forward open. Visit [http://127.0.0.1:8081](http://127.0.0.1:8081). The first model start may take several minutes to download its image and weights.

All commands target the `kind-inference-lab` cluster. Check `kubectl config get-contexts` before setup; creating the cluster may change your current context. The sample uses Linux CPU and does not expose a Mac's Metal GPU.

## Learn

- [HLD](docs/HLD.md): components, model lifecycle, inference gateway, routing, dynamic loading, benchmarks, and system limits.
- [Learning path](docs/learning-path.md): hands-on exercises from Kubernetes reconciliation through inference performance and runtime extensions.

## Useful commands

In a second terminal, run `make port-forward`, then send a request to the sample model:

```sh
curl http://127.0.0.1:8080/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"Qwen/Qwen2.5-0.5B-Instruct-GGUF","messages":[{"role":"user","content":"Explain a Kubernetes operator in two sentences."}],"max_tokens":64}'
```

Inspect the sample deployment:

```sh
kubectl --context kind-inference-lab describe md qwen-small -n inference-lab
kubectl --context kind-inference-lab logs deployment/qwen-small -n inference-lab
```

To stop the lab, press **Ctrl+C** in the port-forward terminal. To delete the cluster and all its workloads, run `kind delete cluster --name inference-lab`.
