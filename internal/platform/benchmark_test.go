package platform

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestBenchmarkStreamingAndPersistence(t *testing.T) {
	s := testServer(t)
	path := filepath.Join(t.TempDir(), "benchmarks.sqlite")
	store, err := OpenBenchmarkStore(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s.benchmarks = store
	_, err = seedModel(s, "bench", "Bench", "org/model", "Q4", "image", "llama-cpp", "")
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
	s.benchmark(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"model":"bench","requests":2,"concurrency":1,"maxTokens":8,"prompt":"hello","experimentId":"exp-1","experimentName":"Concurrency"}`)))
	if w.Code != 201 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `"successes":2`) {
		t.Fatal(w.Body.String())
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenBenchmarkStore(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	s.benchmarks = reopened
	w = httptest.NewRecorder()
	s.benchmarkHistory(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"model":"bench"`) || !strings.Contains(w.Body.String(), `"experimentId":"exp-1"`) || !strings.Contains(w.Body.String(), `"experimentName":"Concurrency"`) {
		t.Fatal(w.Body.String())
	}
}

func TestBenchmarkGatewayRouteDoesNotPersistCredential(t *testing.T) {
	s := testServer(t)
	store, err := OpenBenchmarkStore(t.Context(), filepath.Join(t.TempDir(), "benchmarks.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s.benchmarks = store
	_, err = seedModel(s, "bench", "Bench", "org/model", "Q4", "image", "llama-cpp", "")
	if err != nil {
		t.Fatal(err)
	}
	d := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "inference.local/v1alpha1", "kind": "ModelDeployment", "metadata": map[string]interface{}{"name": "bench", "namespace": "inference-lab"}, "spec": map[string]interface{}{"image": "image"}, "status": map[string]interface{}{"observedGeneration": int64(0), "conditions": []interface{}{map[string]interface{}{"type": "Ready", "status": "True"}}}}}
	if _, err = s.deployments.Create(context.Background(), d, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	const key = "secret-test-only"
	s.client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "platform-api.inference-lab.svc.cluster.local:8080" || r.Header.Get("Authorization") != "Bearer "+key {
			t.Errorf("incorrect gateway route")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\ndata: [DONE]\n\n"))}, nil
	})}
	w := httptest.NewRecorder()
	s.benchmark(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"model":"bench","requests":1,"concurrency":1,"maxTokens":8,"prompt":"hi","route":"gateway","gatewayKey":"secret-test-only"}`)))
	if w.Code != 201 || strings.Contains(w.Body.String(), key) || !strings.Contains(w.Body.String(), `"route":"gateway"`) {
		t.Fatalf("report: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	s.benchmarkHistory(w, httptest.NewRequest("GET", "/", nil))
	if strings.Contains(w.Body.String(), key) {
		t.Fatal("credential stored in history")
	}
}
