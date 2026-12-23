package platform

import (
	"context"
	"fmt"
	"net/http"
	"sort"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/engine"
)

// Service reads and writes platform resources in one namespace.
type Service struct {
	Client    client.Client
	Namespace string
	// HTTP is used for upstream inference and runtime metrics requests.
	HTTP *http.Client
	// OpenAIURL is the chat completions endpoint of the external provider.
	OpenAIURL string
}

// Key returns the namespaced name of a platform object.
func (s *Service) Key(name string) types.NamespacedName {
	return types.NamespacedName{Namespace: s.Namespace, Name: name}
}

// GetModel returns a catalog model. Not-found errors satisfy apierrors.IsNotFound.
func (s *Service) GetModel(ctx context.Context, id string) (Model, error) {
	r := &v1alpha1.Model{}
	if err := s.Client.Get(ctx, s.Key(id), r); err != nil {
		return Model{}, err
	}
	return ModelFromResource(r), nil
}

// ListModels returns the catalog sorted by ID.
func (s *Service) ListModels(ctx context.Context) ([]Model, error) {
	list := &v1alpha1.ModelList{}
	if err := s.Client.List(ctx, list, client.InNamespace(s.Namespace)); err != nil {
		return nil, err
	}
	models := make([]Model, 0, len(list.Items))
	for i := range list.Items {
		models = append(models, ModelFromResource(&list.Items[i]))
	}
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models, nil
}

// Deployment returns the ModelDeployment for id, or nil when none exists.
func (s *Service) Deployment(ctx context.Context, id string) (*v1alpha1.ModelDeployment, error) {
	md := &v1alpha1.ModelDeployment{}
	if err := s.Client.Get(ctx, s.Key(id), md); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return md, nil
}

// DeploymentStatus returns the serving state of a hosted model.
func (s *Service) DeploymentStatus(ctx context.Context, id string) (Status, *v1alpha1.ModelDeployment, error) {
	md, err := s.Deployment(ctx, id)
	if err != nil {
		return StatusUnknown, nil, err
	}
	return DeploymentStatus(md), md, nil
}

// ModelStatus returns the serving state of any model. External models are
// ready once a provider key is configured.
func (s *Service) ModelStatus(ctx context.Context, m Model, cfg OpenAIConfig) (Status, *v1alpha1.ModelDeployment, error) {
	if !m.IsExternal() {
		return s.DeploymentStatus(ctx, m.ID)
	}
	if cfg.APIKey == "" {
		return StatusNotReady, nil, nil
	}
	return StatusReady, nil, nil
}

// Artifact returns the ModelArtifact for id, or nil when none exists.
func (s *Service) Artifact(ctx context.Context, id string) (*v1alpha1.ModelArtifact, error) {
	a := &v1alpha1.ModelArtifact{}
	if err := s.Client.Get(ctx, s.Key(id), a); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return a, nil
}

// ArtifactSummary is the artifact state embedded in catalog and benchmark records.
type ArtifactSummary struct {
	Phase  string
	Status map[string]any
	Spec   map[string]any
}

// ArtifactSummary returns the artifact state of a hosted model.
func (s *Service) ArtifactSummary(ctx context.Context, id string) ArtifactSummary {
	a, err := s.Artifact(ctx, id)
	if err != nil {
		return ArtifactSummary{Phase: ArtifactUnknown}
	}
	if a == nil {
		return ArtifactSummary{Phase: ArtifactRegistered}
	}
	return ArtifactSummary{Phase: ArtifactPhase(a), Status: ToMap(&a.Status), Spec: ToMap(&a.Spec)}
}

// IsArtifactReferenced reports whether any ModelDeployment serves artifact id.
func (s *Service) IsArtifactReferenced(ctx context.Context, id string) (bool, error) {
	list := &v1alpha1.ModelDeploymentList{}
	if err := s.Client.List(ctx, list, client.InNamespace(s.Namespace)); err != nil {
		return false, err
	}
	for _, md := range list.Items {
		if md.Spec.ArtifactRef == id {
			return true, nil
		}
	}
	return false, nil
}

// Usage reports whether a model is deployed (directly or through a deployment
// referencing its artifact) and whether it has an artifact.
func (s *Service) Usage(ctx context.Context, id string) (deployed, hasArtifact bool, err error) {
	md, err := s.Deployment(ctx, id)
	if err != nil {
		return false, false, err
	}
	a, err := s.Artifact(ctx, id)
	if err != nil {
		return false, false, err
	}
	referenced, err := s.IsArtifactReferenced(ctx, id)
	if err != nil {
		return false, false, err
	}
	return md != nil || referenced, a != nil, nil
}

// RuntimeURL is the in-cluster base URL of a model server Service.
func (s *Service) RuntimeURL(id string) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", id, s.Namespace, engine.ServingPort)
}

// ToMap converts an API struct to a JSON map, returning nil for empty values.
func ToMap(v any) map[string]any {
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(v)
	if err != nil || len(m) == 0 {
		return nil
	}
	return m
}
