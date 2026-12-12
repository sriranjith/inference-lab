package main

import (
	"fmt"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// runtimeSpec isolates serving-engine flags and mounts from reconciliation.
type runtimeSpec struct {
	Args    []string
	Env     []corev1.EnvVar
	Mounts  []corev1.VolumeMount
	Volumes []corev1.Volume
}

type vllmSettings struct {
	DType                                           string
	MaxModelLen, MaxNumSeqs, KVCacheMiB, OMPThreads int64
}

type runtimeAdapter interface {
	build(name, repo, quant, artifactName, artifactPath string, settings vllmSettings) (runtimeSpec, error)
}

type llamaAdapter struct{}
type vllmAdapter struct{}
type sglangAdapter struct{}

var runtimeAdapters = map[string]runtimeAdapter{"llama-cpp": llamaAdapter{}, "vllm": vllmAdapter{}, "sglang": sglangAdapter{}}

func buildRuntimeConfigured(runtimeName, name, repo, quant, artifactName, artifactPath string, settings vllmSettings) (runtimeSpec, error) {
	adapter, ok := runtimeAdapters[runtimeName]
	if !ok {
		return runtimeSpec{}, fmt.Errorf("unsupported runtime %q", runtimeName)
	}
	return adapter.build(name, repo, quant, artifactName, artifactPath, settings)
}

func artifactMount(artifactName string) runtimeSpec {
	var spec runtimeSpec
	if artifactName != "" {
		spec.Mounts = []corev1.VolumeMount{{Name: "models", MountPath: "/models", ReadOnly: true}}
		spec.Volumes = []corev1.Volume{{Name: "models", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "model-artifacts", ReadOnly: true}}}}
	}
	return spec
}

func (llamaAdapter) build(name, repo, quant, artifactName, artifactPath string, _ vllmSettings) (runtimeSpec, error) {
	spec := artifactMount(artifactName)
	spec.Args = []string{"--host", "0.0.0.0", "--port", "8080", "-hf", repo + ":" + quant}
	if artifactName != "" {
		spec.Args = []string{"--host", "0.0.0.0", "--port", "8080", "--model", "/models/" + artifactPath, "--alias", name}
	}
	return spec, nil
}

func (vllmAdapter) build(name, repo, quant, artifactName, artifactPath string, settings vllmSettings) (runtimeSpec, error) {
	spec := artifactMount(artifactName)
	if artifactName == "" {
		return spec, fmt.Errorf("vllm requires prepared artifact")
	}
	if settings.DType == "" {
		settings.DType = "float32"
	}
	if settings.MaxModelLen == 0 {
		settings.MaxModelLen = 512
	}
	if settings.MaxNumSeqs == 0 {
		settings.MaxNumSeqs = 1
	}
	cacheBytes := "64M"
	if settings.KVCacheMiB > 0 {
		cacheBytes = strconv.FormatInt(settings.KVCacheMiB*1024*1024, 10)
	}
	if settings.OMPThreads == 0 {
		settings.OMPThreads = 1
	}
	spec.Args = []string{"/models/" + artifactPath, "--host", "0.0.0.0", "--port", "8080", "--dtype", settings.DType, "--max-model-len", strconv.FormatInt(settings.MaxModelLen, 10), "--max-num-seqs", strconv.FormatInt(settings.MaxNumSeqs, 10), "--kv-cache-memory-bytes", cacheBytes, "--enforce-eager", "--served-model-name", name}
	spec.Env = []corev1.EnvVar{{Name: "VLLM_CPU_OMP_THREADS_BIND", Value: "nobind"}, {Name: "OMP_NUM_THREADS", Value: strconv.FormatInt(settings.OMPThreads, 10)}, {Name: "HF_HUB_OFFLINE", Value: "1"}, {Name: "TRANSFORMERS_OFFLINE", Value: "1"}}
	size := resource.MustParse("512Mi")
	spec.Volumes = append(spec.Volumes, corev1.Volume{Name: "shm", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory, SizeLimit: &size}}})
	spec.Mounts = append(spec.Mounts, corev1.VolumeMount{Name: "shm", MountPath: "/dev/shm"})
	return spec, nil
}

func (sglangAdapter) build(name, repo, quant, artifactName, artifactPath string, _ vllmSettings) (runtimeSpec, error) {
	spec := artifactMount(artifactName)
	if artifactName == "" {
		return spec, fmt.Errorf("sglang requires a prepared snapshot")
	}
	size := resource.MustParse("512Mi")
	spec.Volumes = append(spec.Volumes, corev1.Volume{Name: "shm", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory, SizeLimit: &size}}})
	spec.Mounts = append(spec.Mounts, corev1.VolumeMount{Name: "shm", MountPath: "/dev/shm"})
	spec.Args = []string{"--model-path", "/models/" + artifactPath, "--served-model-name", name, "--host", "0.0.0.0", "--port", "8080", "--device", "cpu", "--dtype", "float32", "--disable-overlap-schedule", "--context-length", "512", "--max-total-tokens", "1024"}
	spec.Env = []corev1.EnvVar{{Name: "SGLANG_USE_CPU_ENGINE", Value: "1"}, {Name: "HF_HUB_OFFLINE", Value: "1"}, {Name: "TRANSFORMERS_OFFLINE", Value: "1"}, {Name: "OMP_NUM_THREADS", Value: "1"}}
	return spec, nil
}
