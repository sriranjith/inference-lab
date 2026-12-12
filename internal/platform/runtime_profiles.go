package platform

import "net/http"

// Profiles are versioned releases. Add a new ID when changing an image or its contract.
type runtimeProfile struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Version        string `json:"version"`
	Runtime        string `json:"runtime"`
	Image          string `json:"image"`
	ArtifactFormat string `json:"artifactFormat"`
	OS             string `json:"os"`
	Architecture   string `json:"architecture"`
	Accelerator    string `json:"accelerator"`
	DefaultCPU     string `json:"defaultCPU"`
	DefaultMemory  string `json:"defaultMemory"`
	Status         string `json:"status"`
}

var runtimeProfiles = []runtimeProfile{
	{ID: "llama-cpp-cpu-v2", Name: "llama.cpp CPU", Version: "2", Runtime: "llama-cpp", Image: "ghcr.io/ggml-org/llama.cpp@sha256:1eef6a3a759a0c400eb31cd67ce1a2b881be9fb5f0e1d35368909d2f14fd3316", ArtifactFormat: "gguf", OS: "linux", Architecture: "amd64,arm64", Accelerator: "cpu", DefaultCPU: "1", DefaultMemory: "2Gi", Status: "available"},
	{ID: "llama-cpp-cpu-arm64-v1", Name: "llama.cpp CPU (ARM64)", Version: "1", Runtime: "llama-cpp", Image: "ghcr.io/ggml-org/llama.cpp@sha256:1930999869c23b5a3ce8eec89358c591526dffdc5f527ce00a3107a39ca0ea01", ArtifactFormat: "gguf", OS: "linux", Architecture: "arm64", Accelerator: "cpu", DefaultCPU: "1", DefaultMemory: "1Gi", Status: "available"},
	{ID: "vllm-cpu-arm64-v0-35-0", Name: "vLLM CPU (ARM64)", Version: "0.35.0", Runtime: "vllm", Image: "docker.io/vllm/vllm-openai-cpu@sha256:c3eb008c0ff31c675c057face076405c7a678fb29bb4fe27846c938b984c0511", ArtifactFormat: "huggingface-snapshot", OS: "linux", Architecture: "arm64", Accelerator: "cpu", DefaultCPU: "2", DefaultMemory: "4Gi", Status: "available"},
	{ID: "sglang-cpu-arm64-9a309d1e", Name: "SGLang CPU (ARM64, experimental)", Version: "9a309d1e", Runtime: "sglang", Image: "inference-sglang:arm64-9a309d1e", ArtifactFormat: "huggingface-snapshot", OS: "linux", Architecture: "arm64", Accelerator: "cpu", DefaultCPU: "2", DefaultMemory: "8Gi", Status: "experimental"},
}

func findProfile(id, runtime string) (runtimeProfile, bool) {
	for _, p := range runtimeProfiles {
		if (id == "" && p.Runtime == runtime) || p.ID == id {
			return p, true
		}
	}
	return runtimeProfile{}, false
}

func listRuntimeProfiles(w http.ResponseWriter, _ *http.Request) {
	output(w, http.StatusOK, runtimeProfiles)
}
