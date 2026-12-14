package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// GatewayConfig is loaded once at startup. Keys belong in a Kubernetes Secret.
type GatewayConfig struct {
	Clients []GatewayClientConfig   `json:"clients"`
	Aliases map[string]string       `json:"aliases"`
	Routes  map[string]GatewayRoute `json:"routes,omitempty"`
}
type GatewayRoute struct {
	Targets []string `json:"targets"`
	Policy  string   `json:"policy,omitempty"`
}
type GatewayClientConfig struct {
	ID                       string   `json:"id"`
	APIKey                   string   `json:"apiKey"`
	KeyHash                  string   `json:"keyHash,omitempty"`
	Models                   []string `json:"models"`
	RequestsPerMinute        int      `json:"requestsPerMinute"`
	EstimatedTokensPerMinute int      `json:"estimatedTokensPerMinute"`
	MaxInputBytes            int      `json:"maxInputBytes"`
	MaxOutputTokens          int      `json:"maxOutputTokens"`
	MaxConcurrent            int      `json:"maxConcurrent"`
	TimeoutSeconds           int      `json:"timeoutSeconds"`
}
type gatewayClient struct {
	policy   GatewayClientConfig
	digest   [32]byte
	requests *rate.Limiter
	tokens   *rate.Limiter
	sem      chan struct{}
}
type gatewayStats struct {
	Requests, Rejected, Completed, Failed, Interrupted, InputTokens, OutputTokens, UsageResponses uint64
	DurationMillis                                                                                uint64
}
type Gateway struct {
	clients    []*gatewayClient
	aliases    map[string]string
	routes     map[string]GatewayRoute
	active     map[string]int
	nextIndex  map[string]int
	selections map[string]map[string]uint64
	fallbacks  map[string]uint64
	mu         sync.Mutex
	stats      map[string]gatewayStats
}

// WithGateway protects all client inference endpoints. Without configuration it
// fails closed; the gateway is a single-process teaching implementation.
func WithGateway(next http.Handler, raw string) (http.Handler, error) {
	if strings.TrimSpace(raw) == "" {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == chatCompletionsPath || r.URL.Path == "/gateway/v1/chat/completions" {
				fail(w, http.StatusServiceUnavailable, "gateway is not configured")
				return
			}
			next.ServeHTTP(w, r)
		}), nil
	}
	var cfg GatewayConfig
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse gateway configuration: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("trailing gateway configuration")
	}
	if len(cfg.Clients) > 100 {
		return nil, fmt.Errorf("gateway supports at most 100 clients")
	}
	g := &Gateway{aliases: cfg.Aliases, routes: cfg.Routes, active: map[string]int{}, nextIndex: map[string]int{}, selections: map[string]map[string]uint64{}, fallbacks: map[string]uint64{}, stats: map[string]gatewayStats{}}
	ids := map[string]bool{}
	keys := map[[32]byte]bool{}
	for _, p := range cfg.Clients {
		if p.ID == "" || len(p.ID) > 64 || !modelID.MatchString(p.ID) || ids[p.ID] || len(p.Models) == 0 || p.RequestsPerMinute < 1 || p.RequestsPerMinute > 100000 || p.EstimatedTokensPerMinute < 1 || p.EstimatedTokensPerMinute > 10000000 || p.MaxInputBytes < 1 || p.MaxInputBytes > 65536 || p.MaxOutputTokens < 1 || p.MaxOutputTokens > 1024 || p.MaxConcurrent < 1 || p.MaxConcurrent > 1000 || p.TimeoutSeconds < 1 || p.TimeoutSeconds > 180 {
			return nil, fmt.Errorf("invalid gateway client configuration")
		}
		for _, model := range p.Models {
			if len(model) > 50 || !modelID.MatchString(model) {
				return nil, fmt.Errorf("invalid permitted model")
			}
		}
		var digest [32]byte
		if p.KeyHash != "" && p.APIKey == "" {
			decoded, err := hex.DecodeString(p.KeyHash)
			if err != nil || len(decoded) != len(digest) {
				return nil, fmt.Errorf("invalid gateway key hash")
			}
			copy(digest[:], decoded)
		} else if p.KeyHash == "" && len(p.APIKey) >= 32 && len(p.APIKey) <= 512 {
			digest = sha256.Sum256([]byte(p.APIKey))
		} else {
			return nil, fmt.Errorf("invalid gateway client credential")
		}
		if keys[digest] {
			return nil, fmt.Errorf("gateway keys must be unique")
		}
		keys[digest] = true
		ids[p.ID] = true
		p.APIKey = ""
		p.KeyHash = ""
		g.clients = append(g.clients, &gatewayClient{policy: p, digest: digest, requests: rate.NewLimiter(rate.Limit(float64(p.RequestsPerMinute)/60), p.RequestsPerMinute), tokens: rate.NewLimiter(rate.Limit(float64(p.EstimatedTokensPerMinute)/60), p.EstimatedTokensPerMinute), sem: make(chan struct{}, p.MaxConcurrent)})
	}
	for alias, target := range cfg.Aliases {
		if len(alias) > 50 || !modelID.MatchString(alias) || len(target) > 50 || !modelID.MatchString(target) {
			return nil, fmt.Errorf("invalid gateway alias")
		}
	}
	if len(cfg.Routes) > 20 {
		return nil, fmt.Errorf("too many routing groups")
	}
	for name, route := range cfg.Routes {
		if len(name) > 50 || !modelID.MatchString(name) || cfg.Aliases[name] != "" || len(route.Targets) < 1 || len(route.Targets) > 10 || (route.Policy != "" && route.Policy != "least-inflight" && route.Policy != "round-robin" && route.Policy != "priority" && route.Policy != "runtime-queue" && route.Policy != "prefix-affinity") {
			return nil, fmt.Errorf("invalid routing group")
		}
		seen := map[string]bool{}
		for _, target := range route.Targets {
			if len(target) > 50 || !modelID.MatchString(target) || target == name || seen[target] {
				return nil, fmt.Errorf("invalid routing target")
			}
			seen[target] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/admin/gateway/metrics" && r.Method == http.MethodGet {
			g.metrics(w)
			return
		}
		if r.URL.Path == "/api/admin/gateway/routing-metrics" && r.Method == http.MethodGet {
			g.routingMetrics(w)
			return
		}
		if r.URL.Path != chatCompletionsPath && r.URL.Path != "/gateway/v1/chat/completions" {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodPost {
			fail(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		g.serve(w, r, next)
	}), nil
}

func (g *Gateway) authenticate(header string) *gatewayClient {
	if !strings.HasPrefix(header, "Bearer ") {
		return nil
	}
	digest := sha256.Sum256([]byte(strings.TrimPrefix(header, "Bearer ")))
	var match *gatewayClient
	for _, c := range g.clients {
		if subtle.ConstantTimeCompare(digest[:], c.digest[:]) == 1 {
			match = c
		}
	}
	return match
}

func (g *Gateway) serve(w http.ResponseWriter, r *http.Request, next http.Handler) {
	c := g.authenticate(r.Header.Get("Authorization"))
	if c == nil {
		w.Header().Set("WWW-Authenticate", "Bearer")
		fail(w, 401, "invalid gateway credential")
		return
	}
	g.update(c.policy.ID, func(s *gatewayStats) { s.Requests++ })
	reject := func(code int, msg string) {
		g.update(c.policy.ID, func(s *gatewayStats) { s.Rejected++ })
		log.Printf("gateway client=%q status=%d reason=%q", c.policy.ID, code, msg)
		fail(w, code, msg)
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
	if err != nil || len(body) > 1<<20 {
		reject(413, "request body too large")
		return
	}
	var payload map[string]json.RawMessage
	if json.Unmarshal(body, &payload) != nil || payload == nil {
		reject(400, "invalid JSON request")
		return
	}
	var requested string
	if json.Unmarshal(payload["model"], &requested) != nil || !modelID.MatchString(requested) || len(requested) > 50 {
		reject(400, "valid model is required")
		return
	}
	allowed := false
	for _, m := range c.policy.Models {
		if m == requested {
			allowed = true
			break
		}
	}
	if !allowed {
		reject(403, "model is not permitted")
		return
	}
	var msgs []json.RawMessage
	if json.Unmarshal(payload["messages"], &msgs) != nil || len(msgs) == 0 {
		reject(400, "messages are required")
		return
	}
	// Serialized bytes are a conservative workload estimate, not exact tokenization.
	// Count the complete serialized request, including tool schemas and images.
	inputBytes := len(body)
	if inputBytes > c.policy.MaxInputBytes {
		reject(413, "input exceeds gateway byte limit")
		return
	}
	var max int
	cap := payload["max_tokens"]
	if alternate := payload["max_completion_tokens"]; len(alternate) > 0 {
		if len(cap) > 0 {
			reject(400, "specify only one token limit")
			return
		}
		cap = alternate
	}
	if len(cap) == 0 {
		max = 256
	} else if json.Unmarshal(cap, &max) != nil {
		reject(400, "invalid output token limit")
		return
	}
	if max < 1 || max > c.policy.MaxOutputTokens {
		reject(400, "output token limit exceeds gateway policy")
		return
	}
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	default:
		w.Header().Set("Retry-After", "1")
		reject(429, "gateway concurrency limit reached")
		return
	}
	if !c.requests.Allow() {
		w.Header().Set("Retry-After", "1")
		reject(429, "gateway request rate limit reached")
		return
	}
	estimate := inputBytes + max
	if estimate > c.policy.EstimatedTokensPerMinute || !c.tokens.AllowN(time.Now(), estimate) {
		w.Header().Set("Retry-After", "1")
		reject(429, "gateway estimated token budget exceeded")
		return
	}
	if route, ok := g.routes[requested]; ok {
		target, signal, err := g.chooseReady(r, next, requested, route.Targets, route.Policy, c.policy.ID, msgs[0])
		if err != nil {
			reject(503, "no routing targets are ready")
			return
		}
		defer g.releaseTarget(target)
		payload["model"], _ = json.Marshal(target)
		w.Header().Set("X-Inference-Route", requested)
		w.Header().Set("X-Inference-Target", target)
		w.Header().Set("X-Inference-Routing-Signal", signal)
	} else if target := g.aliases[requested]; target != "" {
		payload["model"], _ = json.Marshal(target)
	}
	body, err = json.Marshal(payload)
	if err != nil {
		reject(400, "invalid request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(c.policy.TimeoutSeconds)*time.Second)
	defer cancel()
	forward := r.Clone(ctx)
	u := *r.URL
	u.Path = chatCompletionsPath
	u.RawPath = ""
	forward.URL = &u
	forward.Body = io.NopCloser(bytes.NewReader(body))
	forward.ContentLength = int64(len(body))
	forward.Header = r.Header.Clone()
	forward.Header.Del("Authorization")
	var stream bool
	_ = json.Unmarshal(payload["stream"], &stream)
	obs := &gatewayWriter{ResponseWriter: w, stream: stream}
	start := time.Now()
	next.ServeHTTP(obs, forward)
	obs.finish()
	g.update(c.policy.ID, func(s *gatewayStats) {
		s.DurationMillis += uint64(time.Since(start).Milliseconds())
		if obs.status >= 400 {
			s.Failed++
		} else if ctx.Err() != nil || (stream && !obs.done) {
			s.Interrupted++
		} else {
			s.Completed++
		}
		if obs.usageSeen {
			s.UsageResponses++
			s.InputTokens += uint64(obs.input)
			s.OutputTokens += uint64(obs.output)
		}
	})
	log.Printf("gateway client=%q model=%q status=%d duration_ms=%d usage_reported=%t input_tokens=%d output_tokens=%d interrupted=%t", c.policy.ID, requested, obs.status, time.Since(start).Milliseconds(), obs.usageSeen, obs.input, obs.output, ctx.Err() != nil || (stream && !obs.done && obs.status < 400))
}

// chooseReady selects from the readiness catalog using process-local state.
func (g *Gateway) chooseReady(r *http.Request, next http.Handler, group string, targets []string, policy, client string, prefix json.RawMessage) (string, string, error) {
	req := httptest.NewRequest(http.MethodGet, "/api/catalog/ready", nil).WithContext(r.Context())
	recorder := httptest.NewRecorder()
	next.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		return "", "", fmt.Errorf("catalog unavailable")
	}
	var entries []struct {
		Model struct {
			ID string `json:"id"`
		} `json:"model"`
	}
	if json.Unmarshal(recorder.Body.Bytes(), &entries) != nil {
		return "", "", fmt.Errorf("invalid catalog")
	}
	ready := make(map[string]bool, len(entries))
	for _, e := range entries {
		ready[e.Model.ID] = true
	}
	hasReady := false
	for _, id := range targets {
		if ready[id] {
			hasReady = true
			break
		}
	}
	if !hasReady {
		// When every target is cold, select a dynamically managed deployment.
		catalogReq := httptest.NewRequest(http.MethodGet, "/api/catalog/models", nil).WithContext(r.Context())
		catalog := httptest.NewRecorder()
		next.ServeHTTP(catalog, catalogReq)
		var all []struct {
			Model struct {
				ID string `json:"id"`
			} `json:"model"`
			Status  string `json:"status"`
			Dynamic bool   `json:"dynamicLoading"`
		}
		if catalog.Code == http.StatusOK && json.Unmarshal(catalog.Body.Bytes(), &all) == nil {
			for _, item := range all {
				if item.Dynamic && (item.Status == "SUSPENDED" || item.Status == "DEPLOYING") {
					ready[item.Model.ID] = true
				}
			}
		}
	}
	signal := policy
	if signal == "" {
		signal = "least-inflight"
	}
	var loads map[string]runtimeLoad
	if policy == "runtime-queue" {
		var ok bool
		loads, ok = collectRuntimeLoads(r.Context(), next, targets, ready)
		if !ok {
			policy = "least-inflight"
			signal = "least-inflight-fallback"
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if signal == "least-inflight-fallback" {
		g.fallbacks[group]++
	}
	start := g.nextIndex[group] % len(targets)
	if policy == "priority" {
		start = 0
	}
	chosen := ""
	best := int(^uint(0) >> 1)
	chosenIndex := start
	var bestHash [32]byte
	bestWaiting, bestRunning := math.Inf(1), math.Inf(1)
	for i := 0; i < len(targets); i++ {
		idx := (start + i) % len(targets)
		candidate := targets[idx]
		if !ready[candidate] {
			continue
		}
		eligible := policy == "priority" || policy == "round-robin" || ((policy == "" || policy == "least-inflight") && g.active[candidate] < best)
		if policy == "runtime-queue" {
			load := loads[candidate]
			eligible = load.waiting < bestWaiting || (load.waiting == bestWaiting && (load.running < bestRunning || (load.running == bestRunning && g.active[candidate] < best)))
			if eligible {
				bestWaiting, bestRunning = load.waiting, load.running
			}
		}
		if policy == "prefix-affinity" {
			framed, _ := json.Marshal([]string{group, client, string(prefix), candidate})
			hash := sha256.Sum256(framed)
			eligible = chosen == "" || bytes.Compare(hash[:], bestHash[:]) > 0
			if eligible {
				bestHash = hash
			}
		}
		if eligible {
			chosen = candidate
			best = g.active[candidate]
			chosenIndex = idx
			if policy == "priority" || policy == "round-robin" {
				break
			}
		}
	}
	if chosen == "" {
		return "", "", fmt.Errorf("no ready targets")
	}
	g.active[chosen]++
	if g.selections[group] == nil {
		g.selections[group] = map[string]uint64{}
	}
	g.selections[group][chosen]++
	g.nextIndex[group] = (chosenIndex + 1) % len(targets)
	return chosen, signal, nil
}
func (g *Gateway) releaseTarget(target string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.active[target]--
	if g.active[target] == 0 {
		delete(g.active, target)
	}
}
func (g *Gateway) routingMetrics(w http.ResponseWriter) {
	g.mu.Lock()
	defer g.mu.Unlock()
	output(w, 200, map[string]any{"active": g.active, "selections": g.selections, "fallbacks": g.fallbacks})
}
func (g *Gateway) update(id string, f func(*gatewayStats)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.stats[id]
	f(&s)
	g.stats[id] = s
}
func (g *Gateway) metrics(w http.ResponseWriter) {
	g.mu.Lock()
	defer g.mu.Unlock()
	output(w, 200, g.stats)
}

// gatewayWriter observes bounded response fragments without delaying writes.
type gatewayWriter struct {
	http.ResponseWriter
	status                  int
	stream, done, usageSeen bool
	input, output           int
	buffer                  []byte
}

func (w *gatewayWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}
func (w *gatewayWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(200)
	}
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.observe(p[:n])
	}
	return n, err
}
func (w *gatewayWriter) Flush() {
	if w.status == 0 {
		w.WriteHeader(200)
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
func (w *gatewayWriter) observe(p []byte) {
	if len(w.buffer)+len(p) > 1<<20 {
		w.buffer = nil
		return
	}
	w.buffer = append(w.buffer, p...)
	if !w.stream {
		return
	}
	for {
		i := bytes.IndexByte(w.buffer, '\n')
		if i < 0 {
			return
		}
		line := strings.TrimSpace(string(w.buffer[:i]))
		w.buffer = w.buffer[i+1:]
		if strings.HasPrefix(line, "data:") {
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "[DONE]" {
				w.done = true
			} else {
				w.parseUsage([]byte(data))
			}
		}
	}
}
func (w *gatewayWriter) finish() {
	if w.status == 0 {
		w.status = 200
	}
	if !w.stream {
		w.parseUsage(w.buffer)
	}
}
func (w *gatewayWriter) parseUsage(b []byte) {
	var x struct {
		Usage *struct {
			Prompt     *int `json:"prompt_tokens"`
			Completion *int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(b, &x) == nil && x.Usage != nil && x.Usage.Prompt != nil && x.Usage.Completion != nil && *x.Usage.Prompt >= 0 && *x.Usage.Completion >= 0 {
		w.input = *x.Usage.Prompt
		w.output = *x.Usage.Completion
		w.usageSeen = true
	}
}
