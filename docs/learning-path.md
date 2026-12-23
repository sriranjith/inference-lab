# Inference Lab learning path

Serve a model, watch Kubernetes recover its workload, and measure what happens when requests overlap. Start with the first two exercises for a tour of the system, then choose the experiments that interest you. The [high-level design](HLD.md) explains how the components fit together.

## Before you start

Follow the [quick start](../README.md#quick-start) to start the lab from source, deploy the `qwen-demo` catalog model, and create a gateway client key. Wait until **Admin → Models** marks the deployment **Ready**. Keep the port-forward running during the exercises.

These commands use the source cluster context `kind-inference-lab` and namespace `inference-lab`. Run them only in your disposable local lab. If you chose a different model ID, adjust `lab_model` in the examples. Use nonsensitive prompts because the lab can retain benchmark inputs in saved reports.

## Stage 1: Trace the end-to-end serving path

1. Open **Playground**, select `qwen-demo`, and enter its gateway client key.
2. Run a short prompt such as “Explain a Kubernetes Service in one sentence.” Watch the answer stream into the response panel.
3. Find the resources behind the response.

```sh
lab_model=qwen-demo
kubectl --context kind-inference-lab -n inference-lab get models,modelartifacts,modeldeployments
kubectl --context kind-inference-lab -n inference-lab get \
  "deployment/$lab_model" "service/$lab_model"
kubectl --context kind-inference-lab -n inference-lab get pods
```

The client sends a request to the gateway. The gateway checks the key and forwards the request to the model Service. The runtime in the serving Pod generates the answer, and the gateway streams the response back.

**Look for** the same model ID on the catalog entry, `ModelDeployment`, Deployment, and Service. Each object has a different job even though its name matches.

## Stage 2: Learn Kubernetes desired state and reconciliation

Read the custom resource to see what the platform requested and what the operator observed.

```sh
lab_model=qwen-demo
kubectl --context kind-inference-lab -n inference-lab get modeldeployment "$lab_model" -o yaml
kubectl --context kind-inference-lab -n inference-lab get deployments \
  --field-selector "metadata.name=$lab_model" --watch
```

With the watch running in one terminal, delete the generated Deployment from another. This briefly interrupts the demo model.

```sh
lab_model=qwen-demo
kubectl --context kind-inference-lab -n inference-lab delete deployment "$lab_model" --wait=false
```

**Look for** a new Deployment with the same name. The `ModelDeployment` still declares a running model, so the operator recreates its child. The new Pod needs time to load the model and pass readiness checks. Send the same prompt again once **Admin → Models** reports **Ready**.

If the workload stalls, start with the custom resource’s `Ready` condition, then check Pod events and runtime logs.

```sh
lab_model=qwen-demo
kubectl --context kind-inference-lab -n inference-lab describe modeldeployment "$lab_model"
kubectl --context kind-inference-lab -n inference-lab get events --sort-by=.metadata.creationTimestamp
kubectl --context kind-inference-lab -n inference-lab logs "deployment/$lab_model"
```

## Stage 3: Inspect the artifact and try a second runtime

1. Inspect the prepared demo artifact. Record its resolved revision, format, size, and hash.
2. In **Admin → Models**, select **Stop** on the demo. Watch the serving workload disappear while the prepared artifact stays ready.
3. Select **Deploy** again with the same profile and wait for readiness. The runtime loads the prepared files from disk.

```sh
lab_model=qwen-demo
kubectl --context kind-inference-lab -n inference-lab get modelartifact "$lab_model" -o yaml
kubectl --context kind-inference-lab -n inference-lab get jobs,pvc
```

For a runtime experiment on a compatible Linux ARM64 kind node, register `Qwen/Qwen2.5-0.5B-Instruct` under a new ID such as `qwen-snapshot`. Choose **Hugging Face snapshot** and keep the `FP32` catalog setting. Select **Prepare**, wait for the artifact to show **Ready**, then select **Deploy** and choose a profile. If you use another model, choose a revision with top-level Safetensors weights, `config.json`, and tokenizer files.

| CPU runtime profile | Artifact | Node architecture | Default memory request |
| --- | --- | --- | --- |
| `llama-cpp-cpu-v2` | GGUF | `amd64`, `arm64` | `2Gi` |
| `vllm-cpu-arm64-v0-35-0` | Hugging Face snapshot | `arm64` | `4Gi` |
| `sglang-cpu-arm64-9a309d1e` | Hugging Face snapshot | `arm64` | `8Gi` |

The experimental SGLang profile uses a local image. Run `make sglang-image` from the repo after creating the source cluster to build and load it. Check the kind node’s allocatable resources before deploying either snapshot profile. For a comparison, stop the first server and deploy the same compatible snapshot under the second profile. Add the new model ID to your gateway client’s allowed models before using it in the Playground.

**Look for** which settings live on the artifact and which live on the deployment. The [runtime profile catalog](../internal/engine/profiles.go) lists the image, architecture, format, and defaults for each profile.

## Stage 4: Measure the effect of concurrency

1. Open **Benchmarks → Run benchmark** and choose a ready model. Select **Through gateway** and supply its key, or choose **Direct to runtime** for a model with dynamic loading disabled.
2. Send an unmeasured prompt to warm up the model. Run two workloads of 20 requests at concurrency 1 and 2. Use the same prompt, output token cap, model, runtime settings, and measurement path. For gateway runs, choose a client with sufficient request and estimated-token limits and a concurrency limit of at least 2.
3. In **Run history**, compare p50 and p95 time to first content, end-to-end latency, output throughput when available, and the number of successful requests. Repeat the runs to see which differences hold.

The UI labels first-content latency **TTFT**. It measures arrival of the first visible response content, and a streaming chunk can contain several tokens. Small runs are useful for seeing trends. Record how many samples succeeded before interpreting tail latency.

**Try next** comparing the same workload across vLLM and SGLang. Record the model revision and hash, runtime profile and image, precision, node resources, warm-up, concurrency, and measurement path. **Benchmarks → Compare models** can also use GuideLLM to benchmark multiple ready cluster-hosted deployments sequentially.

## Stage 5: Compare gateway routing policies

1. Deploy two small, compatible backends under different catalog IDs if your cluster has room for both. Wait until both are ready.
2. Open **Admin → Gateway**, expand **Create or edit route**, and add both targets to a route. Start with **Round robin**.
3. Open **Admin → Secrets → Gateway clients** and allow the route ID for your client. In **Playground**, choose the routing group and send several prompts. Check **Routing decisions** in Admin for selection counts.
4. Switch to **Priority order** and repeat. Watch the gateway favor the first ready target. Compare each run within its own configuration because gateway changes reset the counters.

**Try next** with two vLLM backends. **Shortest runtime queue (vLLM)** looks at waiting requests before running requests. If any ready target’s queue metrics are unavailable, the gateway falls back to its local least-active policy.

## Stage 6: Observe a cold start

1. With a ready vLLM or SGLang model, send a warm request through the gateway. Confirm that the gateway client allows this model ID.
2. In **Admin → Models**, expand **Dynamic loading**, set the idle timeout to 60 seconds, and enable it. Wait for the idle check to run and the model to show **Unloaded**.
3. Confirm that the model files remain ready while the Deployment has zero replicas.

```sh
snapshot_model=qwen-snapshot
kubectl --context kind-inference-lab -n inference-lab get \
  "modelartifact/$snapshot_model" "deployment/$snapshot_model"
```

4. Send the same prompt through the Playground. Observe the replicas return and compare the wait with the warm request. On a slow machine the cold start can exceed the gateway timeout, so also check the Pod and deployment status.

**Look for** the first request’s extra wait while the Pod starts and the runtime loads weights from the retained artifact. Use **Disable and load model** to keep the workload running after the exercise.

## Extend the lab

Read the [deployment reconciler](../internal/controller/modeldeployment_controller.go) alongside the [runtime adapters](../internal/engine/runtimes.go). Pick one setting, such as vLLM’s maximum context length, and trace it from the deployment form to the container arguments. For a small code exercise, change a runtime setting, run its tests, and document what you observed in the benchmarks.
