package engine

import (
	"errors"
	"strconv"
	"strings"
)

var listenArgs = []string{"--host", "0.0.0.0", "--port", strconv.Itoa(ServingPort)}

// llamaCPP serves GGUF files. Without an artifact it downloads the model
// from Hugging Face at startup (legacy behaviour kept for the sample).
type llamaCPP struct{}

func (llamaCPP) Build(p Params) (Spec, error) {
	spec := base(p)
	if p.hasArtifact() {
		spec.Args = append(append([]string{}, listenArgs...), "--model", p.modelPath(), "--alias", p.Name)
	} else {
		spec.Args = append(append([]string{}, listenArgs...), "-hf", p.Repository+":"+p.Quantization)
	}
	return spec, nil
}

// vLLM CPU defaults sized for a laptop-scale kind cluster.
const (
	vllmDefaultDType       = "float32"
	vllmDefaultMaxModelLen = 512
	vllmDefaultMaxNumSeqs  = 1
	vllmDefaultKVCache     = "64M"
	vllmDefaultOMPThreads  = 1
)

type vllm struct{}

func (vllm) Build(p Params) (Spec, error) {
	spec := base(p)
	if !p.hasArtifact() {
		return spec, errors.New("vllm requires prepared artifact")
	}
	s := p.VLLM
	if s.DType == "" {
		s.DType = vllmDefaultDType
	}
	if s.MaxModelLen == 0 {
		s.MaxModelLen = vllmDefaultMaxModelLen
	}
	if s.MaxNumSeqs == 0 {
		s.MaxNumSeqs = vllmDefaultMaxNumSeqs
	}
	if s.OMPThreads == 0 {
		s.OMPThreads = vllmDefaultOMPThreads
	}
	cacheBytes := vllmDefaultKVCache
	if s.KVCacheMiB > 0 {
		cacheBytes = strconv.FormatInt(s.KVCacheMiB*1024*1024, 10)
	}
	spec.Args = append([]string{p.modelPath()}, listenArgs...)
	spec.Args = append(spec.Args,
		"--dtype", s.DType,
		"--max-model-len", strconv.FormatInt(s.MaxModelLen, 10),
		"--max-num-seqs", strconv.FormatInt(s.MaxNumSeqs, 10),
		"--kv-cache-memory-bytes", cacheBytes,
		"--enforce-eager",
		"--served-model-name", p.Name,
	)
	// Qwen2.5's bundled chat template uses the Hermes tool-call format.
	if strings.HasPrefix(p.Repository, "Qwen/Qwen2.5-") {
		spec.Args = append(spec.Args, "--enable-auto-tool-choice", "--tool-call-parser", "hermes")
	}
	spec.Env = env(
		"VLLM_CPU_OMP_THREADS_BIND", "nobind",
		"OMP_NUM_THREADS", strconv.FormatInt(s.OMPThreads, 10),
		"HF_HUB_OFFLINE", "1",
		"TRANSFORMERS_OFFLINE", "1",
	)
	spec.withSharedMemory()
	return spec, nil
}

// sglangProbeTimeoutSeconds covers SGLang's health check, which waits for a
// scheduler response and polls once per second.
const sglangProbeTimeoutSeconds = 5

type sglang struct{}

func (sglang) Build(p Params) (Spec, error) {
	spec := base(p)
	if !p.hasArtifact() {
		return spec, errors.New("sglang requires a prepared snapshot")
	}
	spec.withSharedMemory()
	spec.Args = append([]string{"--model-path", p.modelPath(), "--served-model-name", p.Name}, listenArgs...)
	spec.Args = append(spec.Args,
		"--device", "cpu",
		"--dtype", "float32",
		"--disable-overlap-schedule",
		"--context-length", "512",
		"--max-total-tokens", "1024",
	)
	if strings.HasPrefix(p.Repository, "Qwen/Qwen2.5-") {
		spec.Args = append(spec.Args, "--tool-call-parser", "qwen")
	}
	spec.Env = env(
		"SGLANG_USE_CPU_ENGINE", "1",
		"HF_HUB_OFFLINE", "1",
		"TRANSFORMERS_OFFLINE", "1",
		"OMP_NUM_THREADS", "1",
	)
	spec.ProbeTimeoutSeconds = sglangProbeTimeoutSeconds
	return spec, nil
}
