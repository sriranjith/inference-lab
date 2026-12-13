package platform

import (
	"errors"
	"net/http"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type modelPatch struct {
	Name         *string `json:"name"`
	Description  *string `json:"description"`
	Repository   *string `json:"repository"`
	Quantization *string `json:"quantization"`
	Image        *string `json:"image"`
	Runtime      *string `json:"runtime"`
}

func (s *server) modelResources(r *http.Request, id string) (bool, bool, error) {
	if s.deployments == nil || s.artifacts == nil {
		return false, false, errors.New("Kubernetes unavailable")
	}
	_, err := s.deployments.Get(r.Context(), id, metav1.GetOptions{})
	deployed := err == nil
	if err != nil && !apierrors.IsNotFound(err) {
		return false, false, err
	}
	_, err = s.artifacts.Get(r.Context(), id, metav1.GetOptions{})
	artifact := err == nil
	if err != nil && !apierrors.IsNotFound(err) {
		return false, false, err
	}
	// A deployment with another ID may reference this model's artifact.
	{
		deps, e := s.deployments.List(r.Context(), metav1.ListOptions{})
		if e != nil {
			return false, false, e
		}
		for _, d := range deps.Items {
			ref, _, _ := unstructured.NestedString(d.Object, "spec", "artifactRef")
			if ref == id {
				deployed = true
			}
		}
	}
	return deployed, artifact, nil
}
func (s *server) manageModel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	obj, err := s.models.Get(r.Context(), id, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		fail(w, 404, "model not found")
		return
	}
	if err != nil {
		fail(w, 500, "catalog unavailable")
		return
	}
	current := modelFromResource(obj)
	switch r.Method {
	case "GET":
		output(w, 200, current)
	case "PATCH":
		var patch modelPatch
		if !decode(w, r, &patch) {
			return
		}
		next := current
		if patch.Name != nil {
			next.Name = strings.TrimSpace(*patch.Name)
		}
		if patch.Description != nil {
			next.Description = strings.TrimSpace(*patch.Description)
		}
		if next.OpenAIModel != "" {
			if next.Name == "" || patch.Repository != nil || patch.Quantization != nil || patch.Image != nil || patch.Runtime != nil {
				fail(w, 400, "provide a name and optionally a description for this model")
				return
			}
			s.saveModel(w, r, obj, next)
			return
		}
		if patch.Repository != nil {
			next.Repository = strings.TrimSpace(*patch.Repository)
		}
		if patch.Quantization != nil {
			next.Quantization = strings.TrimSpace(*patch.Quantization)
		}
		if patch.Image != nil {
			next.Image = strings.TrimSpace(*patch.Image)
		}
		if patch.Runtime != nil {
			next.Runtime = strings.TrimSpace(*patch.Runtime)
		}
		if next.Name == "" || !artifactRepo.MatchString(next.Repository) || next.Quantization == "" || next.Image == "" {
			fail(w, 400, "name, valid repository, quantization and runtime image are required")
			return
		}
		if next.Runtime != "llama-cpp" && next.Runtime != "vllm" {
			fail(w, 400, "unsupported runtime")
			return
		}
		if next.Runtime == "vllm" && next.Quantization != "FP32" {
			fail(w, 400, "vLLM CPU currently supports only the FP32 platform configuration")
			return
		}
		sourceChanged := next.Repository != current.Repository || next.Quantization != current.Quantization || next.Runtime != current.Runtime
		imageChanged := next.Image != current.Image
		if sourceChanged || imageChanged {
			deployed, artifact, err := s.modelResources(r, id)
			if err != nil {
				fail(w, 503, "could not check model lifecycle; try again")
				return
			}
			if deployed {
				fail(w, 409, "stop all related deployments before changing model source or runtime image")
				return
			}
			if sourceChanged && artifact {
				fail(w, 409, "delete the prepared artifact before changing model source or quantization")
				return
			}
		}
		s.saveModel(w, r, obj, next)
	case "DELETE":
		deployed, artifact, err := s.modelResources(r, id)
		if err != nil {
			fail(w, 503, "could not check model lifecycle; try again")
			return
		}
		if deployed {
			fail(w, 409, "stop all related deployments before deleting the model")
			return
		}
		if artifact {
			fail(w, 409, "delete the model artifact and wait for cleanup before deleting the model")
			return
		}
		err = s.models.Delete(r.Context(), id, metav1.DeleteOptions{})
		if apierrors.IsNotFound(err) {
			fail(w, 404, "model not found")
			return
		}
		if err != nil {
			fail(w, 500, "could not delete model")
			return
		}
		output(w, 200, map[string]string{"status": "DELETED", "id": id})
	}
}

func (s *server) saveModel(w http.ResponseWriter, r *http.Request, obj *unstructured.Unstructured, next model) {
	obj.Object["spec"] = modelSpec(next)
	_, err := s.models.Update(r.Context(), obj, metav1.UpdateOptions{})
	if apierrors.IsConflict(err) {
		fail(w, 409, "model changed; refresh and retry")
		return
	}
	if err != nil {
		fail(w, 500, "could not update model")
		return
	}
	output(w, 200, next)
}
