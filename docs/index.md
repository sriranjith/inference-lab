---
title: Inference Lab
---

# Inference Lab

Learn how to serve, operate, and benchmark open-weight language models on a local Kubernetes cluster.

[GitHub repository](https://github.com/sriranjith/inference-lab)

## Run the lab

Install the prerequisites and run the lab from the repository:

```sh
make cluster
make install
make sample
make platform-up
```

Open [the local Playground](http://127.0.0.1:8081) while the port-forward is running. The starter model may take several minutes to download.

[Prerequisites and setup](https://github.com/sriranjith/inference-lab#build-from-source)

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
