package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestRoutingChoosesReadyLeastInFlight(t *testing.T) {
	var config Config
	if err := json.Unmarshal([]byte(gatewayTestConfig), &config); err != nil {
		t.Fatal(err)
	}
	config.Clients[0].Models = []string{"pool"}
	config.Clients[0].MaxConcurrent = 4
	config.Routes = map[string]Route{"pool": {Targets: []string{"first", "second", "unready"}}}
	raw, _ := json.Marshal(config)
	started := make(chan string, 2)
	release := make(chan struct{})
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/catalog/ready" {
			_, _ = w.Write([]byte(`[{"model":{"id":"first"}},{"model":{"id":"second"}}]`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		started <- body["model"].(string)
		<-release
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	})
	h, err := Wrap(inner, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(gatewayTestRequest, `"small"`, `"pool"`, 1)
	key := "01234567890123456789012345678901"
	done := make(chan *httptest.ResponseRecorder, 2)
	go func() { done <- gatewayCall(h, key, body) }()
	first := <-started
	go func() { done <- gatewayCall(h, key, body) }()
	second := <-started
	if first == second || first == "unready" || second == "unready" {
		t.Fatalf("routing choices: %s, %s", first, second)
	}
	close(release)
	a, b := <-done, <-done
	if a.Code != 200 || b.Code != 200 || a.Header().Get("X-Inference-Route") != "pool" || a.Header().Get("X-Inference-Target") == "" {
		t.Fatal("missing route headers or unsuccessful response")
	}
}

func TestRoutingNoReadyTarget(t *testing.T) {
	var c Config
	_ = json.Unmarshal([]byte(gatewayTestConfig), &c)
	c.Clients[0].Models = []string{"pool"}
	c.Routes = map[string]Route{"pool": {Targets: []string{"missing"}}}
	raw, _ := json.Marshal(c)
	h, err := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/catalog/ready" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		if r.URL.Path == "/api/catalog/models" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		t.Error("inference should not be called")
	}), string(raw))
	if err != nil {
		t.Fatal(err)
	}
	w := gatewayCall(h, "01234567890123456789012345678901", strings.Replace(gatewayTestRequest, `"small"`, `"pool"`, 1))
	if w.Code != 503 {
		t.Fatalf("status %d", w.Code)
	}
}

func TestRoutingPolicies(t *testing.T) {
	for _, tc := range []struct {
		name, policy, ready string
		want                []string
	}{
		{"round robin skips unavailable targets", "round-robin", `[{"model":{"id":"first"}},{"model":{"id":"third"}}]`, []string{"first", "third", "first"}},
		{"priority always chooses first ready", "priority", `[{"model":{"id":"second"}},{"model":{"id":"third"}}]`, []string{"second", "second", "second"}},
		{"default rotates ties", "", `[{"model":{"id":"first"}},{"model":{"id":"second"}}]`, []string{"first", "second", "first"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c Config
			if err := json.Unmarshal([]byte(gatewayTestConfig), &c); err != nil {
				t.Fatal(err)
			}
			c.Clients[0].Models = []string{"pool"}
			c.Routes = map[string]Route{"pool": {Targets: []string{"first", "second", "third"}, Policy: tc.policy}}
			raw, _ := json.Marshal(c)
			h, err := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/catalog/ready" {
					_, _ = w.Write([]byte(tc.ready))
					return
				}
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
			}), string(raw))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				w := gatewayCall(h, "01234567890123456789012345678901", strings.Replace(gatewayTestRequest, `"small"`, `"pool"`, 1))
				if got := w.Header().Get("X-Inference-Target"); w.Code != 200 || got != want {
					t.Fatalf("status %d, target %q, want %q", w.Code, got, want)
				}
			}
		})
	}
}

func TestRoutingRejectsUnknownPolicy(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(gatewayTestConfig), &c); err != nil {
		t.Fatal(err)
	}
	c.Routes = map[string]Route{"pool": {Targets: []string{"first"}, Policy: "unknown"}}
	raw, _ := json.Marshal(c)
	if _, err := Wrap(http.NotFoundHandler(), string(raw)); err == nil {
		t.Fatal("unknown policy accepted")
	}
}

func TestRuntimeQueueAndFallback(t *testing.T) {
	for _, tc := range []struct{ name, metrics, want, signal string }{
		{"queue wins", `{"values":{"requestsWaiting":4,"requestsRunning":1}}`, "second", "runtime-queue"},
		{"missing metric falls back", `{"values":{"requestsRunning":1}}`, "first", "least-inflight-fallback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c Config
			_ = json.Unmarshal([]byte(gatewayTestConfig), &c)
			c.Clients[0].Models = []string{"pool"}
			c.Routes = map[string]Route{"pool": {Targets: []string{"first", "second"}, Policy: "runtime-queue"}}
			raw, _ := json.Marshal(c)
			h, err := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/catalog/ready":
					_, _ = w.Write([]byte(`[{"model":{"id":"first"}},{"model":{"id":"second"}}]`))
				case "/api/admin/models/first/metrics":
					_, _ = w.Write([]byte(tc.metrics))
				case "/api/admin/models/second/metrics":
					_, _ = w.Write([]byte(`{"values":{"requestsWaiting":1,"requestsRunning":9}}`))
				default:
					_, _ = w.Write([]byte("data: [DONE]\n\n"))
				}
			}), string(raw))
			if err != nil {
				t.Fatal(err)
			}
			w := gatewayCall(h, "01234567890123456789012345678901", strings.Replace(gatewayTestRequest, `"small"`, `"pool"`, 1))
			if w.Code != 200 || w.Header().Get("X-Inference-Target") != tc.want || w.Header().Get("X-Inference-Routing-Signal") != tc.signal {
				t.Fatalf("status=%d headers=%v", w.Code, w.Header())
			}
			m := httptest.NewRecorder()
			h.ServeHTTP(m, httptest.NewRequest("GET", "/api/admin/gateway/routing-metrics", nil))
			if tc.signal == "least-inflight-fallback" && !strings.Contains(m.Body.String(), `"pool":1`) {
				t.Fatalf("missing fallback count: %s", m.Body.String())
			}
		})
	}
}

func TestPrefixAffinityStableAcrossGateways(t *testing.T) {
	var c Config
	_ = json.Unmarshal([]byte(gatewayTestConfig), &c)
	c.Clients[0].Models = []string{"pool"}
	c.Routes = map[string]Route{"pool": {Targets: []string{"first", "second"}, Policy: "prefix-affinity"}}
	raw, _ := json.Marshal(c)
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/catalog/ready" {
			_, _ = w.Write([]byte(`[{"model":{"id":"first"}},{"model":{"id":"second"}}]`))
			return
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	})
	h1, err := Wrap(inner, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	h2, err := Wrap(inner, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(gatewayTestRequest, `"small"`, `"pool"`, 1)
	a := gatewayCall(h1, "01234567890123456789012345678901", body)
	b := gatewayCall(h2, "01234567890123456789012345678901", body)
	if a.Code != 200 || b.Code != 200 || a.Header().Get("X-Inference-Target") == "" || a.Header().Get("X-Inference-Target") != b.Header().Get("X-Inference-Target") {
		t.Fatalf("affinity mismatch: %v %v", a.Header(), b.Header())
	}
}

func TestRoutingAdminPersistsWithoutExposingCredentials(t *testing.T) {
	cluster := newFakeClient(t, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: Secret, Namespace: "lab"}, Data: map[string][]byte{"config.json": []byte(gatewayTestConfig)}})
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/catalog/models" {
			_, _ = w.Write([]byte(`[{"model":{"id":"first"}},{"model":{"id":"second"}}]`))
		}
	})
	h, err := WrapManaged(inner, gatewayTestConfig, cluster, "lab")
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("PUT", "/api/admin/gateway/routes", strings.NewReader(`{"pool":{"targets":["first","second"]}}`)))
	if w.Code != 200 {
		t.Fatalf("save %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/admin/gateway/routes", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"pool"`) || strings.Contains(w.Body.String(), "apiKey") {
		t.Fatalf("routes: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("PUT", "/api/admin/gateway/routes", strings.NewReader(`{"first":{"targets":["second"]}}`)))
	if w.Code != 409 {
		t.Fatalf("conflict: %d", w.Code)
	}
}
func TestRoutesToColdModel(t *testing.T) {
	var c Config
	_ = json.Unmarshal([]byte(gatewayTestConfig), &c)
	c.Clients[0].Models = []string{"pool"}
	c.Routes = map[string]Route{"pool": {Targets: []string{"cold"}}}
	raw, _ := json.Marshal(c)
	h, err := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
