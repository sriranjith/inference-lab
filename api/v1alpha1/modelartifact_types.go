package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ModelArtifact status phases.
const (
	ArtifactPreparing = "PREPARING"
	ArtifactReady     = "READY"
	ArtifactFailed    = "FAILED"
)

// ArtifactFinalizer blocks ModelArtifact deletion until its files are removed.
const ArtifactFinalizer = "inference.local/artifact-cleanup"

// ModelArtifactSpec identifies immutable model weights to download into the
// shared volume.
//
// +kubebuilder:validation:XValidation:rule="self.repository == oldSelf.repository && self.revision == oldSelf.revision && self.filename == oldSelf.filename && self.format == oldSelf.format",message="Artifact source is immutable; register a new model for another version"
type ModelArtifactSpec struct {
	// Format is the on-disk layout the preparer produces.
	// +kubebuilder:validation:Enum=gguf;huggingface-snapshot
	// +kubebuilder:default=gguf
	Format string `json:"format,omitempty"`
	// Repository is the Hugging Face repository in owner/name form.
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`
	Repository string `json:"repository"`
	// Revision is a branch, tag or commit; it is resolved to a commit SHA.
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`
	Revision string `json:"revision"`
	// Filename is the GGUF file, or "snapshot" for Hugging Face snapshots.
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9][A-Za-z0-9._-]*$`
	Filename string `json:"filename"`
	// Attempt selects the preparation Job; increment it to retry a failed preparation.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=999999
	// +kubebuilder:default=1
	Attempt int64 `json:"attempt,omitempty"`
}

// FormatOrDefault returns spec.format, applying the CRD default for objects
// that were not defaulted by the API server (e.g. in tests).
func (s ModelArtifactSpec) FormatOrDefault() string {
	if s.Format == "" {
		return FormatGGUF
	}
	return s.Format
}

// AttemptOrDefault returns spec.attempt, applying the CRD default.
func (s ModelArtifactSpec) AttemptOrDefault() int64 {
	if s.Attempt < 1 {
		return 1
	}
	return s.Attempt
}

// PreparedArtifact is the manifest the preparer writes to its termination message.
type PreparedArtifact struct {
	ResolvedRevision string `json:"resolvedRevision,omitempty"`
	SHA256           string `json:"sha256,omitempty"`
	SizeBytes        int64  `json:"sizeBytes,omitempty"`
	Format           string `json:"format,omitempty"`
	Path             string `json:"path,omitempty"`
}

// ModelArtifactStatus reports preparation progress and, once READY, the prepared files.
type ModelArtifactStatus struct {
	Phase              string `json:"phase,omitempty"`
	ObservedGeneration int64  `json:"observedGeneration,omitempty"`
	Job                string `json:"job,omitempty"`
	Message            string `json:"message,omitempty"`
	StartedAt          string `json:"startedAt,omitempty"`
	DurationSeconds    int64  `json:"durationSeconds,omitempty"`

	PreparedArtifact `json:",inline"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=ma
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Format",type=string,JSONPath=`.spec.format`
// +kubebuilder:printcolumn:name="Repository",type=string,JSONPath=`.spec.repository`
// +kubebuilder:printcolumn:name="Size",type=integer,JSONPath=`.status.sizeBytes`,priority=1
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// ModelArtifact is a prepared copy of model weights on the model-artifacts volume.
type ModelArtifact struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ModelArtifactSpec   `json:"spec"`
	Status ModelArtifactStatus `json:"status,omitempty"`
}

// IsReady reports whether the artifact is prepared for its current spec and
// not being deleted.
func (a *ModelArtifact) IsReady() bool {
	return a.DeletionTimestamp == nil && a.Status.Phase == ArtifactReady &&
		a.Status.ObservedGeneration == a.Generation && a.Status.Path != ""
}

// +kubebuilder:object:root=true

// ModelArtifactList contains a list of ModelArtifact.
type ModelArtifactList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ModelArtifact `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ModelArtifact{}, &ModelArtifactList{})
}
