package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ModelSpec is a catalog entry: either a hosted model (repository,
// quantization, runtime, image) or an external OpenAI model (openAIModel).
//
// +kubebuilder:validation:XValidation:rule="has(self.openAIModel) ? !(has(self.repository) || has(self.quantization) || has(self.runtime) || has(self.image)) : has(self.repository) && has(self.quantization) && has(self.runtime) && has(self.image)",message="specify either openAIModel or the hosted model fields"
// +kubebuilder:validation:XValidation:rule="has(self.openAIModel) == has(oldSelf.openAIModel)",message="model serving type cannot be changed"
type ModelSpec struct {
	// Name is the human-readable display name.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Repository is the Hugging Face repository in owner/name form.
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`
	Repository string `json:"repository,omitempty"`
	// Quantization selects the weights variant, for example Q4_K_M or FP32.
	// +kubebuilder:validation:MinLength=1
	Quantization string `json:"quantization,omitempty"`
	// Runtime is the serving engine used for hosted models.
	// +kubebuilder:validation:Enum=llama-cpp;vllm
	Runtime string `json:"runtime,omitempty"`
	// Image is the default runtime container image.
	// +kubebuilder:validation:MinLength=1
	Image string `json:"image,omitempty"`
	// Description is free-form text shown in the catalog.
	Description string `json:"description,omitempty"`
	// OpenAIModel is the upstream model ID for externally served models.
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9][A-Za-z0-9._:-]*$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="OpenAI model ID is immutable"
	OpenAIModel string `json:"openAIModel,omitempty"`
}

// IsExternal reports whether the model is served by an external provider.
func (s ModelSpec) IsExternal() bool { return s.OpenAIModel != "" }

// +kubebuilder:object:root=true
// +kubebuilder:resource:shortName=imodel
// +kubebuilder:printcolumn:name="Display Name",type=string,JSONPath=`.spec.name`
// +kubebuilder:printcolumn:name="Runtime",type=string,JSONPath=`.spec.runtime`
// +kubebuilder:printcolumn:name="Repository",type=string,JSONPath=`.spec.repository`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Model is a catalog entry exposed by the platform.
type Model struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec ModelSpec `json:"spec"`
}

// +kubebuilder:object:root=true

// ModelList contains a list of Model.
type ModelList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Model `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Model{}, &ModelList{})
}
