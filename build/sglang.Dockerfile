# Based on SGLang's upstream docker/arm64.Dockerfile; pinned for the local lab.
FROM golang:1.27 AS certificates
FROM ubuntu:24.04
COPY --from=certificates /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
ARG SGLANG_REV=9a309d1e4d07e804dbed762ff2582f2ccf2c9a0c
RUN sed -i 's|http://ports.ubuntu.com|https://ports.ubuntu.com|g' /etc/apt/sources.list.d/ubuntu.sources && apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install --no-install-recommends -y ca-certificates git curl gcc g++ make cmake libsqlite3-dev google-perftools libtbb-dev libnuma-dev numactl && rm -rf /var/lib/apt/lists/*
RUN curl -LsSf https://astral.sh/uv/install.sh | sh && /root/.local/bin/uv venv --python 3.12 /opt/.venv
ENV PATH="/opt/.venv/bin:/root/.local/bin:${PATH}" CMAKE_BUILD_PARALLEL_LEVEL=1 SGLANG_USE_CPU_ENGINE=1
RUN printf '[[index]]\nname = "torch"\nurl = "https://download.pytorch.org/whl/cpu"\n\n[[index]]\nname = "torchvision"\nurl = "https://download.pytorch.org/whl/cpu"\n\n[[index]]\nname = "torchaudio"\nurl = "https://download.pytorch.org/whl/cpu"\n\n[[index]]\nname = "triton"\nurl = "https://download.pytorch.org/whl/cpu"\n' > /opt/.venv/uv.toml
ENV UV_CONFIG_FILE=/opt/.venv/uv.toml UV_INDEX_STRATEGY=unsafe-best-match
RUN git clone https://github.com/sgl-project/sglang.git /src/sglang && cd /src/sglang && git checkout "$SGLANG_REV" && cd python && cp pyproject_cpu.toml pyproject.toml && uv pip install . && cd sglang/kernels/aot && cp pyproject_cpu.toml pyproject.toml && uv pip install .
WORKDIR /src/sglang
ENTRYPOINT ["python", "-m", "sglang.launch_server"]
