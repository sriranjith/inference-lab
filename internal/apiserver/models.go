package apiserver

import (
	"net/http"
	"strings"
	"sync"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/dynamicload"
	"inference.local/lab/internal/engine"
	"inference.local/lab/internal/httpx"
	"inference.local/lab/internal/platform"
	"inference.local/lab/internal/validation"
)

// catalogEntry is one model in the admin catalog.
type catalogEntry struct {
	Model              platform.Model `json:"model"`
	Status             string         `json:"status"`
	DeploymentMessage  string         `json:"deploymentMessage"`
	DeploymentSpec     map[string]any `json:"deploymentSpec"`
	DynamicLoading     bool           `json:"dynamicLoading"`
	DynamicIdleSeconds int            `json:"dynamicIdleSeconds,omitempty"`
	ArtifactStatus     string         `json:"artifactStatus"`
	Artifact           map[string]any `json:"artifact"`
	ArtifactSpec       map[string]any `json:"artifactSpec"`
}

// readyEntry is one model in the public ready catalog; it omits runtime,
// image and provider details.
type readyEntry struct {
	Model  readyModel `json:"model"`
	Status string     `json:"status"`
}

type readyModel struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Repository   string `json:"repository"`
	Quantization string `json:"quantization"`
	Description  string `json:"description"`
}

// lazyOpenAIConfig reads the provider settings at most once per request.
func (s *Server) lazyOpenAIConfig(r *http.Request) func() (platform.OpenAIConfig, error) {
	return sync.OnceValues(func() (platform.OpenAIConfig, error) { return s.svc.OpenAIConfig(r.Context()) })
}

func (s *Server) catalog(w http.ResponseWriter, r *http.Request) {
	models, err := s.svc.ListModels(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "catalog unavailable")
		return
	}
	openAI := s.lazyOpenAIConfig(r)
	entries := make([]catalogEntry, 0, len(models))
	for _, m := range models {
		var cfg platform.OpenAIConfig
		if m.IsExternal() {
			if cfg, err = openAI(); err != nil {
				entries = append(entries, catalogEntry{Model: m, Status: platform.StatusUnknown})
				continue
			}
		}
		status, md, _ := s.svc.ModelStatus(r.Context(), m, cfg)
		entry := catalogEntry{Model: m, Status: status}
		if md != nil {
			entry.DynamicLoading = dynamicload.Enabled(md)
			entry.DynamicIdleSeconds = dynamicload.IdleSeconds(md)
			entry.DeploymentMessage = platform.ReadyMessage(md)
			entry.DeploymentSpec = platform.ToMap(&md.Spec)
		}
		if !m.IsExternal() {
			a := s.svc.ArtifactSummary(r.Context(), m.ID)
			entry.ArtifactStatus, entry.Artifact, entry.ArtifactSpec = a.Phase, a.Status, a.Spec
		}
		entries = append(entries, entry)
	}
	httpx.JSON(w, http.StatusOK, entries)
}

func (s *Server) readyCatalog(w http.ResponseWriter, r *http.Request) {
	models, err := s.svc.ListModels(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "catalog unavailable")
		return
	}
	openAI := s.lazyOpenAIConfig(r)
	entries := make([]readyEntry, 0, len(models))
	for _, m := range models {
		var cfg platform.OpenAIConfig
		if m.IsExternal() {
			if cfg, err = openAI(); err != nil || !cfg.Visible(r.Context()) {
				continue
			}
		}
		status, _, err := s.svc.ModelStatus(r.Context(), m, cfg)
		if err != nil {
			httpx.Error(w, http.StatusServiceUnavailable, "catalog unavailable")
			return
		}
		if status == platform.StatusReady {
			entries = append(entries, readyEntry{readyModel{m.ID, m.Name, m.Repository, m.Quantization, m.Description}, status})
		}
	}
	httpx.JSON(w, http.StatusOK, entries)
}

// listOpenAIModels implements GET /v1/models.
func (s *Server) listOpenAIModels(w http.ResponseWriter, r *http.Request) {
	models, err := s.svc.ListModels(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "catalog unavailable")
		return
	}
	data := make([]map[string]string, 0, len(models))
	for _, m := range models {
		data = append(data, map[string]string{"id": m.ID, "object": "model", "owned_by": "local"})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

func (s *Server) registerModel(w http.ResponseWriter, r *http.Request) {
	var m platform.Model
	if !httpx.Decode(w, r, &m) {
		return
	}
	if !validation.IsModelID(m.ID) || strings.TrimSpace(m.Name) == "" {
		httpx.Error(w, http.StatusBadRequest, "valid ID and name are required")
		return
	}
	if m.IsExternal() {
		if !validation.IsOpenAIModelID(m.OpenAIModel) || m.Repository != "" || m.Quantization != "" || m.Runtime != "" || m.Image != "" {
			httpx.Error(w, http.StatusBadRequest, "provide a valid OpenAI model ID without hosted model fields")
			return
		}
	} else {
		if m.Runtime == "" {
			m.Runtime = v1alpha1.RuntimeLlamaCPP
		}
		if msg := validateHostedModel(m, false); msg != "" {
			httpx.Error(w, http.StatusBadRequest, msg)
			return
		}
		if m.Image == "" {
			m.Image = engine.DefaultImage(m.Runtime)
		}
	}
	err := s.client.Create(r.Context(), m.Resource(s.namespace))
	switch {
	case apierrors.IsAlreadyExists(err):
		httpx.Error(w, http.StatusConflict, "model ID already exists")
	case err != nil:
		httpx.Error(w, http.StatusInternalServerError, "could not save model")
	default:
		httpx.JSON(w, http.StatusCreated, m)
	}
}

// validateHostedModel returns a client error message, or "" when m is valid.
func validateHostedModel(m platform.Model, requireImage bool) string {
	switch {
	case requireImage && (m.Name == "" || !validation.IsRepository(m.Repository) || m.Quantization == "" || m.Image == ""):
		return "name, valid repository, quantization and runtime image are required"
	case !validation.IsRepository(m.Repository) || strings.TrimSpace(m.Quantization) == "":
		return "valid repository and quantization are required"
	case m.Runtime != v1alpha1.RuntimeLlamaCPP && m.Runtime != v1alpha1.RuntimeVLLM:
		return "unsupported runtime"
	case m.Runtime == v1alpha1.RuntimeVLLM && m.Quantization != "FP32":
		return "vLLM CPU currently supports only the FP32 platform configuration"
	}
	return ""
}

// loadModel fetches the {id} model, writing an error response on failure.
func (s *Server) loadModel(w http.ResponseWriter, r *http.Request) (*v1alpha1.Model, bool) {
	obj := &v1alpha1.Model{}
	err := s.client.Get(r.Context(), s.svc.Key(r.PathValue("id")), obj)
	switch {
	case apierrors.IsNotFound(err):
		httpx.Error(w, http.StatusNotFound, "model not found")
	case err != nil:
		httpx.Error(w, http.StatusInternalServerError, "catalog unavailable")
	default:
		return obj, true
	}
	return nil, false
}

func (s *Server) getModel(w http.ResponseWriter, r *http.Request) {
	if obj, ok := s.loadModel(w, r); ok {
		httpx.JSON(w, http.StatusOK, platform.ModelFromResource(obj))
	}
}

// modelPatch is a partial update; nil fields are unchanged.
type modelPatch struct {
	Name         *string `json:"name"`
	Description  *string `json:"description"`
	Repository   *string `json:"repository"`
	Quantization *string `json:"quantization"`
	Image        *string `json:"image"`
	Runtime      *string `json:"runtime"`
}

func setTrimmed(dst *string, v *string) {
	if v != nil {
		*dst = strings.TrimSpace(*v)
	}
}

func (s *Server) updateModel(w http.ResponseWriter, r *http.Request) {
	obj, ok := s.loadModel(w, r)
	if !ok {
		return
	}
	var patch modelPatch
	if !httpx.Decode(w, r, &patch) {
		return
	}
	current := platform.ModelFromResource(obj)
	next := current
	setTrimmed(&next.Name, patch.Name)
	setTrimmed(&next.Description, patch.Description)

	if next.IsExternal() {
		if next.Name == "" || patch.Repository != nil || patch.Quantization != nil || patch.Image != nil || patch.Runtime != nil {
			httpx.Error(w, http.StatusBadRequest, "provide a name and optionally a description for this model")
			return
		}
		s.saveModel(w, r, obj, next)
		return
	}

	setTrimmed(&next.Repository, patch.Repository)
	setTrimmed(&next.Quantization, patch.Quantization)
	setTrimmed(&next.Image, patch.Image)
	setTrimmed(&next.Runtime, patch.Runtime)
	if msg := validateHostedModel(next, true); msg != "" {
		httpx.Error(w, http.StatusBadRequest, msg)
		return
	}
	sourceChanged := next.Repository != current.Repository || next.Quantization != current.Quantization || next.Runtime != current.Runtime
	if sourceChanged || next.Image != current.Image {
		deployed, hasArtifact, err := s.svc.Usage(r.Context(), current.ID)
		switch {
		case err != nil:
			httpx.Error(w, http.StatusServiceUnavailable, "could not check model lifecycle; try again")
			return
		case deployed:
			httpx.Error(w, http.StatusConflict, "stop all related deployments before changing model source or runtime image")
			return
		case sourceChanged && hasArtifact:
			httpx.Error(w, http.StatusConflict, "delete the prepared artifact before changing model source or quantization")
			return
		}
	}
	s.saveModel(w, r, obj, next)
}

func (s *Server) saveModel(w http.ResponseWriter, r *http.Request, obj *v1alpha1.Model, next platform.Model) {
	obj.Spec = next.Spec()
	err := s.client.Update(r.Context(), obj)
	switch {
	case apierrors.IsConflict(err):
		httpx.Error(w, http.StatusConflict, "model changed; refresh and retry")
	case err != nil:
		httpx.Error(w, http.StatusInternalServerError, "could not update model")
	default:
		httpx.JSON(w, http.StatusOK, next)
	}
}

func (s *Server) deleteModel(w http.ResponseWriter, r *http.Request) {
	obj, ok := s.loadModel(w, r)
	if !ok {
		return
	}
	deployed, hasArtifact, err := s.svc.Usage(r.Context(), obj.Name)
	switch {
	case err != nil:
		httpx.Error(w, http.StatusServiceUnavailable, "could not check model lifecycle; try again")
		return
	case deployed:
		httpx.Error(w, http.StatusConflict, "stop all related deployments before deleting the model")
		return
	case hasArtifact:
		httpx.Error(w, http.StatusConflict, "delete the model artifact and wait for cleanup before deleting the model")
		return
	}
	err = s.client.Delete(r.Context(), obj)
	switch {
	case apierrors.IsNotFound(err):
		httpx.Error(w, http.StatusNotFound, "model not found")
	case err != nil:
		httpx.Error(w, http.StatusInternalServerError, "could not delete model")
	default:
		httpx.JSON(w, http.StatusOK, httpx.Status{Status: "DELETED", ID: obj.Name})
	}
}

// hostedModel loads a cluster-hosted model, writing an error response when it
// is missing or external.
func (s *Server) hostedModel(w http.ResponseWriter, r *http.Request, id string) (platform.Model, bool) {
	m, err := s.svc.GetModel(r.Context(), id)
	switch {
	case apierrors.IsNotFound(err):
		httpx.Error(w, http.StatusNotFound, "model not found")
	case err != nil:
		httpx.Error(w, http.StatusInternalServerError, "catalog unavailable")
	case m.IsExternal():
		httpx.Error(w, http.StatusConflict, "this model has no cluster workload")
	default:
		return m, true
	}
	return platform.Model{}, false
}
