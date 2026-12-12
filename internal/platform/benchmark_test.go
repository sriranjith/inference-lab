package platform

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestBenchmarkStreamingAndPersistence(t *testing.T) {
	s := testServer(t)
	_, err := seedModel(s, "bench", "Bench", "org/model", "Q4", "image", "llama-cpp", "")
	if err != nil {
		t.Fatal(err)
	}
	d := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "inference.local/v1alpha1", "kind": "ModelDeployment", "metadata": map[string]interface{}{"name": "bench", "namespace": "inference-lab"}, "spec": map[string]interface{}{"image": "image"}, "status": map[string]interface{}{"observedGeneration": int64(0), "conditions": []interface{}{map[string]interface{}{"type": "Ready", "status": "True"}}}}}
	if _, err = s.deployments.Create(context.Background(), d, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	s.client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"completion_tokens\":1}}\n\ndata: [DONE]\n\n"))}, nil
	})}
	w := httptest.NewRecorder()
	s.benchmark(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"model":"bench","requests":2,"concurrency":1,"maxTokens":8,"prompt":"hello"}`)))
	if w.Code != 201 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `"successes":2`) {
		t.Fatal(w.Body.String())
	}
	w = httptest.NewRecorder()
	s.benchmarkHistory(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"model":"bench"`) {
		t.Fatal(w.Body.String())
	}
}
