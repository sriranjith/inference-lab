package platform

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const gatewayTestConfig = `{"aliases":{"small":"target"},"clients":[{"id":"app","apiKey":"01234567890123456789012345678901","models":["small"],"requestsPerMinute":60,"estimatedTokensPerMinute":10000,"maxInputBytes":1000,"maxOutputTokens":100,"maxConcurrent":1,"timeoutSeconds":1}]}`
const gatewayTestRequest = `{"model":"small","messages":[{"role":"user","content":"Hello"}],"max_tokens":10,"stream":true}`

func gatewayCall(h http.Handler, key, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/gateway/v1/chat/completions", strings.NewReader(body))
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestGatewayAuthRoutingAndUsage(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != chatCompletionsPath || r.Header.Get("Authorization") != "" {
			t.Errorf("bad forwarded request")
		}
		var p map[string]any
		_ = json.NewDecoder(r.Body).Decode(&p)
		if p["model"] != "target" {
			t.Errorf("alias not resolved: %v", p)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":4}}\n\ndata: [DONE]\n\n"))
		w.(http.Flusher).Flush()
	})
	h, err := WithGateway(inner, gatewayTestConfig)
	if err != nil {
		t.Fatal(err)
	}
	if w := gatewayCall(h, "wrong", gatewayTestRequest); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := gatewayCall(h, "01234567890123456789012345678901", strings.Replace(gatewayTestRequest, `"small"`, `"other"`, 1)); w.Code != 403 {
		t.Fatal(w.Code)
	}
	w := gatewayCall(h, "01234567890123456789012345678901", gatewayTestRequest)
	if w.Code != 200 || !w.Flushed || !strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatalf("stream: %d %s", w.Code, w.Body)
	}
	m := httptest.NewRecorder()
	h.ServeHTTP(m, httptest.NewRequest("GET", "/api/admin/gateway/metrics", nil))
	var stats map[string]gatewayStats
	if err := json.Unmarshal(m.Body.Bytes(), &stats); err != nil {
		t.Fatal(err)
	}
	s := stats["app"]
	if s.Requests != 2 || s.Rejected != 1 || s.Completed != 1 || s.InputTokens != 3 || s.OutputTokens != 4 {
		t.Fatalf("stats: %+v", s)
	}
}

func TestGatewayConcurrencyAndCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
		w.WriteHeader(200)
	})
	h, err := WithGateway(inner, gatewayTestConfig)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); gatewayCall(h, "01234567890123456789012345678901", gatewayTestRequest) }()
	<-started
	if w := gatewayCall(h, "01234567890123456789012345678901", gatewayTestRequest); w.Code != 429 {
		t.Fatalf("concurrent: %d", w.Code)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("deadline not propagated")
	}
}

func TestGatewayRejectsBadConfiguration(t *testing.T) {
	for _, input := range []string{strings.Replace(gatewayTestConfig, `"timeoutSeconds":1`, `"timeoutSeconds":0`, 1), gatewayTestConfig + ` {}`} {
		if _, err := WithGateway(http.NotFoundHandler(), input); err == nil {
			t.Fatalf("accepted: %s", input)
		}
	}
}

func TestGatewayProtectsStandardEndpointAndFailsClosed(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	for _, raw := range []string{"", gatewayTestConfig} {
		h, err := WithGateway(inner, raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/v1/chat/completions", "/gateway/v1/chat/completions"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(gatewayTestRequest)))
			want := 401
			if raw == "" {
				want = 503
			}
			if w.Code != want {
				t.Fatalf("%s: got %d, want %d", path, w.Code, want)
			}
		}
	}
}

func TestGatewayRateAndEstimatedBudget(t *testing.T) {
	key := "01234567890123456789012345678901"
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	config := strings.Replace(gatewayTestConfig, `"requestsPerMinute":60`, `"requestsPerMinute":1`, 1)
	h, err := WithGateway(next, config)
	if err != nil {
		t.Fatal(err)
	}
	if w := gatewayCall(h, key, gatewayTestRequest); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if w := gatewayCall(h, key, gatewayTestRequest); w.Code != 429 {
		t.Fatal(w.Code)
	}
	config = strings.Replace(gatewayTestConfig, `"estimatedTokensPerMinute":10000`, `"estimatedTokensPerMinute":10`, 1)
	h, err = WithGateway(next, config)
	if err != nil {
		t.Fatal(err)
	}
	if w := gatewayCall(h, key, gatewayTestRequest); w.Code != 429 {
		t.Fatalf("budget: %d", w.Code)
	}
}

func TestGatewayStreamingObserverHandlesFragments(t *testing.T) {
	recorder := httptest.NewRecorder()
	w := &gatewayWriter{ResponseWriter: recorder, stream: true}
	_, _ = w.Write([]byte("data: {\"usa"))
	_, _ = w.Write([]byte("ge\":{\"prompt_tokens\":2,\"completion_tokens\":3}}\n\ndata: [DO"))
	_, _ = w.Write([]byte("NE]\n\n"))
	w.finish()
	if !w.done || !w.usageSeen || w.input != 2 || w.output != 3 {
		t.Fatalf("observation: %+v", w)
	}
}

func TestGatewayInputAndOutputLimits(t *testing.T) {
	key := "01234567890123456789012345678901"
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("invalid request reached upstream")
		w.WriteHeader(200)
	})
	h, err := WithGateway(next, gatewayTestConfig)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body string
		want int
	}{
		{strings.Replace(gatewayTestRequest, `"max_tokens":10`, `"max_tokens":101`, 1), 400},
		{strings.Replace(gatewayTestRequest, "Hello", strings.Repeat("a", 1100), 1), 413},
		{strings.Replace(gatewayTestRequest, `"messages":[{"role":"user","content":"Hello"}]`, `"messages":[]`, 1), 400},
	} {
		if w := gatewayCall(h, key, tc.body); w.Code != tc.want {
			t.Fatalf("got %d want %d: %s", w.Code, tc.want, w.Body)
		}
	}
}
