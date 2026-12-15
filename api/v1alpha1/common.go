package v1alpha1

// Runtime names accepted by ModelDeployment.spec.runtime.
const (
	RuntimeLlamaCPP = "llama-cpp"
	RuntimeVLLM     = "vllm"
	RuntimeSGLang   = "sglang"
)

// Artifact formats accepted by ModelArtifact.spec.format.
const (
	FormatGGUF                = "gguf"
	FormatHuggingFaceSnapshot = "huggingface-snapshot"
)

// ArtifactFormatFor returns the artifact format a runtime loads, or "" for
// unknown runtimes.
func ArtifactFormatFor(runtime string) string {
	switch runtime {
	case RuntimeLlamaCPP, "":
		return FormatGGUF
	case RuntimeVLLM, RuntimeSGLang:
		return FormatHuggingFaceSnapshot
	}
	return ""
}

// Well-known labels applied to objects managed by the operator.
const (
	LabelAppName = "app.kubernetes.io/name"
	LabelModel   = "inference.local/model"

	// ModelServerName is the app.kubernetes.io/name of model server Pods.
	ModelServerName = "model-server"
)
