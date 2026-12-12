package platform

import (
	"inference.local/lab/internal/inference"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func newResource(kind, name, namespace string, spec map[string]any) *unstructured.Unstructured {
	resource := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	resource.SetGroupVersionKind(inference.GroupVersion.WithKind(kind))
	resource.SetName(name)
	resource.SetNamespace(namespace)
	return resource
}
