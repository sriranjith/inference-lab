// Package v1alpha1 contains the inference.local API types shared by the
// operator and the platform API.
//
// +kubebuilder:object:generate=true
// +groupName=inference.local
package v1alpha1

import (
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

var (
	// GroupVersion is the group version used to register these objects.
	GroupVersion = schema.GroupVersion{Group: "inference.local", Version: "v1alpha1"}

	// SchemeBuilder registers the API types with a runtime.Scheme.
	SchemeBuilder = &scheme.Builder{GroupVersion: GroupVersion}

	// AddToScheme adds the types in this group-version to the given scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)

// Resource returns the GroupVersionResource for a resource of this API group.
func Resource(resource string) schema.GroupVersionResource {
	return GroupVersion.WithResource(resource)
}
