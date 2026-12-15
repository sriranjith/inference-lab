package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ConditionReady is the single condition reported on ModelDeployment.
const ConditionReady = "Ready"

// Ready condition reasons reported by the operator.
const (
	ReasonDeploymentReady             = "DeploymentReady"
	ReasonWaitingForDeployment        = "WaitingForDeployment"
	ReasonUnsupportedRuntime          = "UnsupportedRuntime"
	ReasonArtifactNotFound            = "ArtifactNotFound"
	ReasonArtifactNotReady            = "ArtifactNotReady"
	ReasonUnsupportedArtifactFormat   = "UnsupportedArtifactFormat"
	ReasonInvalidResources            = "InvalidResources"
	ReasonInvalidRuntimeConfiguration = "InvalidRuntimeConfiguration"
	ReasonReadinessProbeFailed        = "ReadinessProbeFailed"
	ReasonOOMKilled                   = "OOMKilled"
	ReasonRuntimeFailed               = "RuntimeFailed"
	ReasonUnschedulable               = "Unschedulable"
)

// ModelSource names the upstream model being served.
type ModelSource struct {
	// +kubebuilder:validation:MinLength=1
	Repository string `json:"repository"`
	// +kubebuilder:validation:MinLength=1
	Quantization string `json:"quantization"`
}

// ResourceSettings are applied as both requests and limits on the server container.
type ResourceSettings struct {
	// +kubebuilder:validation:Pattern=`^([1-9][0-9]*m|[1-9][0-9]*)$`
	CPU string `json:"cpu"`
	// +kubebuilder:validation:Pattern=`^[1-9][0-9]*(Mi|Gi)$`
	Memory string `json:"memory"`
}

// RuntimeProfile records the versioned runtime release chosen by the platform.
type RuntimeProfile struct {
	// +kubebuilder:validation:MinLength=1
	ID string `json:"id"`
	// +kubebuilder:validation:MinLength=1
	Version string `json:"version"`
	// +kubebuilder:validation:MinLength=1
	ArtifactFormat string `json:"artifactFormat"`
	// +kubebuilder:validation:MinLength=1
	OS string `json:"os"`
	// Architecture is a single value or a comma-separated list (e.g. "amd64,arm64").
	// +kubebuilder:validation:MinLength=1
	Architecture string `json:"architecture"`
	// +kubebuilder:validation:Enum=cpu
	Accelerator string `json:"accelerator"`
}

// VLLMSettings tune the vLLM CPU engine. Zero values select operator defaults.
type VLLMSettings struct {
	// +kubebuilder:validation:Enum=float32;bfloat16
	DType string `json:"dtype,omitempty"`
	// +kubebuilder:validation:Minimum=128
	// +kubebuilder:validation:Maximum=32768
	MaxModelLen int64 `json:"maxModelLen,omitempty"`
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=64
	MaxNumSeqs int64 `json:"maxNumSeqs,omitempty"`
	// +kubebuilder:validation:Minimum=16
	// +kubebuilder:validation:Maximum=8192
	KVCacheMiB int64 `json:"kvCacheMiB,omitempty"`
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=32
	OMPThreads int64 `json:"ompThreads,omitempty"`
}

// ModelDeploymentSpec is the desired serving state for one model.
type ModelDeploymentSpec struct {
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=3
	// +kubebuilder:default=1
	Replicas *int32 `json:"replicas,omitempty"`
	// ArtifactRef names a ModelArtifact in the same namespace.
	// +kubebuilder:validation:MinLength=1
	ArtifactRef string `json:"artifactRef,omitempty"`
	// +kubebuilder:validation:Enum=llama-cpp;vllm;sglang
	// +kubebuilder:default=llama-cpp
	Runtime        string          `json:"runtime,omitempty"`
	RuntimeProfile *RuntimeProfile `json:"runtimeProfile,omitempty"`
	VLLM           *VLLMSettings   `json:"vllm,omitempty"`
	// +kubebuilder:validation:MinLength=1
	Image     string           `json:"image"`
	Model     ModelSource      `json:"model"`
	Resources ResourceSettings `json:"resources"`
}

// RuntimeOrDefault returns spec.runtime, applying the CRD default.
func (s ModelDeploymentSpec) RuntimeOrDefault() string {
	if s.Runtime == "" {
		return RuntimeLlamaCPP
	}
	return s.Runtime
}

// ReplicasOrDefault returns spec.replicas, applying the CRD default.
func (s ModelDeploymentSpec) ReplicasOrDefault() int32 {
	if s.Replicas == nil {
		return 1
	}
	return *s.Replicas
}

// ModelDeploymentStatus reports reconciliation progress.
type ModelDeploymentStatus struct {
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=md
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].reason`
// +kubebuilder:printcolumn:name="Runtime",type=string,JSONPath=`.spec.runtime`
// +kubebuilder:printcolumn:name="Replicas",type=integer,JSONPath=`.spec.replicas`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// ModelDeployment is the desired serving state; the operator reconciles it
// into a Deployment and Service.
type ModelDeployment struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ModelDeploymentSpec   `json:"spec"`
	Status ModelDeploymentStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ModelDeploymentList contains a list of ModelDeployment.
type ModelDeploymentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ModelDeployment `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ModelDeployment{}, &ModelDeploymentList{})
}
