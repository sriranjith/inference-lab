package platform

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func modelCall(s *server, method, id, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/", strings.NewReader(body))
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	s.manageModel(w, r)
	return w
}
func TestModelLifecycle(t *testing.T) {
	s := testServer(t)
	_, err := seedModel(s, "sample", "Original", "org/model", "Q4", "image", "llama-cpp", "initial")
	if err != nil {
		t.Fatal(err)
	}
	a := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "inference.local/v1alpha1", "kind": "ModelArtifact", "metadata": map[string]interface{}{"name": "sample", "namespace": "inference-lab"}}}
	if _, err = s.artifacts.Create(context.Background(), a, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	d := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "inference.local/v1alpha1", "kind": "ModelDeployment", "metadata": map[string]interface{}{"name": "different-id", "namespace": "inference-lab"}, "spec": map[string]interface{}{"artifactRef": "sample"}}}
	if _, err = s.deployments.Create(context.Background(), d, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if w := modelCall(s, "PATCH", "sample", `{"name":"Updated","description":"edited"}`); w.Code != 200 {
		t.Fatalf("metadata update: %d %s", w.Code, w.Body)
	}
	if w := modelCall(s, "PATCH", "sample", `{"repository":"other/model"}`); w.Code != 409 {
		t.Fatalf("source with deployment: %d %s", w.Code, w.Body)
	}
	if w := modelCall(s, "DELETE", "sample", ``); w.Code != 409 {
		t.Fatalf("delete with deployment: %d %s", w.Code, w.Body)
	}
	if err = s.deployments.Delete(context.Background(), "different-id", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if w := modelCall(s, "PATCH", "sample", `{"repository":"other/model"}`); w.Code != 409 {
		t.Fatalf("source with artifact: %d %s", w.Code, w.Body)
	}
	if w := modelCall(s, "DELETE", "sample", ``); w.Code != 409 {
		t.Fatalf("delete with artifact: %d %s", w.Code, w.Body)
	}
	if err = s.artifacts.Delete(context.Background(), "sample", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if w := modelCall(s, "PATCH", "sample", `{"repository":"other/model"}`); w.Code != 200 {
		t.Fatalf("source update: %d %s", w.Code, w.Body)
	}
	if w := modelCall(s, "DELETE", "sample", ``); w.Code != 200 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if w := modelCall(s, "GET", "sample", ``); w.Code != 404 {
		t.Fatalf("deleted model: %d", w.Code)
	}
}
func TestModelEditRejectsInvalidChanges(t *testing.T) {
	s := testServer(t)
	_, _ = seedModel(s, "sample", "Original", "org/model", "Q4", "image", "llama-cpp", "initial")
	if w := modelCall(s, "PATCH", "sample", `{"name":" "}`); w.Code != 400 {
		t.Fatalf("blank name: %d", w.Code)
	}
	if w := modelCall(s, "PATCH", "sample", `{"runtime":"sglang"}`); w.Code != 400 {
		t.Fatalf("unsupported runtime: %d", w.Code)
	}
}
