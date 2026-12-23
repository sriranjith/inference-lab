package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"inference.local/lab/internal/httpx"
	"inference.local/lab/internal/platform"
)

// Gateway paths.
const (
	// ChatPath is the dedicated gateway endpoint; the standard
	// /v1/chat/completions endpoint is protected by the gateway too.
	ChatPath           = "/gateway/v1/chat/completions"
	metricsPath        = "/api/admin/gateway/metrics"
	routingMetricsPath = "/api/admin/gateway/routing-metrics"
)

// Request handling limits.
const (
	maxBodyBytes     = 1 << 20
	defaultMaxTokens = 256
	retryAfter       = "1"
)

// Response headers describing routing decisions.
const (
	HeaderRoute         = "X-Inference-Route"
	HeaderTarget        = "X-Inference-Target"
	HeaderRoutingSignal = "X-Inference-Routing-Signal"
)

// Stats are per-client counters.
type Stats struct {
	Requests, Rejected, Completed, Failed, Interrupted, InputTokens, OutputTokens, UsageResponses uint64
	DurationMillis                                                                                uint64
}

type gatewayClient struct {
	policy   ClientConfig
	digest   [32]byte
	requests *rate.Limiter
	tokens   *rate.Limiter
	sem      chan struct{}
}

// Gateway enforces client policies in front of the platform inference API.
type Gateway struct {
	clients []*gatewayClient
	aliases map[string]string
	routes  map[string]Route
	catalog Catalog

	mu         sync.Mutex
	active     map[string]int
	nextIndex  map[string]int
	selections map[string]map[string]uint64
	fallbacks  map[string]uint64
	stats      map[string]Stats
}

// New builds a Gateway from a validated configuration.
func New(cfg *Config, catalog Catalog) (*Gateway, error) {
	g := &Gateway{
		aliases: cfg.Aliases, routes: cfg.Routes, catalog: catalog,
		active: map[string]int{}, nextIndex: map[string]int{}, selections: map[string]map[string]uint64{},
		fallbacks: map[string]uint64{}, stats: map[string]Stats{},
	}
	for _, p := range cfg.Clients {
		digest, err := p.digest()
		if err != nil {
			return nil, err
		}
		g.clients = append(g.clients, &gatewayClient{
			policy:   p.Redacted(),
			digest:   digest,
			requests: rate.NewLimiter(rate.Limit(float64(p.RequestsPerMinute)/60), p.RequestsPerMinute),
			tokens:   rate.NewLimiter(rate.Limit(float64(p.EstimatedTokensPerMinute)/60), p.EstimatedTokensPerMinute),
			sem:      make(chan struct{}, p.MaxConcurrent),
		})
	}
	return g, nil
}

func isChatPath(path string) bool {
	return path == platform.ChatCompletionsPath || path == ChatPath
}

// Wrap protects the inference endpoints of next with a gateway configured
// from raw JSON. With an empty configuration it fails closed.
func Wrap(next http.Handler, raw string) (http.Handler, error) {
	if strings.TrimSpace(raw) == "" {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isChatPath(r.URL.Path) {
				httpx.Error(w, http.StatusServiceUnavailable, "gateway is not configured")
				return
			}
			next.ServeHTTP(w, r)
		}), nil
	}
	cfg, err := ParseConfig(raw)
	if err != nil {
		return nil, err
	}
	g, err := New(cfg, HandlerCatalog{Handler: next})
	if err != nil {
		return nil, err
	}
	return g.Handler(next), nil
}

// Handler serves gateway metrics and authenticated inference, delegating all
// other requests to next.
func (g *Gateway) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == metricsPath:
			g.writeMetrics(w)
		case r.Method == http.MethodGet && r.URL.Path == routingMetricsPath:
			g.writeRoutingMetrics(w)
		case !isChatPath(r.URL.Path):
			next.ServeHTTP(w, r)
		case r.Method != http.MethodPost:
			httpx.Error(w, http.StatusMethodNotAllowed, "method not allowed")
		default:
			g.serve(w, r, next)
		}
	})
}

func (g *Gateway) authenticate(header string) *gatewayClient {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok {
		return nil
	}
	digest := sha256.Sum256([]byte(token))
	var match *gatewayClient
	// Compare against every client so timing does not reveal the match position.
	for _, c := range g.clients {
		if subtle.ConstantTimeCompare(digest[:], c.digest[:]) == 1 {
			match = c
		}
	}
	return match
}

// chatRequest is the subset of a chat request the gateway inspects; the rest
// of the payload is forwarded unchanged.
type chatRequest struct {
	payload   map[string]json.RawMessage
	model     string
	messages  []json.RawMessage
	maxTokens int
	stream    bool
}

// parseChat validates a chat request against a client policy and returns the
// HTTP status and message to reject it with.
func parseChat(body []byte, policy ClientConfig) (chatRequest, int, string) {
	var req chatRequest
	if json.Unmarshal(body, &req.payload) != nil || req.payload == nil {
		return req, http.StatusBadRequest, "invalid JSON request"
	}
	if json.Unmarshal(req.payload["model"], &req.model) != nil || !isGatewayModel(req.model) {
		return req, http.StatusBadRequest, "valid model is required"
	}
	if !slices.Contains(policy.Models, req.model) {
		return req, http.StatusForbidden, "model is not permitted"
	}
	if json.Unmarshal(req.payload["messages"], &req.messages) != nil || len(req.messages) == 0 {
		return req, http.StatusBadRequest, "messages are required"
	}
	// Serialized bytes are a conservative workload estimate, not exact
	// tokenization; count the complete request including tool schemas.
	if len(body) > policy.MaxInputBytes {
		return req, http.StatusRequestEntityTooLarge, "input exceeds gateway byte limit"
	}
	limit := req.payload["max_tokens"]
	if alternate := req.payload["max_completion_tokens"]; len(alternate) > 0 {
		if len(limit) > 0 {
			return req, http.StatusBadRequest, "specify only one token limit"
		}
		limit = alternate
	}
	req.maxTokens = defaultMaxTokens
	if len(limit) > 0 && json.Unmarshal(limit, &req.maxTokens) != nil {
		return req, http.StatusBadRequest, "invalid output token limit"
	}
	if req.maxTokens < 1 || req.maxTokens > policy.MaxOutputTokens {
		return req, http.StatusBadRequest, "output token limit exceeds gateway policy"
	}
	_ = json.Unmarshal(req.payload["stream"], &req.stream)
	return req, 0, ""
}

func (g *Gateway) serve(w http.ResponseWriter, r *http.Request, next http.Handler) {
	c := g.authenticate(r.Header.Get("Authorization"))
	if c == nil {
		w.Header().Set("WWW-Authenticate", "Bearer")
		httpx.Error(w, http.StatusUnauthorized, "invalid gateway credential")
		return
	}
	id := c.policy.ID
	g.record(id, func(s *Stats) { s.Requests++ })
	reject := func(code int, msg string) {
		g.record(id, func(s *Stats) { s.Rejected++ })
		slog.InfoContext(r.Context(), "gateway rejected request", "client", id, "status", code, "reason", msg)
		if code == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", retryAfter)
		}
		httpx.Error(w, code, msg)
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil || len(body) > maxBodyBytes {
		reject(http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	req, code, msg := parseChat(body, c.policy)
	if code != 0 {
		reject(code, msg)
		return
	}

	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	default:
		reject(http.StatusTooManyRequests, "gateway concurrency limit reached")
		return
	}
	if !c.requests.Allow() {
		reject(http.StatusTooManyRequests, "gateway request rate limit reached")
		return
	}
	estimate := len(body) + req.maxTokens
	if estimate > c.policy.EstimatedTokensPerMinute || !c.tokens.AllowN(time.Now(), estimate) {
		reject(http.StatusTooManyRequests, "gateway estimated token budget exceeded")
		return
	}

	if route, ok := g.routes[req.model]; ok {
		target, signal, err := g.choose(r.Context(), req.model, route, id, req.messages[0])
		if err != nil {
			reject(http.StatusServiceUnavailable, "no routing targets are ready")
			return
		}
		defer g.release(target)
		req.payload["model"], _ = json.Marshal(target)
		w.Header().Set(HeaderRoute, req.model)
		w.Header().Set(HeaderTarget, target)
		w.Header().Set(HeaderRoutingSignal, signal)
	} else if target := g.aliases[req.model]; target != "" {
		req.payload["model"], _ = json.Marshal(target)
	}
	if body, err = json.Marshal(req.payload); err != nil {
		reject(http.StatusBadRequest, "invalid request")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(c.policy.TimeoutSeconds)*time.Second)
	defer cancel()
	forward := r.Clone(ctx)
	u := *r.URL
	u.Path, u.RawPath = platform.ChatCompletionsPath, ""
	forward.URL = &u
	forward.Body = io.NopCloser(bytes.NewReader(body))
	forward.ContentLength = int64(len(body))
	forward.Header.Del("Authorization")

	obs := &observer{ResponseWriter: w, stream: req.stream}
	start := time.Now()
	next.ServeHTTP(obs, forward)
	obs.finish()
	elapsed := time.Since(start)
	interrupted := ctx.Err() != nil || (req.stream && !obs.done)
	g.record(id, func(s *Stats) {
		if ms := elapsed.Milliseconds(); ms > 0 {
			s.DurationMillis += uint64(ms)
		}
		switch {
		case obs.status >= 400:
			s.Failed++
		case interrupted:
			s.Interrupted++
		default:
			s.Completed++
		}
		if obs.usageSeen {
			s.UsageResponses++
			s.InputTokens += obs.input
			s.OutputTokens += obs.output
		}
	})
	slog.InfoContext(r.Context(), "gateway request",
		"client", id, "model", req.model, "status", obs.status, "durationMs", elapsed.Milliseconds(),
		"usageReported", obs.usageSeen, "inputTokens", obs.input, "outputTokens", obs.output,
		"interrupted", interrupted && obs.status < 400)
}

func (g *Gateway) record(id string, f func(*Stats)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.stats[id]
	f(&s)
	g.stats[id] = s
}

func (g *Gateway) writeMetrics(w http.ResponseWriter) {
	g.mu.Lock()
	defer g.mu.Unlock()
	httpx.JSON(w, http.StatusOK, g.stats)
}

func (g *Gateway) writeRoutingMetrics(w http.ResponseWriter) {
	g.mu.Lock()
	defer g.mu.Unlock()
	httpx.JSON(w, http.StatusOK, map[string]any{"active": g.active, "selections": g.selections, "fallbacks": g.fallbacks})
}
