package apiserver

import (
	"net/http"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/httpx"
)

const resourcePageSize = 200

// inspectableKinds limits the resource browser to namespace-scoped kinds the
// platform owns or creates.
var inspectableKinds = map[string]schema.GroupVersionKind{
	"models":                 v1alpha1.GroupVersion.WithKind("ModelList"),
	"modelartifacts":         v1alpha1.GroupVersion.WithKind("ModelArtifactList"),
	"modeldeployments":       v1alpha1.GroupVersion.WithKind("ModelDeploymentList"),
	"pods":                   {Version: "v1", Kind: "PodList"},
	"services":               {Version: "v1", Kind: "ServiceList"},
	"secrets":                {Version: "v1", Kind: "SecretList"},
	"persistentvolumeclaims": {Version: "v1", Kind: "PersistentVolumeClaimList"},
	"events":                 {Version: "v1", Kind: "EventList"},
	"deployments":            {Group: "apps", Version: "v1", Kind: "DeploymentList"},
	"jobs":                   {Group: "batch", Version: "v1", Kind: "JobList"},
}

func (s *Server) kubernetesResources(w http.ResponseWriter, r *http.Request) {
	gvk, ok := inspectableKinds[r.PathValue("resource")]
	if !ok {
		httpx.Error(w, http.StatusNotFound, "unsupported resource type")
		return
	}
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(gvk)
	err := s.client.List(r.Context(), list, client.InNamespace(s.namespace),
		client.Limit(resourcePageSize), client.Continue(r.URL.Query().Get("continue")))
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, "Unable to list Kubernetes resources: "+err.Error())
		return
	}
	for i := range list.Items {
		item := &list.Items[i]
		if gvk.Kind == "SecretList" {
			// Build an allowlisted view rather than stripping known secret fields.
			metadata := map[string]any{"name": item.GetName(), "namespace": item.GetNamespace()}
			if ts := item.GetCreationTimestamp(); !ts.IsZero() {
				metadata["creationTimestamp"] = ts.UTC().Format(time.RFC3339)
			}
			if uid := item.GetUID(); uid != "" {
				metadata["uid"] = string(uid)
			}
			*item = unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": metadata}}
			continue
		}
		item.SetManagedFields(nil)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"namespace": s.namespace, "items": list.Items, "continue": list.GetContinue()})
}

// resources is a CPU (millicores) and memory (bytes) quantity.
type resources struct {
	cpu, mem int64
}

// podRequests returns the effective scheduling request of a Pod: the larger
// of the summed app containers and the largest init container, plus overhead.
func podRequests(p *corev1.Pod) resources {
	var app, init resources
	for _, c := range p.Spec.Containers {
		app.cpu += c.Resources.Requests.Cpu().MilliValue()
		app.mem += c.Resources.Requests.Memory().Value()
	}
	for _, c := range p.Spec.InitContainers {
		init.cpu = max(init.cpu, c.Resources.Requests.Cpu().MilliValue())
		init.mem = max(init.mem, c.Resources.Requests.Memory().Value())
	}
	out := resources{cpu: max(app.cpu, init.cpu), mem: max(app.mem, init.mem)}
	out.cpu += p.Spec.Overhead.Cpu().MilliValue()
	out.mem += p.Spec.Overhead.Memory().Value()
	return out
}

type nodeCapacity struct {
	Name                   string `json:"name"`
	Ready                  bool   `json:"ready"`
	Unschedulable          bool   `json:"unschedulable"`
	AllocatableMilliCPU    int64  `json:"allocatableMilliCPU"`
	RequestedMilliCPU      int64  `json:"requestedMilliCPU"`
	AvailableMilliCPU      int64  `json:"availableMilliCPU"`
	AllocatableMemoryBytes int64  `json:"allocatableMemoryBytes"`
	RequestedMemoryBytes   int64  `json:"requestedMemoryBytes"`
	AvailableMemoryBytes   int64  `json:"availableMemoryBytes"`
}

const capacityNote = "Approximate reservations, not live usage or a scheduling guarantee. Pending unscheduled Pods and restartable init sidecars are not included."

func (s *Server) capacity(w http.ResponseWriter, r *http.Request) {
	nodes := &corev1.NodeList{}
	pods := &corev1.PodList{}
	if err := s.client.List(r.Context(), nodes); err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "capacity unavailable")
		return
	}
	if err := s.client.List(r.Context(), pods); err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "capacity unavailable")
		return
	}
	requested := map[string]resources{}
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Spec.NodeName == "" || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		q, a := podRequests(p), requested[p.Spec.NodeName]
		requested[p.Spec.NodeName] = resources{cpu: a.cpu + q.cpu, mem: a.mem + q.mem}
	}
	out := make([]nodeCapacity, 0, len(nodes.Items))
	for _, n := range nodes.Items {
		a := requested[n.Name]
		cpu, mem := n.Status.Allocatable.Cpu().MilliValue(), n.Status.Allocatable.Memory().Value()
		ready := false
		for _, c := range n.Status.Conditions {
			if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
				ready = true
			}
		}
		out = append(out, nodeCapacity{
			Name: n.Name, Ready: ready, Unschedulable: n.Spec.Unschedulable,
			AllocatableMilliCPU: cpu, RequestedMilliCPU: a.cpu, AvailableMilliCPU: max(cpu-a.cpu, 0),
			AllocatableMemoryBytes: mem, RequestedMemoryBytes: a.mem, AvailableMemoryBytes: max(mem-a.mem, 0),
		})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"nodes": out, "note": capacityNote})
}
