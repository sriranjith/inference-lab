package platform

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes/fake"
)

func TestGuideExperimentLifecycle(t *testing.T) {
	s := testServer(t)
	s.cluster = fake.NewSimpleClientset()
	s.guideDir = t.TempDir()
	_, err := seedModel(s, "ready", "Ready", "org/model", "FP32", "image", "vllm", "")
	if err != nil {
		t.Fatal(err)
	}
	d := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "inference.local/v1alpha1", "kind": "ModelDeployment", "metadata": map[string]any{"name": "ready", "namespace": "inference-lab"}, "spec": map[string]any{"runtime": "vllm", "artifactRef": "ready"}, "status": map[string]any{"observedGeneration": int64(0), "conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}}}
	if _, err = s.deployments.Create(context.Background(), d, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	routes := s.routes(http.NotFoundHandler())
	w := httptest.NewRecorder()
	routes.ServeHTTP(w, httptest.NewRequest("POST", "/api/admin/guidellm", strings.NewReader(`{"models":["ready"],"prompts":["hello"],"requests":5,"concurrency":1,"maxTokens":8}`)))
	if w.Code != 202 {
		t.Fatalf("create %d: %s", w.Code, w.Body)
	}
	var exp guideExperiment
	if err = json.Unmarshal(w.Body.Bytes(), &exp); err != nil {
		t.Fatal(err)
	}
	job, err := s.cluster.BatchV1().Jobs(s.namespace).Get(context.Background(), exp.ID, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(job.Spec.Template.Spec.InitContainers) != 1 || len(job.Spec.Template.Spec.Containers) != 1 {
		t.Fatal("unexpected sequential job structure")
	}
	if !strings.Contains(strings.Join(job.Spec.Template.Spec.Containers[0].Args, " "), `"split":"train"`) {
		t.Fatal("dataset split missing")
	}
	dir := filepath.Join(s.guideDir, exp.ID)
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "0.json"), []byte(`{"benchmarks":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	routes.ServeHTTP(w, httptest.NewRequest("GET", "/api/admin/guidellm/"+exp.ID+"/results/0", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "benchmarks") {
		t.Fatalf("result %d: %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	routes.ServeHTTP(w, httptest.NewRequest("DELETE", "/api/admin/guidellm/"+exp.ID, nil))
	if w.Code != 200 {
		t.Fatalf("cancel %d: %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	routes.ServeHTTP(w, httptest.NewRequest("GET", "/api/admin/guidellm/"+exp.ID, nil))
	if !strings.Contains(w.Body.String(), `"status":"CANCELLED"`) {
		t.Fatal(w.Body.String())
	}
}

func TestGuideJobRunsTargetsSequentially(t *testing.T) {
	s := testServer(t)
	req := guideRequest{Models: []string{"first", "second"}, Prompts: []string{"a", "b"}, Requests: 5, Concurrency: 2, MaxTokens: 16}
	targets := []guideTarget{
		{Model: model{ID: "first"}, Deployment: map[string]any{"artifactRef": "first"}},
		{Model: model{ID: "second"}, Deployment: map[string]any{"artifactRef": "second"}},
	}
	job, err := s.buildGuideJob("guide-0123456789abcdef", req, targets)
	if err != nil {
		t.Fatal(err)
	}
	pod := job.Spec.Template.Spec
	if len(pod.InitContainers) != 2 || len(pod.Containers) != 1 || pod.InitContainers[1].Name != "model-0" {
		t.Fatalf("targets are not sequential: %+v", pod)
	}
	if !strings.Contains(strings.Join(pod.Containers[0].Args, " "), "second.inference-lab.svc.cluster.local") {
		t.Fatal("second target missing")
	}
	if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		t.Fatal("benchmark pod must not have API credentials")
	}
}

func TestGuideGatewayUsesSecretReference(t *testing.T) {
	s := testServer(t)
	req := guideRequest{Models: []string{"first"}, Prompts: []string{"hi"}, Requests: 1, Concurrency: 1, MaxTokens: 8, Route: "gateway"}
	targets := []guideTarget{{Model: model{ID: "first"}, Deployment: map[string]any{"artifactRef": "first"}}}
	job, err := s.buildGuideJob("guide-0123456789abcdef", req, targets)
	if err != nil {
		t.Fatal(err)
	}
	c := job.Spec.Template.Spec.Containers[0]
	if len(c.Command) != 3 || !strings.Contains(strings.Join(c.Args, " "), "127.0.0.1:18080") {
		t.Fatal("gateway proxy not configured")
	}
	found := false
	for _, e := range c.Env {
		if e.Name == "GUIDE_GATEWAY_KEY" && e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil && e.ValueFrom.SecretKeyRef.Name == "inference-gateway-benchmark" {
			found = true
		}
	}
	if !found {
		t.Fatal("gateway key must use Secret reference")
	}
}
