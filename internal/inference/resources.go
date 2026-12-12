// Package inference defines Kubernetes resource identities shared by the platform and operator.
package inference

import "k8s.io/apimachinery/pkg/runtime/schema"

var GroupVersion = schema.GroupVersion{Group: "inference.local", Version: "v1alpha1"}

var (
	Model           = GroupVersion.WithResource("models")
	ModelArtifact   = GroupVersion.WithResource("modelartifacts")
	ModelDeployment = GroupVersion.WithResource("modeldeployments")
	BenchmarkRun    = GroupVersion.WithResource("benchmarkruns")

	ArtifactKind   = GroupVersion.WithKind("ModelArtifact")
	DeploymentKind = GroupVersion.WithKind("ModelDeployment")
)
