package platform

import (
	"log"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func (s *server) deployment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	m, err := s.get(r.Context(), id)
	if apierrors.IsNotFound(err) {
		fail(w, 404, "model not found")
		return
	}
	if err != nil {
		fail(w, 500, "catalog unavailable")
		return
	}
	switch r.Method {
	case "GET":
		status, d, err := s.status(r.Context(), id)
		if err != nil {
			fail(w, 503, "Kubernetes unavailable")
			return
		}
		output(w, 200, map[string]any{"status": status, "resource": d})
	case "POST":
		var a deploymentConfig
		if !decode(w, r, &a) {
			return
		}
		if a.Replicas == 0 {
			a.Replicas = 1
		}
		profile, ok := findProfile(a.ProfileID, m.Runtime)
		if !ok {
			fail(w, 400, "runtime profile is unknown or incompatible with this model")
			return
		}
		if err := validateDeployment(a, profile.Runtime); err != nil {
			fail(w, 400, err.Error())
			return
		}
		if s.artifacts == nil {
			fail(w, 503, "artifact service unavailable")
			return
		}
		art, e := s.artifacts.Get(r.Context(), id, metav1.GetOptions{})
		if apierrors.IsNotFound(e) {
			fail(w, 409, "prepare the model artifact before deploying")
			return
		}
		if e != nil {
			fail(w, 503, "artifact service unavailable")
			return
		}
		if art.GetDeletionTimestamp() != nil {
			fail(w, 409, "artifact is being deleted")
			return
		}
		phase, _, _ := unstructured.NestedString(art.Object, "status", "phase")
		gen, _, _ := unstructured.NestedInt64(art.Object, "status", "observedGeneration")
		format, _, _ := unstructured.NestedString(art.Object, "spec", "format")
		if format == "" {
			format = "gguf"
		}
		if format != profile.ArtifactFormat {
			fail(w, 409, "artifact format does not match runtime")
			return
		}
		if phase != "READY" || gen != art.GetGeneration() {
			fail(w, 409, "artifact is not ready")
			return
		}
		spec := map[string]any{
			"runtime": profile.Runtime,
			"runtimeProfile": map[string]any{
				"id":             profile.ID,
				"version":        profile.Version,
				"artifactFormat": profile.ArtifactFormat,
				"os":             profile.OS,
				"architecture":   profile.Architecture,
				"accelerator":    profile.Accelerator,
			},
			"artifactRef": id,
			"image":       profile.Image,
			"replicas":    a.Replicas,
			"model":       map[string]any{"repository": m.Repository, "quantization": m.Quantization},
			"resources":   map[string]any{"cpu": a.CPU, "memory": a.Memory},
		}
		if a.VLLM != nil {
			spec["vllm"] = configMap(a.VLLM)
		}
		d := newResource("ModelDeployment", id, s.namespace, spec)
		_, err := s.deployments.Create(r.Context(), d, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			fail(w, 409, "deployment already exists")
			return
		}
		if err != nil {
			log.Printf("create deployment: %v", err)
			fail(w, 503, "could not create deployment")
			return
		}
		output(w, 202, map[string]string{"status": "DEPLOYING"})
	case "DELETE":
		err := s.deployments.Delete(r.Context(), id, metav1.DeleteOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			fail(w, 503, "could not delete deployment")
			return
		}
		output(w, 202, map[string]string{"status": "STOPPING"})
	}
}
