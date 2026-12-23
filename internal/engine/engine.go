// Package engine translates a serving runtime (llama.cpp, vLLM, SGLang) into
// the container arguments, environment and volumes of a model server Pod.
//
// Each runtime is an Engine. The operator calls Build during reconciliation;
// the platform API uses the versioned Profiles to pin runtime images.
package engine

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	v1alpha1 "inference.local/lab/api/v1alpha1"
)

// Conventions shared by every model server Pod.
const (
	// ServingPort is the HTTP port every runtime listens on.
	ServingPort = 8080
	// HealthPath is the readiness and startup probe path.
	HealthPath = "/health"
	// ContainerName is the name of the model server container.
	ContainerName = "server"

	// ArtifactsClaim is the PersistentVolumeClaim holding prepared artifacts.
	ArtifactsClaim = "model-artifacts"
	// ArtifactsMountPath is where the artifacts volume is mounted.
	ArtifactsMountPath = "/models"

	artifactsVolume = "models"
	shmVolume       = "shm"
	shmSize         = "512Mi"

	defaultProbeTimeoutSeconds = 1
)

// Params describes the model a runtime serves.
type Params struct {
	// Name is the model name exposed by the OpenAI-compatible API.
	Name string
	// Repository and Quantization identify the upstream model; llama.cpp can
	// download it directly when no artifact is referenced.
	Repository   string
	Quantization string
	// ArtifactName references a ModelArtifact; ArtifactPath is its prepared
	// path relative to ArtifactsMountPath.
	ArtifactName string
	ArtifactPath string
	// VLLM tunes the vLLM engine; zero values select defaults.
	VLLM v1alpha1.VLLMSettings
}

func (p Params) hasArtifact() bool { return p.ArtifactName != "" }

func (p Params) modelPath() string { return ArtifactsMountPath + "/" + p.ArtifactPath }

// Spec is the runtime-specific part of a model server Pod.
type Spec struct {
	Args    []string
	Env     []corev1.EnvVar
	Mounts  []corev1.VolumeMount
	Volumes []corev1.Volume
	// ProbeTimeoutSeconds is the HTTP probe timeout suited to the runtime.
	ProbeTimeoutSeconds int32
}

// Engine builds the Pod configuration for one serving runtime.
type Engine interface {
	Build(Params) (Spec, error)
}

var engines = map[string]Engine{
	v1alpha1.RuntimeLlamaCPP: llamaCPP{},
	v1alpha1.RuntimeVLLM:     vllm{},
	v1alpha1.RuntimeSGLang:   sglang{},
}

// Supported reports whether a runtime has an Engine.
func Supported(runtime string) bool {
	_, ok := engines[runtime]
	return ok
}

// Build returns the Pod configuration for runtime.
func Build(runtime string, p Params) (Spec, error) {
	e, ok := engines[runtime]
	if !ok {
		return Spec{}, fmt.Errorf("unsupported runtime %q", runtime)
	}
	return e.Build(p)
}

// base mounts the read-only artifacts volume when an artifact is referenced.
func base(p Params) Spec {
	spec := Spec{ProbeTimeoutSeconds: defaultProbeTimeoutSeconds}
	if p.hasArtifact() {
		spec.Mounts = []corev1.VolumeMount{{Name: artifactsVolume, MountPath: ArtifactsMountPath, ReadOnly: true}}
		spec.Volumes = []corev1.Volume{{
			Name: artifactsVolume,
			VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: ArtifactsClaim, ReadOnly: true,
			}},
		}}
	}
	return spec
}

// withSharedMemory adds a memory-backed /dev/shm, required by PyTorch runtimes.
func (s *Spec) withSharedMemory() {
	size := resource.MustParse(shmSize)
	s.Volumes = append(s.Volumes, corev1.Volume{
		Name:         shmVolume,
		VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory, SizeLimit: &size}},
	})
	s.Mounts = append(s.Mounts, corev1.VolumeMount{Name: shmVolume, MountPath: "/dev/shm"})
}

func env(pairs ...string) []corev1.EnvVar {
	out := make([]corev1.EnvVar, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, corev1.EnvVar{Name: pairs[i], Value: pairs[i+1]})
	}
	return out
}
