package platform

import (
	"context"
	"net/http"
	"regexp"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type model struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Repository   string `json:"repository"`
	Quantization string `json:"quantization"`
	Image        string `json:"image"`
	Runtime      string `json:"runtime"`
	Description  string `json:"description"`
}

var modelID = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

func (s *server) get(ctx context.Context, id string) (model, error) {
	obj, err := s.models.Get(ctx, id, metav1.GetOptions{})
	if err != nil {
		return model{}, err
	}
	return modelFromResource(obj), nil
}

type catalogEntry struct {
	Model             model          `json:"model"`
	Status            string         `json:"status"`
	DeploymentMessage string         `json:"deploymentMessage"`
	DeploymentSpec    map[string]any `json:"deploymentSpec"`
	ArtifactStatus    string         `json:"artifactStatus"`
	Artifact          map[string]any `json:"artifact"`
	ArtifactSpec      map[string]any `json:"artifactSpec"`
}

func (s *server) catalog(w http.ResponseWriter, r *http.Request) {
	models, err := s.models.List(r.Context(), metav1.ListOptions{})
	if err != nil {
		fail(w, 500, "catalog unavailable")
		return
	}
	sort.Slice(models.Items, func(i, j int) bool { return models.Items[i].GetName() < models.Items[j].GetName() })
	entries := make([]catalogEntry, 0, len(models.Items))
	for i := range models.Items {
		m := modelFromResource(&models.Items[i])
		status, deployment, _ := s.status(r.Context(), m.ID)
		entry := catalogEntry{Model: m, Status: status}
		if deployment != nil {
			entry.DeploymentMessage, _ = readyCondition(deployment)["message"].(string)
			entry.DeploymentSpec, _, _ = unstructured.NestedMap(deployment.Object, "spec")
		}
		entry.ArtifactStatus, entry.Artifact, entry.ArtifactSpec = s.catalogArtifact(r.Context(), m.ID)
		entries = append(entries, entry)
	}
	output(w, 200, entries)
}

func (s *server) catalogArtifact(ctx context.Context, id string) (string, map[string]any, map[string]any) {
	if s.artifacts == nil {
		return "REGISTERED", nil, nil
	}
	artifact, err := s.artifacts.Get(ctx, id, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "REGISTERED", nil, nil
	}
	if err != nil {
		return "UNKNOWN", nil, nil
	}
	status, _, _ := unstructured.NestedMap(artifact.Object, "status")
	spec, _, _ := unstructured.NestedMap(artifact.Object, "spec")
	phase, _, _ := unstructured.NestedString(artifact.Object, "status", "phase")
	if artifact.GetDeletionTimestamp() != nil {
		phase = "DELETING"
	} else if phase == "" {
		phase = "PREPARING"
	}
	return phase, status, spec
}

func (s *server) register(w http.ResponseWriter, r *http.Request) {
	var m model
	if !decode(w, r, &m) {
		return
	}
	if len(m.ID) > 50 || !modelID.MatchString(m.ID) || strings.TrimSpace(m.Name) == "" || strings.TrimSpace(m.Repository) == "" || strings.TrimSpace(m.Quantization) == "" {
		fail(w, 400, "valid ID, name, repository and quantization are required")
		return
	}
	if m.Runtime == "" {
		m.Runtime = "llama-cpp"
	}
	if m.Runtime != "llama-cpp" && m.Runtime != "vllm" {
		fail(w, 400, "unsupported runtime")
		return
	}
	if m.Runtime == "vllm" && m.Quantization != "FP32" {
		fail(w, 400, "vLLM CPU currently supports only the FP32 platform configuration")
		return
	}
	if m.Image == "" {
		if m.Runtime == "vllm" {
			m.Image = "docker.io/vllm/vllm-openai-cpu:v0.35.0-arm64"
		} else {
			m.Image = "ghcr.io/ggml-org/llama.cpp:server"
		}
	}
	_, err := s.models.Create(r.Context(), modelResource(m, s.namespace), metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		fail(w, 409, "model ID already exists")
		return
	}
	if err != nil {
		fail(w, 500, "could not save model")
		return
	}
	output(w, 201, m)
}
