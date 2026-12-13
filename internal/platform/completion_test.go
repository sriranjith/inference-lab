package platform

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestOpenAICompletionDistinguishesQuotaFromRateLimit(t *testing.T) {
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
			writeOpenAICompletion(w, resp, "quick", true)
			if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), tc.message) ||
				strings.Contains(w.Body.String(), "private details") || w.Header().Get("Retry-After") != tc.retryAfter {
				t.Fatalf("unexpected response: %d %s %v", w.Code, w.Body, w.Header())
			}
		})
	}
}

func TestOpenAIModelUsesSharedCatalogAndCompletion(t *testing.T) {
	s := testServer(t)
	s.cluster = fake.NewSimpleClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: openAISecret, Namespace: s.namespace}})
	routes := s.routes(http.NotFoundHandler())
	request := func(handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		return request(routes, method, path, body)
	}
	if w := call("POST", "/api/admin/models", `{"id":"quick","name":"Quick","openAIModel":"provider-model"}`); w.Code != 201 {
		t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	if w := call("GET", "/api/catalog/ready", ""); w.Code != 200 || strings.Contains(w.Body.String(), "quick") {
		t.Fatalf("ready without a key: %d %s", w.Code, w.Body)
	}
	if w := call("POST", "/api/admin/models/quick/artifact/prepare", "{}"); w.Code != 409 {
		t.Fatalf("prepare returned %d", w.Code)
	}
	settingsPath := "/api/admin/providers/openai"
	if w := call("PATCH", settingsPath, `{"allowPublic":true}`); w.Code != 400 {
		t.Fatalf("enable public without key: %d %s", w.Code, w.Body)
	}
	if w := call("PATCH", settingsPath, `{"apiKey":"test-server-key"}`); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"configured":true`) || strings.Contains(w.Body.String(), "test-server-key") {
		t.Fatalf("save key: %d %s", w.Code, w.Body)
	}
	if w := call("GET", settingsPath, ""); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"configured":true`) || strings.Contains(w.Body.String(), "test-server-key") {
		t.Fatalf("read settings: %d %s", w.Code, w.Body)
	}
	if w := call("GET", "/api/catalog/ready", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "quick") || strings.Contains(w.Body.String(), "provider-model") {
		t.Fatalf("ready catalog: %d %s", w.Code, w.Body)
	}

	public, err := PublicHandler(routes, "https://example.com", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	const prompt = `{"model":"quick","stream":true,"max_tokens":20,"messages":[{"role":"user","content":"Hi"}]}`
	if w := request(public, "GET", "/api/catalog/ready", ""); w.Code != 200 || strings.Contains(w.Body.String(), "quick") {
		t.Fatalf("public catalog: %d %s", w.Code, w.Body)
	}
	if w := request(public, "POST", chatCompletionsPath, prompt); w.Code != 404 {
		t.Fatalf("public inference returned %d", w.Code)
	}
	if w := request(public, "PATCH", settingsPath, `{"allowPublic":true}`); w.Code != 401 {
		t.Fatalf("unauthorized settings update returned %d", w.Code)
	}

	expectedKey := "test-server-key"
	s.client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if r.URL.String() != openAIChatURL || r.Header.Get("Authorization") != "Bearer "+expectedKey ||
			string(body["model"]) != `"provider-model"` || string(body["max_completion_tokens"]) != "20" ||
			body["max_tokens"] != nil || string(body["store"]) != "false" {
			t.Fatalf("unexpected upstream request: %s %s", r.URL, body)
		}
		upstream := `{"model":"provider-model","system_fingerprint":"internal","choices":[{"message":{"content":"Hi"}}]}`
		if string(body["stream"]) == "true" {
			upstream = "data: {\"model\":\"provider-model\",\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\ndata: [DONE]\n\n"
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(upstream))}, nil
	})}
	if w := call("PATCH", settingsPath, `{"allowPublic":true}`); w.Code != 200 {
		t.Fatalf("enable public: %d %s", w.Code, w.Body)
	}
	if w := request(public, "GET", "/api/catalog/ready", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "quick") {
		t.Fatalf("public catalog after opt-in: %d %s", w.Code, w.Body)
	}
	if w := request(public, "POST", chatCompletionsPath, prompt); w.Code != 200 || !w.Flushed ||
		!strings.Contains(w.Body.String(), `"model":"quick"`) || !strings.Contains(w.Body.String(), "data: [DONE]") ||
		strings.Contains(w.Body.String(), "provider-model") {
		t.Fatalf("stream: %d %s", w.Code, w.Body)
	}
	if w := call("PATCH", settingsPath, `{"apiKey":"rotated-server-key"}`); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"allowPublic":true`) || strings.Contains(w.Body.String(), "rotated-server-key") {
		t.Fatalf("rotate key: %d %s", w.Code, w.Body)
	}
	expectedKey = "rotated-server-key"
	if w := call("POST", chatCompletionsPath, `{"model":"quick","max_completion_tokens":20,"messages":[{"role":"user","content":"Hi"}]}`); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"model":"quick"`) || strings.Contains(w.Body.String(), "system_fingerprint") {
		t.Fatalf("completion: %d %s", w.Code, w.Body)
	}
	if w := call("DELETE", settingsPath, ""); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"configured":false`) || !strings.Contains(w.Body.String(), `"allowPublic":false`) {
		t.Fatalf("remove key: %d %s", w.Code, w.Body)
	}
	if w := call("POST", chatCompletionsPath, prompt); w.Code != 503 {
		t.Fatalf("completion without key: %d %s", w.Code, w.Body)
	}
}

func TestOpenAIBenchmarkRecordsReportedUsage(t *testing.T) {
	s := testServer(t)
	s.cluster = fake.NewSimpleClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: openAISecret, Namespace: s.namespace},
		Data:       map[string][]byte{"api-key": []byte("test-server-key")},
	})
	store, err := OpenBenchmarkStore(t.Context(), filepath.Join(t.TempDir(), "benchmarks.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s.benchmarks = store
	s.client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.URL.String() != openAIChatURL || body["temperature"] != nil ||
			string(body["max_completion_tokens"]) != "20" || string(body["stream_options"]) != `{"include_usage":true}` {
			t.Errorf("unexpected benchmark request: %s %s", r.URL, body)
		}
		stream := "data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\n" +
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":2,\"prompt_tokens_details\":{\"cached_tokens\":4}}}\n\n" +
			"data: [DONE]\n\n"
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(stream))}, nil
	})}
	routes := s.routes(http.NotFoundHandler())
	w := httptest.NewRecorder()
	routes.ServeHTTP(w, httptest.NewRequest("POST", "/api/admin/models", strings.NewReader(`{"id":"quick","name":"Quick","openAIModel":"provider-model"}`)))
	if w.Code != 201 {
		t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	routes.ServeHTTP(w, httptest.NewRequest("POST", "/api/admin/benchmarks", strings.NewReader(`{"model":"quick","requests":2,"concurrency":1,"maxTokens":20,"prompt":"Hi"}`)))
	if w.Code != 201 || !strings.Contains(w.Body.String(), `"successes":2`) ||
		!strings.Contains(w.Body.String(), `"cachedTokens":{"total":8,"samples":2}`) {
		t.Fatalf("benchmark: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	routes.ServeHTTP(w, httptest.NewRequest("GET", "/api/admin/benchmarks", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"model":"quick"`) {
		t.Fatalf("history: %d %s", w.Code, w.Body)
	}
}
