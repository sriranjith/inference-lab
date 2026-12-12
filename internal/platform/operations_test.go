package platform

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestUpdateDeployment(t *testing.T) {
	s := testServer(t)
	_, _ = seedModel(s, "ops", "Ops", "org/model", "FP32", "image", "vllm", "")
	d := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "inference.local/v1alpha1", "kind": "ModelDeployment", "metadata": map[string]interface{}{"name": "ops", "namespace": "inference-lab"}, "spec": map[string]interface{}{"resources": map[string]interface{}{"cpu": "1", "memory": "1Gi"}}}}
	if _, err := s.deployments.Create(context.Background(), d, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("PATCH", "/", strings.NewReader(`{"cpu":"2","memory":"6Gi","replicas":1,"vllm":{"dtype":"float32","maxModelLen":1024,"maxNumSeqs":2,"kvCacheMiB":128,"ompThreads":2}}`))
	r.SetPathValue("id", "ops")
	w := httptest.NewRecorder()
	s.updateDeployment(w, r)
	if w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	got, err := s.deployments.Get(context.Background(), "ops", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	n, _, _ := unstructured.NestedInt64(got.Object, "spec", "vllm", "maxModelLen")
	mem, _, _ := unstructured.NestedString(got.Object, "spec", "resources", "memory")
	if n != 1024 || mem != "6Gi" {
		t.Fatalf("unexpected update: %v", got.Object)
	}
	r = httptest.NewRequest("PATCH", "/", strings.NewReader(`{"cpu":"2","memory":"6Gi","replicas":1,"vllm":{"dtype":"float32","maxModelLen":0,"maxNumSeqs":2,"kvCacheMiB":128,"ompThreads":2}}`))
	r.SetPathValue("id", "ops")
	w = httptest.NewRecorder()
	s.updateDeployment(w, r)
	if w.Code != 400 {
		t.Fatalf("invalid config: %d", w.Code)
	}
}
func TestRequestsAccountForInitAndOverhead(t *testing.T) {
	p := corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("100Mi")}}}}, InitContainers: []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m"), corev1.ResourceMemory: resource.MustParse("50Mi")}}}}, Overhead: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m")}}}
	r := podRequests(p)
	if r.cpu != 550 || r.mem != 100*1024*1024 {
		t.Fatalf("unexpected requests: %+v", r)
	}
}
func TestMetricsAggregation(t *testing.T) {
	in := "vllm:num_requests_running{engine=\"0\"} 2\nvllm:num_requests_running{engine=\"1\"} 3\nvllm:kv_cache_usage_perc{engine=\"0\"} 0.3\nvllm:kv_cache_usage_perc{engine=\"1\"} 0.4\nvllm:generation_tokens_total{model=\"m\"} 15\n"
	m, e := parseMetrics(strings.NewReader(in))
	if e != nil || m["requestsRunning"] != 5 || m["kvCacheUsage"] != .4 || m["generationTokens"] != 15 {
		t.Fatalf("metrics: %v %v", m, e)
	}
}
