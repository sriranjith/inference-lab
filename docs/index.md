---
title: Inference Lab
---

# Inference Lab

Learn how to serve, operate, and benchmark open-weight language models on a local Kubernetes cluster.

[GitHub repository](https://github.com/sriranjith/inference-lab) · [Download the latest release](https://github.com/sriranjith/inference-lab/releases/latest)

## Run the lab

Start Docker with Linux containers, download the release for your operating system and CPU, and extract it. On Windows, use the Linux archive from WSL2 with Docker integration. Keep the bundled `tools` directory next to the launcher. From the extracted folder, run:

```sh
./inference-lab up
```

When the launcher reports that the Playground is ready, open [the local Playground](http://127.0.0.1:8081). The launcher starts a kind cluster and verifies that the starter model can stream a response.

[Packaged release instructions](https://github.com/sriranjith/inference-lab#run-a-packaged-release) · [Build from source](https://github.com/sriranjith/inference-lab#build-from-source)

## Architecture

- [Platform overview](architecture/overview.html)
- [Model artifact lifecycle](architecture/artifact-lifecycle.html)
- [Model deployment and readiness](architecture/model-deployment.html)
- [Chat streaming](architecture/chat-streaming.html)
- [Benchmark execution](architecture/benchmark-execution.html)

## Guides

- [Learning guide](learning.html)
- [Platform and model catalog](platform.html)
- [Model artifacts](model-artifacts.html)
- [Deployment operations](deployment-operations.html)
- [Operations and benchmarks](operations-and-benchmarks.html)
- [vLLM integration](vllm-integration.html)
