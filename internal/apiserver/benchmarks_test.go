package apiserver

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/platform"
)

func TestBenchmarkStreamingAndPersistence(t *testing.T) {
	h := newHarness(t, withBenchmarks(t),
		withObjects(readyDeployment("bench", v1alpha1.ModelDeploymentSpec{Image: "image"})),
		withUpstream(func(*http.Request) (*http.Response, error) {
			return eventStream("data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"completion_tokens\":1}}\n\ndata: [DONE]\n\n"), nil
		}))
	h.seedModel("bench", v1alpha1.RuntimeLlamaCPP, "Q4")
	w := h.call("POST", "/api/admin/benchmarks", `{"model":"bench","requests":2,"concurrency":1,"maxTokens":8,"prompt":"hello","experimentId":"exp-1","experimentName":"Concurrency"}`)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"successes":2`) || !strings.Contains(w.Body.String(), `"runtimeImage":"image"`) {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	w = h.call("GET", "/api/admin/benchmarks", "")
	for _, want := range []string{`"model":"bench"`, `"experimentId":"exp-1"`, `"experimentName":"Concurrency"`} {
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("history missing %s: %s", want, w.Body)
		}
	}
}

func TestBenchmarkGatewayRouteDoesNotPersistCredential(t *testing.T) {
	const key = "secret-test-only"
	h := newHarness(t, withBenchmarks(t),
		withObjects(readyDeployment("bench", v1alpha1.ModelDeploymentSpec{Image: "image"})),
		withUpstream(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "platform-api.inference-lab.svc.cluster.local:8080" || r.Header.Get("Authorization") != "Bearer "+key {
				t.Errorf("incorrect gateway route: %s", r.URL)
			}
			return eventStream("data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\ndata: [DONE]\n\n"), nil
		}))
	h.seedModel("bench", v1alpha1.RuntimeLlamaCPP, "Q4")
	w := h.call("POST", "/api/admin/benchmarks", `{"model":"bench","requests":1,"concurrency":1,"maxTokens":8,"prompt":"hi","route":"gateway","gatewayKey":"`+key+`"}`)
	if w.Code != http.StatusCreated || strings.Contains(w.Body.String(), key) || !strings.Contains(w.Body.String(), `"route":"gateway"`) {
		t.Fatalf("report: %d %s", w.Code, w.Body)
	}
	if w := h.call("GET", "/api/admin/benchmarks", ""); strings.Contains(w.Body.String(), key) {
		t.Fatal("credential stored in history")
	}
}

func TestExternalBenchmarkRecordsReportedUsage(t *testing.T) {
	h := newHarness(t, withBenchmarks(t),
		withObjects(&corev1.Secret{ObjectMeta: meta(platform.OpenAISecret), Data: map[string][]byte{"api-key": []byte("test-server-key")}}),
		withUpstream(func(r *http.Request) (*http.Response, error) {
			var body map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if r.URL.String() != platform.DefaultOpenAIURL || body["temperature"] != nil ||
				string(body["max_completion_tokens"]) != "20" || string(body["stream_options"]) != `{"include_usage":true}` {
				t.Errorf("unexpected benchmark request: %s %s", r.URL, body)
			}
			return eventStream("data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\n" +
				"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":2,\"prompt_tokens_details\":{\"cached_tokens\":4}}}\n\n" +
				"data: [DONE]\n\n"), nil
		}))
	if w := h.call("POST", "/api/admin/models", `{"id":"quick","name":"Quick","openAIModel":"provider-model"}`); w.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	w := h.call("POST", "/api/admin/benchmarks", `{"model":"quick","requests":2,"concurrency":1,"maxTokens":20,"prompt":"Hi"}`)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"successes":2`) ||
		!strings.Contains(w.Body.String(), `"cachedTokens":{"total":8,"samples":2}`) {
		t.Fatalf("benchmark: %d %s", w.Code, w.Body)
	}
	if w := h.call("GET", "/api/admin/benchmarks", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"model":"quick"`) {
		t.Fatalf("history: %d %s", w.Code, w.Body)
	}
}

func TestGuideExperimentLifecycle(t *testing.T) {
	h := newHarness(t, withObjects(readyDeployment("ready", v1alpha1.ModelDeploymentSpec{Runtime: v1alpha1.RuntimeVLLM, ArtifactRef: "ready"})))
	h.seedModel("ready", v1alpha1.RuntimeVLLM, "FP32")
	w := h.call("POST", "/api/admin/guidellm", `{"models":["ready"],"prompts":["hello"],"requests":5,"concurrency":1,"maxTokens":8}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("create %d: %s", w.Code, w.Body)
	}
	var exp guideExperiment
	if err := json.Unmarshal(w.Body.Bytes(), &exp); err != nil {
		t.Fatal(err)
	}
	job := &batchv1.Job{}
	h.get(exp.ID, job)
	pod := job.Spec.Template.Spec
	if len(pod.InitContainers) != 1 || len(pod.Containers) != 1 {
		t.Fatal("unexpected sequential job structure")
	}
	if !strings.Contains(strings.Join(pod.Containers[0].Args, " "), `"split":"train"`) {
		t.Fatal("dataset split missing")
	}
	dir := filepath.Join(h.options.GuideDir, exp.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "0.json"), []byte(`{"benchmarks":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := h.call("GET", "/api/admin/guidellm/"+exp.ID+"/results/0", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "benchmarks") {
		t.Fatalf("result %d: %s", w.Code, w.Body)
	}
	if w := h.call("GET", "/api/admin/guidellm/"+exp.ID+"/results/1", ""); w.Code != http.StatusNotFound {
		t.Fatalf("out of range result: %d", w.Code)
	}
	if w := h.call("GET", "/api/admin/guidellm", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), exp.ID) {
		t.Fatalf("list %d: %s", w.Code, w.Body)
	}
	if w := h.call("DELETE", "/api/admin/guidellm/"+exp.ID, ""); w.Code != http.StatusOK {
		t.Fatalf("cancel %d: %s", w.Code, w.Body)
	}
	if w := h.call("GET", "/api/admin/guidellm/"+exp.ID, ""); !strings.Contains(w.Body.String(), `"status":"CANCELLED"`) {
		t.Fatal(w.Body.String())
	}
	if w := h.call("DELETE", "/api/admin/guidellm/"+exp.ID, ""); w.Code != http.StatusConflict {
		t.Fatalf("second cancel: %d", w.Code)
	}
	if w := h.call("GET", "/api/admin/guidellm/not-an-experiment", ""); w.Code != http.StatusNotFound {
		t.Fatalf("invalid id: %d", w.Code)
	}
}

func TestGuideJobRunsTargetsSequentially(t *testing.T) {
	h := newHarness(t)
	req := guideRequest{Route: routeDirect, Models: []string{"first", "second"}, Prompts: []string{"a", "b"}, Requests: 5, Concurrency: 2, MaxTokens: 16}
	targets := []guideTarget{
		{Model: platform.Model{ID: "first"}, Deployment: map[string]any{"artifactRef": "first"}},
		{Model: platform.Model{ID: "second"}, Deployment: map[string]any{"artifactRef": "second"}},
	}
	job, err := h.server.buildGuideJob("guide-0123456789abcdef", req, targets)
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
	h := newHarness(t)
	req := guideRequest{Models: []string{"first"}, Prompts: []string{"hi"}, Requests: 1, Concurrency: 1, MaxTokens: 8, Route: routeGateway}
	job, err := h.server.buildGuideJob("guide-0123456789abcdef", req, []guideTarget{{Model: platform.Model{ID: "first"}, Deployment: map[string]any{"artifactRef": "first"}}})
	if err != nil {
		t.Fatal(err)
	}
	c := job.Spec.Template.Spec.Containers[0]
	if len(c.Command) != 3 || !strings.Contains(strings.Join(c.Args, " "), "127.0.0.1:18080") {
		t.Fatal("gateway proxy not configured")
	}
	found := false
	for _, e := range c.Env {
		if e.Name == "GUIDE_GATEWAY_KEY" && e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil && e.ValueFrom.SecretKeyRef.Name == guideGatewaySecret {
			found = true
		}
		if e.Name == "GUIDE_GATEWAY_HOST" && e.Value != "platform-api.inference-lab.svc.cluster.local:8080" {
			t.Fatalf("gateway host %q", e.Value)
		}
	}
	if !found {
		t.Fatal("gateway key must use Secret reference")
	}
}

func TestKubernetesResourceBrowser(t *testing.T) {
	var lists []string
	h := newHarness(t, withNamespace("lab"),
		withObjects(&v1alpha1.Model{ObjectMeta: metav1.ObjectMeta{Name: "local", Namespace: "lab"}}, &v1alpha1.Model{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "elsewhere"}}),
		withInterceptor(interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			o := &client.ListOptions{}
			o.ApplyOptions(opts)
			lists = append(lists, o.Namespace)
			return c.List(ctx, list, opts...)
		}}))
	w := h.call("GET", "/api/admin/kubernetes/models", "")
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	var result struct {
		Namespace string                      `json:"namespace"`
		Items     []unstructured.Unstructured `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Namespace != "lab" || len(result.Items) != 1 || result.Items[0].GetName() != "local" {
		t.Fatalf("unexpected response: %+v", result)
	}
	if len(lists) != 1 || lists[0] != "lab" {
		t.Fatalf("unexpected list calls: %v", lists)
	}
	if w := h.call("GET", "/api/admin/kubernetes/configmaps", ""); w.Code != http.StatusNotFound {
		t.Fatalf("unsupported resources should be unavailable: %d", w.Code)
	}
	if len(lists) != 1 {
		t.Fatal("unsupported resource reached Kubernetes")
	}
}

func TestKubernetesSecretsExposeOnlySafeMetadata(t *testing.T) {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "credentials", Namespace: "lab", Annotations: map[string]string{"leak": "annotation-private"}},
		Data:       map[string][]byte{"key": []byte("encoded-private")},
		StringData: map[string]string{"key": "plain-private"},
	}
	h := newHarness(t, withNamespace("lab"), withObjects(secret))
	w := h.call("GET", "/api/admin/kubernetes/secrets", "")
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "credentials") || strings.Contains(body, "private") ||
		strings.Contains(body, "stringData") || strings.Contains(body, "annotations") {
		t.Fatalf("unexpected secret response: %d %s", w.Code, body)
	}
}
