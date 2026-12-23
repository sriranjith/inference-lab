// Package platform is the domain layer of the platform API: catalog models,
// their deployment and artifact state, provider settings, and the upstream
// requests used for inference. It has no HTTP routing.
package platform

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "inference.local/lab/api/v1alpha1"
)

// Model is the API representation of a catalog entry.
type Model struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Repository   string `json:"repository"`
	Quantization string `json:"quantization"`
	Image        string `json:"image"`
	Runtime      string `json:"runtime"`
	Description  string `json:"description"`
	OpenAIModel  string `json:"openAIModel,omitempty"`
}

// IsExternal reports whether the model is served by an external provider.
func (m Model) IsExternal() bool { return m.OpenAIModel != "" }

// Spec returns the Model resource spec for m.
func (m Model) Spec() v1alpha1.ModelSpec {
	if m.IsExternal() {
		return v1alpha1.ModelSpec{Name: m.Name, Description: m.Description, OpenAIModel: m.OpenAIModel}
	}
	return v1alpha1.ModelSpec{Name: m.Name, Repository: m.Repository, Quantization: m.Quantization, Image: m.Image, Runtime: m.Runtime, Description: m.Description}
}

// Resource returns the Model resource for m in namespace.
func (m Model) Resource(namespace string) *v1alpha1.Model {
	return &v1alpha1.Model{ObjectMeta: metav1.ObjectMeta{Name: m.ID, Namespace: namespace}, Spec: m.Spec()}
}

// ModelFromResource maps a Model resource to its API representation.
func ModelFromResource(r *v1alpha1.Model) Model {
	s := r.Spec
	return Model{ID: r.Name, Name: s.Name, Repository: s.Repository, Quantization: s.Quantization, Image: s.Image, Runtime: s.Runtime, Description: s.Description, OpenAIModel: s.OpenAIModel}
}
