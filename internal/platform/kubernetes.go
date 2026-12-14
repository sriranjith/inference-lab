package platform

import (
	"net/http"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Limit inspection to known namespace-scoped resources.
var inspectableResources = map[string]schema.GroupVersionResource{
	"models":                 {Group: "inference.local", Version: "v1alpha1", Resource: "models"},
	"modelartifacts":         {Group: "inference.local", Version: "v1alpha1", Resource: "modelartifacts"},
	"modeldeployments":       {Group: "inference.local", Version: "v1alpha1", Resource: "modeldeployments"},
	"pods":                   {Version: "v1", Resource: "pods"},
	"services":               {Version: "v1", Resource: "services"},
	"secrets":                {Version: "v1", Resource: "secrets"},
	"persistentvolumeclaims": {Version: "v1", Resource: "persistentvolumeclaims"},
	"events":                 {Version: "v1", Resource: "events"},
	"deployments":            {Group: "apps", Version: "v1", Resource: "deployments"},
	"jobs":                   {Group: "batch", Version: "v1", Resource: "jobs"},
}

func (s *server) kubernetesResources(w http.ResponseWriter, r *http.Request) {
	resource, ok := inspectableResources[r.PathValue("resource")]
	if !ok {
		fail(w, http.StatusNotFound, "unsupported resource type")
		return
	}
	if s.resources == nil {
		fail(w, http.StatusServiceUnavailable, "Kubernetes unavailable")
		return
	}
	list, err := s.resources.Resource(resource).Namespace(s.namespace).List(r.Context(), metav1.ListOptions{Limit: 200, Continue: r.URL.Query().Get("continue")})
	if err != nil {
		fail(w, http.StatusBadGateway, "Unable to list Kubernetes resources: "+err.Error())
		return
	}
	for i := range list.Items {
		if resource.Resource == "secrets" {
			secret := &list.Items[i]
			// Build an allowlisted response rather than removing known secret fields.
			metadata := map[string]any{"name": secret.GetName(), "namespace": secret.GetNamespace()}
			if v := secret.GetCreationTimestamp(); !v.IsZero() {
				metadata["creationTimestamp"] = v.Format("2006-01-02T15:04:05Z07:00")
			}
			if v := secret.GetUID(); v != "" {
				metadata["uid"] = string(v)
			}
			list.Items[i] = unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": metadata}}
		} else {
			list.Items[i].SetManagedFields(nil)
		}
	}
	output(w, http.StatusOK, map[string]any{"namespace": s.namespace, "items": list.Items, "continue": list.GetContinue()})
}
