package apiserver

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/dynamicload"
	"inference.local/lab/internal/platform"
)

func TestProviderCompletionDistinguishesQuotaFromRateLimit(t *testing.T) {
	for _, tc := range []struct {
		name, upstream, message, retryAfter string
	}{
		{"quota", `{"error":{"type":"insufficient_quota","message":"private details"}}`, "model API quota is exhausted", ""},
		{"rate limit", `{"error":{"code":"rate_limit_exceeded","message":"private details"}}`, "model rate limit reached", "5"},
		{"invalid body", "not JSON", "model rate limit reached", "5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Retry-After": {"5"}},
				Body:       io.NopCloser(strings.NewReader(tc.upstream)),
			}
			w := httptest.NewRecorder()
			writeProviderCompletion(w, resp, "quick", true)
			if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), tc.message) ||
				strings.Contains(w.Body.String(), "private details") || w.Header().Get("Retry-After") != tc.retryAfter {
				t.Fatalf("unexpected response: %d %s %v", w.Code, w.Body, w.Header())
			}
		})
	}
}

func TestExternalModelUsesSharedCatalogAndCompletion(t *testing.T) {
	expectedKey := "test-server-key"
	upstream := func(r *http.Request) (*http.Response, error) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.URL.String() != platform.DefaultOpenAIURL || r.Header.Get("Authorization") != "Bearer "+expectedKey ||
			string(body["model"]) != `"provider-model"` || string(body["max_completion_tokens"]) != "20" ||
			body["max_tokens"] != nil || string(body["store"]) != "false" {
			t.Errorf("unexpected upstream request: %s %s", r.URL, body)
		}
		content := `{"model":"provider-model","system_fingerprint":"internal","choices":[{"message":{"content":"Hi"}}]}`
		if string(body["stream"]) == "true" {
			content = "data: {\"model\":\"provider-model\",\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\ndata: [DONE]\n\n"
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(content))}, nil
	}
	h := newHarness(t, withUpstream(upstream), withObjects(&corev1.Secret{ObjectMeta: meta(platform.OpenAISecret)}))

	if w := h.call("POST", "/api/admin/models", `{"id":"quick","name":"Quick","openAIModel":"provider-model"}`); w.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	if w := h.call("GET", "/api/catalog/ready", ""); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "quick") {
		t.Fatalf("ready without a key: %d %s", w.Code, w.Body)
	}
	if w := h.call("POST", "/api/admin/models/quick/artifact/prepare", "{}"); w.Code != http.StatusConflict {
		t.Fatalf("prepare returned %d", w.Code)
	}
	const settings = "/api/admin/providers/openai"
	if w := h.call("PATCH", settings, `{"allowPublic":true}`); w.Code != http.StatusBadRequest {
		t.Fatalf("enable public without key: %d %s", w.Code, w.Body)
	}
	if w := h.call("PATCH", settings, `{"apiKey":"test-server-key"}`); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"configured":true`) || strings.Contains(w.Body.String(), "test-server-key") {
		t.Fatalf("save key: %d %s", w.Code, w.Body)
	}
	if w := h.call("GET", settings, ""); w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(w.Body.String(), `"configured":true`) || strings.Contains(w.Body.String(), "test-server-key") {
		t.Fatalf("read settings: %d %s", w.Code, w.Body)
	}
	if w := h.call("GET", "/api/catalog/ready", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "quick") || strings.Contains(w.Body.String(), "provider-model") {
		t.Fatalf("ready catalog: %d %s", w.Code, w.Body)
	}

	public, err := Public(h.routes, "https://example.com", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	const prompt = `{"model":"quick","stream":true,"max_tokens":20,"messages":[{"role":"user","content":"Hi"}]}`
	if w := serve(public, "GET", "/api/catalog/ready", ""); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "quick") {
		t.Fatalf("public catalog: %d %s", w.Code, w.Body)
	}
	if w := serve(public, "POST", platform.ChatCompletionsPath, prompt); w.Code != http.StatusNotFound {
		t.Fatalf("public inference returned %d", w.Code)
	}
	if w := serve(public, "PATCH", settings, `{"allowPublic":true}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized settings update returned %d", w.Code)
	}

	if w := h.call("PATCH", settings, `{"allowPublic":true}`); w.Code != http.StatusOK {
		t.Fatalf("enable public: %d %s", w.Code, w.Body)
	}
	if w := serve(public, "GET", "/api/catalog/ready", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "quick") {
		t.Fatalf("public catalog after opt-in: %d %s", w.Code, w.Body)
	}
	// The public limiter allows a burst of two inference requests.
	if w := serve(public, "POST", platform.ChatCompletionsPath, prompt); w.Code != http.StatusOK || !w.Flushed ||
		!strings.Contains(w.Body.String(), `"model":"quick"`) || !strings.Contains(w.Body.String(), "data: [DONE]") ||
		strings.Contains(w.Body.String(), "provider-model") {
		t.Fatalf("stream: %d %s", w.Code, w.Body)
	}
	if w := h.call("PATCH", settings, `{"apiKey":"rotated-server-key"}`); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"allowPublic":true`) || strings.Contains(w.Body.String(), "rotated-server-key") {
		t.Fatalf("rotate key: %d %s", w.Code, w.Body)
	}
	expectedKey = "rotated-server-key"
	if w := h.call("POST", platform.ChatCompletionsPath, `{"model":"quick","max_completion_tokens":20,"messages":[{"role":"user","content":"Hi"}]}`); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"model":"quick"`) || strings.Contains(w.Body.String(), "system_fingerprint") {
		t.Fatalf("completion: %d %s", w.Code, w.Body)
	}
	if w := h.call("DELETE", settings, ""); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"configured":false`) || !strings.Contains(w.Body.String(), `"allowPublic":false`) {
		t.Fatalf("remove key: %d %s", w.Code, w.Body)
	}
	if w := h.call("POST", platform.ChatCompletionsPath, prompt); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("completion without key: %d %s", w.Code, w.Body)
	}
}

func TestPublicRejectsUnsafeRequests(t *testing.T) {
	if _, err := Public(http.NotFoundHandler(), "http://example.com", strings.Repeat("a", 64)); err == nil {
		t.Fatal("non-HTTPS origin accepted")
	}
	if _, err := Public(http.NotFoundHandler(), "https://example.com", "short"); err == nil {
		t.Fatal("weak admin key accepted")
	}
	public, err := Public(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }), "https://example.com", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	if w := serve(public, "GET", "/api/catalog/models", ""); w.Code != http.StatusNotFound {
		t.Fatalf("full catalog exposed: %d", w.Code)
	}
	if w := serve(public, "POST", platform.ChatCompletionsPath, `{"model":"m","stream":false,"max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("non-streaming public prompt: %d", w.Code)
	}
	r := httptest.NewRequest("GET", "/api/admin/models", nil)
	r.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 64))
	r.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	public.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("foreign origin: %d", w.Code)
	}
	r.Header.Del("Origin")
	w = httptest.NewRecorder()
	public.ServeHTTP(w, r)
	if w.Code != http.StatusTeapot {
		t.Fatalf("authorized admin: %d", w.Code)
	}
}

func TestConfigureDynamicLoading(t *testing.T) {
	replicas := int32(1)
	h := newHarness(t, withObjects(&v1alpha1.ModelDeployment{ObjectMeta: meta("sample"), Spec: v1alpha1.ModelDeploymentSpec{Runtime: v1alpha1.RuntimeVLLM, Replicas: &replicas}}))
	h.seedModel("sample", v1alpha1.RuntimeVLLM, "FP32")
	const path = "/api/admin/models/sample/dynamic-loading"
	if w := h.call("PUT", path, `{"enabled":true,"idleSeconds":30}`); w.Code != http.StatusBadRequest {
		t.Fatal(w.Code)
	}
	if w := h.call("PUT", path, `{"enabled":true,"idleSeconds":60}`); w.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", w.Code, w.Body)
	}
	md := &v1alpha1.ModelDeployment{}
	h.get("sample", md)
	if !dynamicload.Enabled(md) || md.Annotations[dynamicload.AnnotationReplicas] != "1" {
		t.Fatalf("policy not persisted: %v", md.Annotations)
	}
	if w := h.call("PUT", path, `{"enabled":false}`); w.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
}

func TestDynamicLoadingWaitsForGuideExperiments(t *testing.T) {
	replicas := int32(1)
	h := newHarness(t, withObjects(&v1alpha1.ModelDeployment{ObjectMeta: meta("sample"), Spec: v1alpha1.ModelDeploymentSpec{Runtime: v1alpha1.RuntimeVLLM, Replicas: &replicas}}))
	h.seedModel("sample", v1alpha1.RuntimeVLLM, "FP32")
	job, err := h.server.buildGuideJob("guide-0123456789abcdef", guideRequest{Route: routeDirect, Models: []string{"sample"}, Prompts: []string{"hi"}, Requests: 1, Concurrency: 1, MaxTokens: 8},
		[]guideTarget{{Model: platform.Model{ID: "sample"}, Deployment: map[string]any{"artifactRef": "sample"}}})
	if err != nil {
		t.Fatal(err)
	}
	h.create(job)
	if w := h.call("PUT", "/api/admin/models/sample/dynamic-loading", `{"enabled":true,"idleSeconds":60}`); w.Code != http.StatusConflict {
		t.Fatalf("enabled during experiment: %d %s", w.Code, w.Body)
	}
}

func TestInferenceWakesSuspendedModelAndReleasesLease(t *testing.T) {
	zero := int32(0)
	md := readyDeployment("sample", v1alpha1.ModelDeploymentSpec{Runtime: v1alpha1.RuntimeVLLM, Replicas: &zero, ArtifactRef: "sample"})
	md.Annotations = map[string]string{
		dynamicload.AnnotationEnabled: "true", dynamicload.AnnotationIdleSeconds: "60",
		dynamicload.AnnotationReplicas: "1", dynamicload.AnnotationLastUsed: "1",
	}
	h := newHarness(t, withObjects(md), withUpstream(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	}))
	h.seedModel("sample", v1alpha1.RuntimeVLLM, "FP32")

	w := h.call("POST", platform.ChatCompletionsPath, `{"model":"sample","messages":[{"role":"user","content":"hi"}],"max_tokens":8}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	got := &v1alpha1.ModelDeployment{}
	h.get("sample", got)
	if got.Spec.Replicas == nil || *got.Spec.Replicas != 1 {
		t.Fatalf("replicas: %v", got.Spec.Replicas)
	}
	if v := got.Annotations[dynamicload.AnnotationLeases]; v != "" && v != "{}" {
		t.Fatalf("leases after response: %q", v)
	}
	last, _ := strconv.ParseInt(got.Annotations[dynamicload.AnnotationLastUsed], 10, 64)
	if time.Since(time.Unix(last, 0)) > time.Minute {
		t.Fatalf("last use not recorded: %d", last)
	}
}
