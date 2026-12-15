package apiserver

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/dynamicload"
	"inference.local/lab/internal/engine"
	"inference.local/lab/internal/httpx"
	"inference.local/lab/internal/platform"
	"inference.local/lab/internal/validation"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const maxReplicas = 3

// vllmConfig is the request form of the vLLM settings.
type vllmConfig struct {
	DType       string `json:"dtype"`
	MaxModelLen int64  `json:"maxModelLen"`
	MaxNumSeqs  int64  `json:"maxNumSeqs"`
	KVCacheMiB  int64  `json:"kvCacheMiB"`
	OMPThreads  int64  `json:"ompThreads"`
}

// settings maps validated input to the CRD's vLLM block; nil means unset.
func (c *vllmConfig) settings() *v1alpha1.VLLMSettings {
	if c == nil {
		return nil
	}
	return &v1alpha1.VLLMSettings{DType: c.DType, MaxModelLen: c.MaxModelLen, MaxNumSeqs: c.MaxNumSeqs, KVCacheMiB: c.KVCacheMiB, OMPThreads: c.OMPThreads}
}

// deploymentConfig is the request body for creating or resizing a deployment.
type deploymentConfig struct {
	ProfileID string      `json:"profileId,omitempty"`
	CPU       string      `json:"cpu"`
	Memory    string      `json:"memory"`
	Replicas  int64       `json:"replicas"`
	VLLM      *vllmConfig `json:"vllm,omitempty"`
}

func (c deploymentConfig) validate(runtime string) error {
	if c.Replicas < 1 || c.Replicas > maxReplicas || !validation.IsCPU(c.CPU) || !validation.IsMemory(c.Memory) {
		return errors.New("replicas must be 1–3; use CPU such as 1 or 500m and memory such as 4Gi")
	}
	if q, err := resource.ParseQuantity(c.CPU); err != nil || q.Sign() <= 0 {
		return errors.New("invalid CPU")
	}
	if q, err := resource.ParseQuantity(c.Memory); err != nil || q.Sign() <= 0 {
		return errors.New("invalid memory")
	}
	if v := c.VLLM; v != nil {
		if runtime != v1alpha1.RuntimeVLLM {
			return errors.New("vLLM settings require the vLLM runtime")
		}
		if v.DType != "float32" && v.DType != "bfloat16" {
			return errors.New("dtype must be float32 or bfloat16")
		}
		if v.MaxModelLen < 128 || v.MaxModelLen > 32768 || v.MaxNumSeqs < 1 || v.MaxNumSeqs > 64 ||
			v.KVCacheMiB < 16 || v.KVCacheMiB > 8192 || v.OMPThreads < 1 || v.OMPThreads > 32 {
			return errors.New("vLLM configuration is outside supported bounds")
		}
	}
	return nil
}

func (s *Server) getDeployment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.hostedModel(w, r, id); !ok {
		return
	}
	status, md, err := s.svc.DeploymentStatus(r.Context(), id)
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "Kubernetes unavailable")
		return
	}
	var resource any
	if md != nil {
		md.SetGroupVersionKind(v1alpha1.GroupVersion.WithKind("ModelDeployment"))
		md.ManagedFields = nil
		resource = md
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"status": status, "resource": resource})
}

func (s *Server) createDeployment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	m, ok := s.hostedModel(w, r, id)
	if !ok {
		return
	}
	var cfg deploymentConfig
	if !httpx.Decode(w, r, &cfg) {
		return
	}
	if cfg.Replicas == 0 {
		cfg.Replicas = 1
	}
	profile, ok := engine.FindProfile(cfg.ProfileID, m.Runtime)
	if !ok {
		httpx.Error(w, http.StatusBadRequest, "runtime profile is unknown or incompatible with this model")
		return
	}
	if err := cfg.validate(profile.Runtime); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	artifact, err := s.svc.Artifact(r.Context(), id)
	switch {
	case err != nil:
		httpx.Error(w, http.StatusServiceUnavailable, "artifact service unavailable")
		return
	case artifact == nil:
		httpx.Error(w, http.StatusConflict, "prepare the model artifact before deploying")
		return
	case artifact.DeletionTimestamp != nil:
		httpx.Error(w, http.StatusConflict, "artifact is being deleted")
		return
	case artifact.Spec.FormatOrDefault() != profile.ArtifactFormat:
		httpx.Error(w, http.StatusConflict, "artifact format does not match runtime")
		return
	case artifact.Status.Phase != v1alpha1.ArtifactReady || artifact.Status.ObservedGeneration != artifact.Generation:
		httpx.Error(w, http.StatusConflict, "artifact is not ready")
		return
	}

	replicas := int32(cfg.Replicas)
	md := &v1alpha1.ModelDeployment{
		ObjectMeta: metav1.ObjectMeta{Name: id, Namespace: s.namespace},
		Spec: v1alpha1.ModelDeploymentSpec{
			Runtime:        profile.Runtime,
			RuntimeProfile: profile.ToAPI(),
			ArtifactRef:    id,
			Image:          profile.Image,
			Replicas:       &replicas,
			Model:          v1alpha1.ModelSource{Repository: m.Repository, Quantization: m.Quantization},
			Resources:      v1alpha1.ResourceSettings{CPU: cfg.CPU, Memory: cfg.Memory},
			VLLM:           cfg.VLLM.settings(),
		},
	}
	err = s.client.Create(r.Context(), md)
	switch {
	case apierrors.IsAlreadyExists(err):
		httpx.Error(w, http.StatusConflict, "deployment already exists")
	case err != nil:
		logger(r).Error("create deployment", "model", id, "error", err)
		httpx.Error(w, http.StatusServiceUnavailable, "could not create deployment")
	default:
		httpx.JSON(w, http.StatusAccepted, httpx.Status{Status: platform.StatusDeploying})
	}
}

func (s *Server) deleteDeployment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.hostedModel(w, r, id); !ok {
		return
	}
	md := &v1alpha1.ModelDeployment{ObjectMeta: metav1.ObjectMeta{Name: id, Namespace: s.namespace}}
	if err := s.client.Delete(r.Context(), md); err != nil && !apierrors.IsNotFound(err) {
		httpx.Error(w, http.StatusServiceUnavailable, "could not delete deployment")
		return
	}
	httpx.JSON(w, http.StatusAccepted, httpx.Status{Status: platform.StatusStopping})
}

func (s *Server) updateDeployment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	m, ok := s.hostedModel(w, r, id)
	if !ok {
		return
	}
	var cfg deploymentConfig
	if !httpx.Decode(w, r, &cfg) {
		return
	}
	cfg.CPU, cfg.Memory = strings.TrimSpace(cfg.CPU), strings.TrimSpace(cfg.Memory)
	md, err := s.svc.Deployment(r.Context(), id)
	switch {
	case err != nil:
		httpx.Error(w, http.StatusServiceUnavailable, "could not read deployment")
		return
	case md == nil:
		httpx.Error(w, http.StatusNotFound, "deployment not found")
		return
	}
	runtimeName := md.Spec.Runtime
	if runtimeName == "" {
		runtimeName = m.Runtime
	}
	if err := cfg.validate(runtimeName); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if md.DeletionTimestamp != nil {
		httpx.Error(w, http.StatusConflict, "deployment is stopping")
		return
	}
	if dynamicload.Enabled(md) {
		httpx.Error(w, http.StatusConflict, "disable dynamic loading before changing deployment resources")
		return
	}
	replicas := int32(cfg.Replicas)
	md.Spec.Resources = v1alpha1.ResourceSettings{CPU: cfg.CPU, Memory: cfg.Memory}
	md.Spec.Replicas = &replicas
	if cfg.VLLM != nil {
		md.Spec.VLLM = cfg.VLLM.settings()
	}
	err = s.client.Update(r.Context(), md)
	switch {
	case apierrors.IsConflict(err):
		httpx.Error(w, http.StatusConflict, "deployment changed; refresh and retry")
	case err != nil:
		httpx.Error(w, http.StatusServiceUnavailable, "could not update deployment")
	default:
		httpx.JSON(w, http.StatusAccepted, httpx.Status{Status: platform.StatusDeploying})
	}
}

func (s *Server) configureDynamicLoading(w http.ResponseWriter, r *http.Request) {
	var cfg struct {
		Enabled     bool `json:"enabled"`
		IdleSeconds int  `json:"idleSeconds"`
	}
	if !httpx.Decode(w, r, &cfg) {
		return
	}
	if cfg.Enabled && (cfg.IdleSeconds < dynamicload.MinIdleSeconds || cfg.IdleSeconds > dynamicload.MaxIdleSeconds) {
		httpx.Error(w, http.StatusBadRequest, fmt.Sprintf("idle timeout must be between %d and %d seconds", dynamicload.MinIdleSeconds, dynamicload.MaxIdleSeconds))
		return
	}
	if cfg.Enabled {
		// Scale-to-zero would distort running measurements.
		if !s.benchmarkRun.TryLock() {
			httpx.Error(w, http.StatusConflict, "wait for the active benchmark to finish")
			return
		}
		defer s.benchmarkRun.Unlock()
		running, err := s.guideExperimentsRunning(r)
		if err != nil {
			httpx.Error(w, http.StatusServiceUnavailable, "cannot check running experiments")
			return
		}
		if running {
			httpx.Error(w, http.StatusConflict, "wait for active GuideLLM experiments to finish")
			return
		}
	}
	id := r.PathValue("id")
	if _, ok := s.hostedModel(w, r, id); !ok {
		return
	}
	if err := dynamicload.Configure(r.Context(), s.client, s.svc.Key(id), cfg.Enabled, cfg.IdleSeconds); err != nil {
		httpx.Error(w, http.StatusConflict, "could not update dynamic loading: "+err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"enabled": cfg.Enabled, "idleSeconds": cfg.IdleSeconds})
}

func (s *Server) runtimeMetrics(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.hostedModel(w, r, id); !ok {
		return
	}
	status, md, err := s.svc.DeploymentStatus(r.Context(), id)
	if err != nil || status != platform.StatusReady {
		httpx.Error(w, http.StatusConflict, "model is not ready")
		return
	}
	if md.Spec.Runtime != v1alpha1.RuntimeVLLM {
		httpx.Error(w, http.StatusBadRequest, "metrics are available for vLLM deployments")
		return
	}
	values, err := s.svc.FetchRuntimeMetrics(r.Context(), id)
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, "runtime metrics unavailable")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"values":    values,
		"source":    "One backend replica selected by the Service; counters reset when it restarts.",
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) runtimeProfiles(w http.ResponseWriter, _ *http.Request) {
	httpx.JSON(w, http.StatusOK, engine.Profiles())
}
