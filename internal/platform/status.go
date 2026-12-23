package platform

import (
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/dynamicload"
)

// Status is the serving state of a catalog model as shown to clients.
type Status = string

// Serving states.
const (
	StatusReady       Status = "READY"
	StatusNotReady    Status = "NOT_READY"
	StatusNotDeployed Status = "NOT_DEPLOYED"
	StatusDeploying   Status = "DEPLOYING"
	StatusSuspended   Status = "SUSPENDED"
	StatusStopping    Status = "STOPPING"
	StatusFailed      Status = "FAILED"
	StatusUnknown     Status = "UNKNOWN"
)

// Artifact states, in addition to the ModelArtifact phases.
const (
	ArtifactRegistered = "REGISTERED"
	ArtifactDeleting   = "DELETING"
	ArtifactUnknown    = "UNKNOWN"
)

// failedReasons are Ready condition reasons that will not resolve on their own.
var failedReasons = map[string]bool{
	v1alpha1.ReasonOOMKilled:        true,
	"ImagePullBackOff":              true,
	"ErrImagePull":                  true,
	"CrashLoopBackOff":              true,
	"CreateContainerConfigError":    true,
	"InvalidImageName":              true,
	v1alpha1.ReasonRuntimeFailed:    true,
	v1alpha1.ReasonUnschedulable:    true,
	v1alpha1.ReasonArtifactNotFound: true,
}

// DeploymentStatus maps a ModelDeployment to a serving state; nil means the
// model is not deployed.
func DeploymentStatus(md *v1alpha1.ModelDeployment) Status {
	switch {
	case md == nil:
		return StatusNotDeployed
	case md.DeletionTimestamp != nil:
		return StatusStopping
	case md.Spec.Replicas != nil && *md.Spec.Replicas == 0 && dynamicload.Enabled(md):
		return StatusSuspended
	case md.Status.ObservedGeneration != md.Generation:
		return StatusDeploying
	}
	ready := meta.FindStatusCondition(md.Status.Conditions, v1alpha1.ConditionReady)
	if ready == nil {
		return StatusDeploying
	}
	switch ready.Status {
	case metav1.ConditionTrue:
		return StatusReady
	case metav1.ConditionFalse:
		if ready.Reason == v1alpha1.ReasonReadinessProbeFailed {
			return StatusNotReady
		}
		if failedReasons[ready.Reason] {
			return StatusFailed
		}
	}
	return StatusDeploying
}

// ReadyMessage returns the Ready condition message reported by the operator.
func ReadyMessage(md *v1alpha1.ModelDeployment) string {
	if md == nil {
		return ""
	}
	if c := meta.FindStatusCondition(md.Status.Conditions, v1alpha1.ConditionReady); c != nil {
		return c.Message
	}
	return ""
}

// ArtifactPhase maps a ModelArtifact to its catalog state; nil means no
// artifact has been prepared.
func ArtifactPhase(a *v1alpha1.ModelArtifact) string {
	switch {
	case a == nil:
		return ArtifactRegistered
	case a.DeletionTimestamp != nil:
		return ArtifactDeleting
	case a.Status.Phase == "":
		return v1alpha1.ArtifactPreparing
	}
	return a.Status.Phase
}
