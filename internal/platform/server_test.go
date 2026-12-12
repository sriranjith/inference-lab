package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"inference.local/lab/internal/inference"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
)

func testServer(t *testing.T) *server {
	t.Helper()
	dc := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		inference.ModelDeployment: "ModelDeploymentList",
		inference.ModelArtifact:   "ModelArtifactList",
		inference.Model:           "ModelList",
		inference.BenchmarkRun:    "BenchmarkRunList",
	})
	return &server{
		models:      dc.Resource(inference.Model).Namespace("inference-lab"),
		benchmarks:  dc.Resource(inference.BenchmarkRun).Namespace("inference-lab"),
		deployments: dc.Resource(inference.ModelDeployment).Namespace("inference-lab"),
		artifacts:   dc.Resource(inference.ModelArtifact).Namespace("inference-lab"),
		namespace:   "inference-lab",
		client:      http.DefaultClient,
	}
}

func TestRegisterAndDeployAreSeparate(t *testing.T) {
	s := testServer(t)
	routes := s.routes(http.NotFoundHandler())
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/admin/models", strings.NewReader(`{"id":"test-model","name":"Test","repository":"org/model","quantization":"Q4_K_M"}`))
	routes.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	state, _, err := s.status(r.Context(), "test-model")
	if err != nil || state != "NOT_DEPLOYED" {
		t.Fatalf("registration unexpectedly deployed: %s %v", state, err)
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/api/admin/models/test-model/deployment", bytes.NewBufferString(`{"cpu":"1","memory":"1Gi","replicas":1}`))
	routes.ServeHTTP(w, r)
	if w.Code != 409 {
		t.Fatalf("deploy without artifact: %d", w.Code)
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/api/admin/models/test-model/artifact/prepare", strings.NewReader(`{"revision":"main","filename":"model.gguf"}`))
	routes.ServeHTTP(w, r)
	if w.Code != 202 {
		t.Fatalf("prepare: %d %s", w.Code, w.Body)
	}
	art, err := s.artifacts.Get(context.Background(), "test-model", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_ = unstructured.SetNestedMap(art.Object, map[string]interface{}{"phase": "READY", "observedGeneration": int64(0), "path": "artifacts/test/model.gguf"}, "status")
	if _, err = s.artifacts.Update(context.Background(), art, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/api/admin/models/test-model/deployment", bytes.NewBufferString(`{"cpu":"1","memory":"1Gi","replicas":1}`))
	routes.ServeHTTP(w, r)
	if w.Code != 202 {
		t.Fatalf("deploy: %d %s", w.Code, w.Body)
	}
	state, obj, err := s.status(r.Context(), "test-model")
	if err != nil || state != "DEPLOYING" || obj == nil {
		t.Fatalf("deployment state %s %v", state, err)
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/api/admin/models/test-model/deployment", bytes.NewBufferString(`{"cpu":"1","memory":"1Gi","replicas":1}`))
	routes.ServeHTTP(w, r)
	if w.Code != 409 {
		t.Fatalf("duplicate deployment: %d", w.Code)
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest("DELETE", "/api/admin/models/test-model/deployment", nil)
	routes.ServeHTTP(w, r)
	if w.Code != 202 {
		t.Fatalf("delete: %d", w.Code)
	}
	if _, err = s.get(r.Context(), "test-model"); err != nil {
		t.Fatalf("deleting deployment removed catalog: %v", err)
	}
}
func TestRejectsInvalidModelAndUnavailableInference(t *testing.T) {
	s := testServer(t)
	w := httptest.NewRecorder()
	s.register(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"id":"INVALID","name":"X","repository":"x","quantization":"Q4"}`)))
	if w.Code != 400 {
		t.Fatalf("invalid id: %d", w.Code)
	}
	w = httptest.NewRecorder()
	s.infer(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"model":"missing"}`)))
	if w.Code != 404 {
		t.Fatalf("missing model: %d", w.Code)
	}
	var body map[string]any
	if json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatal("expected JSON error")
	}
}
func TestVLLMRequiresSnapshotArtifact(t *testing.T) {
	s := testServer(t)
	_, err := seedModel(s, "vllm-model", "vLLM", "org/model", "FP32", "image", "vllm", "")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"revision":"main"}`))
	r.SetPathValue("id", "vllm-model")
	w := httptest.NewRecorder()
	s.prepareArtifact(w, r)
	if w.Code != 202 {
		t.Fatalf("prepare: %d %s", w.Code, w.Body)
	}
	a, err := s.artifacts.Get(context.Background(), "vllm-model", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	format, _, _ := unstructured.NestedString(a.Object, "spec", "format")
	if format != "huggingface-snapshot" {
		t.Fatal(format)
	}
	_ = unstructured.SetNestedMap(a.Object, map[string]interface{}{"phase": "READY", "observedGeneration": int64(0), "path": "artifacts/test/snapshot"}, "status")
	if _, err = s.artifacts.Update(context.Background(), a, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest("POST", "/", strings.NewReader(`{"cpu":"2","memory":"4Gi","replicas":1}`))
	r.SetPathValue("id", "vllm-model")
	w = httptest.NewRecorder()
	s.deployment(w, r)
	if w.Code != 202 {
		t.Fatalf("deploy: %d %s", w.Code, w.Body)
	}
	d, err := s.deployments.Get(context.Background(), "vllm-model", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	runtime, _, _ := unstructured.NestedString(d.Object, "spec", "runtime")
	if runtime != "vllm" {
		t.Fatal(runtime)
	}
}

func seedModel(s *server, values ...string) (int, error) {
	m := model{ID: values[0], Name: values[1], Repository: values[2], Quantization: values[3], Image: values[4], Runtime: values[5], Description: values[6]}
	_, err := s.models.Create(context.Background(), modelResource(m, "inference-lab"), metav1.CreateOptions{})
	return 1, err
}
