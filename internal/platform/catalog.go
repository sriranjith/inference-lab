package platform

import (
	"context"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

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
	OpenAIModel  string `json:"openAIModel,omitempty"`
}

var modelID = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
var openAIModelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

func (s *server) get(ctx context.Context, id string) (model, error) {
	obj, err := s.models.Get(ctx, id, metav1.GetOptions{})
	if err != nil {
		return model{}, err
	}
	return modelFromResource(obj), nil
}

type catalogEntry struct {
	Model              model          `json:"model"`
	Status             string         `json:"status"`
	DeploymentMessage  string         `json:"deploymentMessage"`
	DeploymentSpec     map[string]any `json:"deploymentSpec"`
	DynamicLoading     bool           `json:"dynamicLoading"`
	DynamicIdleSeconds int            `json:"dynamicIdleSeconds,omitempty"`
	ArtifactStatus     string         `json:"artifactStatus"`
	Artifact           map[string]any `json:"artifact"`
	ArtifactSpec       map[string]any `json:"artifactSpec"`
}

func (s *server) catalog(w http.ResponseWriter, r *http.Request) {
	models, err := s.models.List(r.Context(), metav1.ListOptions{})
	if err != nil {
		fail(w, 500, "catalog unavailable")
		return
	}
	sort.Slice(models.Items, func(i, j int) bool { return models.Items[i].GetName() < models.Items[j].GetName() })
	entries := make([]catalogEntry, 0, len(models.Items))
	readConfig := sync.OnceValues(func() (openAIConfig, error) { return s.readOpenAIConfig(r.Context()) })
	for i := range models.Items {
		m := modelFromResource(&models.Items[i])
		var cfg openAIConfig
		if m.OpenAIModel != "" {
			var err error
			cfg, err = readConfig()
			if err != nil {
				entries = append(entries, catalogEntry{Model: m, Status: "UNKNOWN"})
				continue
			}
		}
		status, deployment, _ := s.modelStatus(r.Context(), m, cfg)
		entry := catalogEntry{Model: m, Status: status}
		if deployment != nil {
			entry.DynamicLoading = dynamicEnabled(deployment)
			entry.DynamicIdleSeconds, _ = strconv.Atoi(deployment.GetAnnotations()[dynamicIdle])
			entry.DeploymentMessage, _ = readyCondition(deployment)["message"].(string)
			entry.DeploymentSpec, _, _ = unstructured.NestedMap(deployment.Object, "spec")
		}
		if m.OpenAIModel == "" {
			entry.ArtifactStatus, entry.Artifact, entry.ArtifactSpec = s.catalogArtifact(r.Context(), m.ID)
		}
		entries = append(entries, entry)
	}
	output(w, 200, entries)
}

func (s *server) readyCatalog(w http.ResponseWriter, r *http.Request) {
	models, err := s.models.List(r.Context(), metav1.ListOptions{})
	if err != nil {
		fail(w, 503, "catalog unavailable")
		return
	}
	sort.Slice(models.Items, func(i, j int) bool { return models.Items[i].GetName() < models.Items[j].GetName() })
	type readyModel struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Repository   string `json:"repository"`
		Quantization string `json:"quantization"`
		Description  string `json:"description"`
	}
	type entry struct {
		Model  readyModel `json:"model"`
		Status string     `json:"status"`
	}
	entries := make([]entry, 0, len(models.Items))
	readConfig := sync.OnceValues(func() (openAIConfig, error) { return s.readOpenAIConfig(r.Context()) })
	for i := range models.Items {
		m := modelFromResource(&models.Items[i])
		var cfg openAIConfig
		if m.OpenAIModel != "" {
			var err error
			cfg, err = readConfig()
			if err != nil || !cfg.visible(r) {
				continue
			}
		}
		status, _, err := s.modelStatus(r.Context(), m, cfg)
		if err != nil {
			fail(w, 503, "catalog unavailable")
			return
		}
		if status == "READY" {
			entries = append(entries, entry{readyModel{m.ID, m.Name, m.Repository, m.Quantization, m.Description}, status})
		}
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
	if len(m.ID) > 50 || !modelID.MatchString(m.ID) || strings.TrimSpace(m.Name) == "" {
		fail(w, 400, "valid ID and name are required")
		return
	}
	if m.OpenAIModel != "" {
		if !openAIModelID.MatchString(m.OpenAIModel) || m.Repository != "" || m.Quantization != "" || m.Runtime != "" || m.Image != "" {
			fail(w, 400, "provide a valid OpenAI model ID without hosted model fields")
			return
		}
	} else if !validateHostedRegistration(w, &m) {
		return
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

func validateHostedRegistration(w http.ResponseWriter, m *model) bool {
	if !artifactRepo.MatchString(m.Repository) || strings.TrimSpace(m.Quantization) == "" {
		fail(w, 400, "valid repository and quantization are required")
		return false
	}
	if m.Runtime == "" {
		m.Runtime = "llama-cpp"
	}
	if m.Runtime != "llama-cpp" && m.Runtime != "vllm" {
		fail(w, 400, "unsupported runtime")
		return false
	}
	if m.Runtime == "vllm" && m.Quantization != "FP32" {
		fail(w, 400, "vLLM CPU currently supports only the FP32 platform configuration")
		return false
	}
	if m.Image == "" {
		if m.Runtime == "vllm" {
			m.Image = "docker.io/vllm/vllm-openai-cpu:v0.35.0-arm64"
		} else {
			m.Image = "ghcr.io/ggml-org/llama.cpp:server"
		}
	}
	return true
}
