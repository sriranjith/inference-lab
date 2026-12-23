package engine

import (
	"slices"

	v1alpha1 "inference.local/lab/api/v1alpha1"
)

// Profile is a versioned, immutable runtime release. Add a new ID when
// changing an image or its contract; deployments snapshot the profile.
type Profile struct {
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

// ToAPI converts the profile to the snapshot stored on a ModelDeployment.
func (p Profile) ToAPI() *v1alpha1.RuntimeProfile {
	return &v1alpha1.RuntimeProfile{
		ID:             p.ID,
		Version:        p.Version,
		ArtifactFormat: p.ArtifactFormat,
		OS:             p.OS,
		Architecture:   p.Architecture,
		Accelerator:    p.Accelerator,
	}
}

// Profile statuses.
const (
	ProfileAvailable    = "available"
	ProfileExperimental = "experimental"
)

var profiles = []Profile{
	{ID: "llama-cpp-cpu-v2", Name: "llama.cpp CPU", Version: "2", Runtime: v1alpha1.RuntimeLlamaCPP, Image: "ghcr.io/ggml-org/llama.cpp@sha256:1eef6a3a759a0c400eb31cd67ce1a2b881be9fb5f0e1d35368909d2f14fd3316", ArtifactFormat: v1alpha1.FormatGGUF, OS: "linux", Architecture: "amd64,arm64", Accelerator: "cpu", DefaultCPU: "1", DefaultMemory: "2Gi", Status: ProfileAvailable},
	{ID: "llama-cpp-cpu-arm64-v1", Name: "llama.cpp CPU (ARM64)", Version: "1", Runtime: v1alpha1.RuntimeLlamaCPP, Image: "ghcr.io/ggml-org/llama.cpp@sha256:1930999869c23b5a3ce8eec89358c591526dffdc5f527ce00a3107a39ca0ea01", ArtifactFormat: v1alpha1.FormatGGUF, OS: "linux", Architecture: "arm64", Accelerator: "cpu", DefaultCPU: "1", DefaultMemory: "1Gi", Status: ProfileAvailable},
	{ID: "vllm-cpu-arm64-v0-35-0", Name: "vLLM CPU (ARM64)", Version: "0.35.0", Runtime: v1alpha1.RuntimeVLLM, Image: "docker.io/vllm/vllm-openai-cpu@sha256:c3eb008c0ff31c675c057face076405c7a678fb29bb4fe27846c938b984c0511", ArtifactFormat: v1alpha1.FormatHuggingFaceSnapshot, OS: "linux", Architecture: "arm64", Accelerator: "cpu", DefaultCPU: "2", DefaultMemory: "4Gi", Status: ProfileAvailable},
	{ID: "sglang-cpu-arm64-9a309d1e", Name: "SGLang CPU (ARM64, experimental)", Version: "9a309d1e", Runtime: v1alpha1.RuntimeSGLang, Image: "inference-sglang:arm64-9a309d1e", ArtifactFormat: v1alpha1.FormatHuggingFaceSnapshot, OS: "linux", Architecture: "arm64", Accelerator: "cpu", DefaultCPU: "2", DefaultMemory: "8Gi", Status: ProfileExperimental},
}

// Profiles returns a copy of the runtime profile catalog.
func Profiles() []Profile { return slices.Clone(profiles) }

// FindProfile returns the profile with id, or the first profile for runtime
// when id is empty.
func FindProfile(id, runtime string) (Profile, bool) {
	for _, p := range profiles {
		if (id == "" && p.Runtime == runtime) || p.ID == id {
			return p, true
		}
	}
	return Profile{}, false
}

// Default images used when a hosted model is registered without one.
var defaultImages = map[string]string{
	v1alpha1.RuntimeLlamaCPP: "ghcr.io/ggml-org/llama.cpp:server",
	v1alpha1.RuntimeVLLM:     "docker.io/vllm/vllm-openai-cpu:v0.35.0-arm64",
}

// DefaultImage returns the catalog default image for a runtime.
func DefaultImage(runtime string) string { return defaultImages[runtime] }
