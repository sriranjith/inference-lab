# Inference Lab diagrams

Open the HTML files in a browser. The overview links to the four detailed views, which each link back to the overview.

| Diagram | What it shows |
| --- | --- |
| [Platform overview](overview.html) | React UI, Go API, Kubernetes resources, the operator, serving workloads, and artifact storage |
| [Artifact lifecycle](artifact-lifecycle.html) | Preparation, retries, artifact publication, and cleanup |
| [Model deployment](model-deployment.html) | Runtime selection, workload reconciliation, probes, and readiness in Admin |
| [Chat streaming](chat-streaming.html) | The readiness check, the request to the model Service, and SSE chunks returning to Playground |
| [Benchmark execution](benchmark-execution.html) | Warm-up, concurrent requests to the model Service, and report persistence |

## Update a diagram

Edit its Archify JSON beside the HTML. Run Archify from the project root and substitute the path to your Archify CLI. For the overview, run:

```sh
node /path/to/archify/bin/archify.mjs finalize architecture \
  docs/architecture/overview.architecture.json docs/architecture/overview.html \
  --quality showcase
```
