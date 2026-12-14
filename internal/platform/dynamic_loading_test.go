package platform

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes/fake"
)

func TestDynamicLoadingLeasesAndIdle(t *testing.T) {
	s := testServer(t)
	now := time.Now()
	d := newResource("ModelDeployment", "sample", s.namespace, map[string]any{"runtime": "vllm", "replicas": int64(0)})
	d.SetAnnotations(map[string]string{dynamicMode: "true", dynamicIdle: "60", dynamicReplicas: "2", dynamicLast: strconv.FormatInt(now.Add(-2*time.Minute).Unix(), 10)})
	if _, err := s.deployments.Create(context.Background(), d, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	release1, err := s.acquireDynamic(context.Background(), "sample")
	if err != nil {
		t.Fatal(err)
	}
	release2, err := s.acquireDynamic(context.Background(), "sample")
	if err != nil {
		t.Fatal(err)
	}
	d, err = s.deployments.Get(context.Background(), "sample", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if n, _, _ := unstructured.NestedInt64(d.Object, "spec", "replicas"); n != 2 {
		t.Fatalf("wanted 2 replicas, got %d", n)
	}
	if changed, err := suspendIdle(d, now.Add(2*time.Minute)); err != nil || changed {
		t.Fatalf("suspended active requests: %v %v", changed, err)
	}
	release1()
	d, _ = s.deployments.Get(context.Background(), "sample", metav1.GetOptions{})
	if changed, err := suspendIdle(d, now.Add(2*time.Minute)); err != nil || changed {
		t.Fatalf("suspended remaining request: %v %v", changed, err)
	}
	release2()
	d, _ = s.deployments.Get(context.Background(), "sample", metav1.GetOptions{})
	if changed, err := suspendIdle(d, now.Add(2*time.Minute)); err != nil || !changed {
		t.Fatalf("idle model not suspended: %v %v", changed, err)
	}
	if n, _, _ := unstructured.NestedInt64(d.Object, "spec", "replicas"); n != 0 {
		t.Fatalf("wanted zero replicas, got %d", n)
	}
}

func TestDynamicLoadingRejectsInvalidLeaseState(t *testing.T) {
	d := newResource("ModelDeployment", "sample", "lab", map[string]any{"replicas": int64(1)})
	d.SetAnnotations(map[string]string{dynamicMode: "true", dynamicIdle: "60", dynamicLast: "1", dynamicLeases: "invalid"})
	if changed, err := suspendIdle(d, time.Now()); err == nil || changed {
		t.Fatalf("invalid state should prevent suspension")
	}
}

func TestConfigureDynamicLoading(t *testing.T) {
	s := testServer(t)
	s.cluster = fake.NewSimpleClientset()
	if _, err := seedModel(s, "sample", "Sample", "org/model", "Q4", "image", "vllm", ""); err != nil {
		t.Fatal(err)
	}
	d := newResource("ModelDeployment", "sample", s.namespace, map[string]any{"runtime": "vllm", "replicas": int64(1)})
	if _, err := s.deployments.Create(context.Background(), d, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	call := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("PUT", "/", strings.NewReader(body))
		r.SetPathValue("id", "sample")
		w := httptest.NewRecorder()
		s.configureDynamicLoading(w, r)
		return w
	}
	if w := call(`{"enabled":true,"idleSeconds":30}`); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w := call(`{"enabled":true,"idleSeconds":60}`); w.Code != 200 {
		t.Fatalf("enable: %d %s", w.Code, w.Body)
	}
	d, _ = s.deployments.Get(context.Background(), "sample", metav1.GetOptions{})
	if !dynamicEnabled(d) || d.GetAnnotations()[dynamicReplicas] != "1" {
		t.Fatal("policy not persisted")
	}
	if w := call(`{"enabled":false}`); w.Code != 200 {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
}

func TestGatewayRoutesToColdModel(t *testing.T) {
	var c GatewayConfig
	_ = json.Unmarshal([]byte(gatewayTestConfig), &c)
	c.Clients[0].Models = []string{"pool"}
	c.Routes = map[string]GatewayRoute{"pool": {Targets: []string{"cold"}}}
	raw, _ := json.Marshal(c)
	h, err := WithGateway(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/catalog/ready":
			_, _ = w.Write([]byte(`[]`))
		case "/api/catalog/models":
			_, _ = w.Write([]byte(`[{"model":{"id":"cold"},"status":"SUSPENDED","dynamicLoading":true}]`))
		default:
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		}
	}), string(raw))
	if err != nil {
		t.Fatal(err)
	}
	w := gatewayCall(h, "01234567890123456789012345678901", strings.Replace(gatewayTestRequest, `"small"`, `"pool"`, 1))
	if w.Code != 200 || w.Header().Get("X-Inference-Target") != "cold" {
		t.Fatalf("status %d target %s", w.Code, w.Header().Get("X-Inference-Target"))
	}
}

func TestInferenceWakesSuspendedModelAndReleasesLease(t *testing.T) {
	s := testServer(t)
	if _, err := seedModel(s, "sample", "Sample", "org/model", "Q4", "image", "vllm", ""); err != nil {
		t.Fatal(err)
	}
	d := newResource("ModelDeployment", "sample", s.namespace, map[string]any{"runtime": "vllm", "replicas": int64(0), "artifactRef": "sample"})
	d.SetAnnotations(map[string]string{dynamicMode: "true", dynamicIdle: "60", dynamicReplicas: "1", dynamicLast: "1"})
	d.Object["status"] = map[string]any{"observedGeneration": int64(0), "conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}
	if _, err := s.deployments.Create(context.Background(), d, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	s.client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	})}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"sample","messages":[{"role":"user","content":"hi"}],"max_tokens":8}`))
	s.infer(w, r)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	d, _ = s.deployments.Get(context.Background(), "sample", metav1.GetOptions{})
	n, _, _ := unstructured.NestedInt64(d.Object, "spec", "replicas")
	if n != 1 {
		t.Fatalf("replicas: %d", n)
	}
	leases, err := readDynamicLeases(d.GetAnnotations(), time.Now())
	if err != nil || len(leases) != 0 {
		t.Fatalf("leases after response: %v %v", leases, err)
	}
}
