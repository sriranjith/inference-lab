// Package v1alpha1 contains the inference.local API types shared by the
// operator and the platform API.
//
// +kubebuilder:object:generate=true
// +groupName=inference.local
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion is the group version used to register these objects.
	GroupVersion = schema.GroupVersion{Group: "inference.local", Version: "v1alpha1"}

	// SchemeBuilder registers the API types with a runtime.Scheme.
	SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

	// AddToScheme adds the types in this group-version to the given scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)

// Resource returns the GroupVersionResource for a resource of this API group.
func Resource(resource string) schema.GroupVersionResource {
	return GroupVersion.WithResource(resource)
}

func addKnownTypes(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion, &Model{}, &ModelList{}, &ModelArtifact{}, &ModelArtifactList{}, &ModelDeployment{}, &ModelDeploymentList{})
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
}
