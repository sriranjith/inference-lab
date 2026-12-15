package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/benchmark"
	"inference.local/lab/internal/dynamicload"
	"inference.local/lab/internal/httpx"
	"inference.local/lab/internal/platform"
)

// Benchmark routes.
const (
	routeDirect  = "direct"
	routeGateway = "gateway"
)

// Benchmark bounds for the in-process runner.
const (
	maxBenchRequests    = 30
	maxBenchConcurrency = 4
	maxBenchTokens      = 256
	maxPromptBytes      = 4000
	maxExperimentField  = 100
)

// benchmarkReport is the persisted record of one run.
type benchmarkReport struct {
	benchmark.Input
	benchmark.Result
	ID                   string         `json:"id"`
	Timestamp            string         `json:"timestamp"`
	RunNumber            int64          `json:"runNumber"`
	Temperature          *int           `json:"temperature"`
	Errors               int            `json:"errors"`
	Deployment           map[string]any `json:"deployment"`
	DeploymentUID        string         `json:"deploymentUID"`
	DeploymentGeneration int64          `json:"deploymentGeneration"`
	RuntimeImage         string         `json:"runtimeImage"`
	Artifact             map[string]any `json:"artifact"`
	ArtifactSpec         map[string]any `json:"artifactSpec"`
}

func validateBenchmark(cfg benchmark.Input, gatewayKey string) string {
	switch {
	case cfg.Route != routeDirect && cfg.Route != routeGateway:
		return "invalid benchmark route"
	case cfg.Route == routeGateway && gatewayKey == "":
		return "gateway client key required"
	case cfg.Requests < 1 || cfg.Requests > maxBenchRequests || cfg.Concurrency < 1 || cfg.Concurrency > maxBenchConcurrency ||
		cfg.MaxTokens < 1 || cfg.MaxTokens > maxBenchTokens || strings.TrimSpace(cfg.Prompt) == "" || len(cfg.Prompt) > maxPromptBytes:
		return "Use 1–30 requests, concurrency 1–4, max tokens 1–256 and a prompt up to 4000 bytes"
	case len(cfg.ExperimentID) > maxExperimentField || len(cfg.ExperimentName) > maxExperimentField || (cfg.ExperimentID == "") != (cfg.ExperimentName == ""):
		return "Experiment ID and name must both be supplied and at most 100 bytes"
	case cfg.TTFTSLOMs < 0 || cfg.TPOTSLOMs < 0 || (cfg.TTFTSLOMs == 0) != (cfg.TPOTSLOMs == 0):
		return "Specify both TTFT and TPOT SLOs as positive milliseconds, or leave both unset"
	}
	return ""
}

func (s *Server) runBenchmark(w http.ResponseWriter, r *http.Request) {
	var request struct {
		benchmark.Input
		GatewayKey string `json:"gatewayKey"`
	}
	if !httpx.Decode(w, r, &request) {
		return
	}
	cfg := request.Input
	if cfg.Route == "" {
		cfg.Route = routeDirect
	}
	if msg := validateBenchmark(cfg, request.GatewayKey); msg != "" {
		httpx.Error(w, http.StatusBadRequest, msg)
		return
	}
	ctx := r.Context()
	m, err := s.svc.GetModel(ctx, cfg.Model)
	if err != nil {
		httpx.Error(w, http.StatusNotFound, "model not found")
		return
	}
	providerConfig, err := s.svc.ModelOpenAIConfig(ctx, m)
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "model status unavailable")
		return
	}
	status, md, err := s.svc.ModelStatus(ctx, m, providerConfig)
	if err != nil || status != platform.StatusReady {
		httpx.Error(w, http.StatusConflict, "model is not ready")
		return
	}
	if cfg.Route == routeDirect && dynamicload.Enabled(md) {
		httpx.Error(w, http.StatusConflict, "use the gateway for dynamically managed models")
		return
	}
	if !s.benchmarkRun.TryLock() {
		httpx.Error(w, http.StatusConflict, "Another benchmark is running. Try again when it finishes.")
		return
	}
	defer s.benchmarkRun.Unlock()
	if cfg.Route == routeDirect && !m.IsExternal() {
		// Re-check under the lock: dynamic loading may have been enabled since.
		current, err := s.svc.Deployment(ctx, cfg.Model)
		if err != nil || current == nil {
			httpx.Error(w, http.StatusServiceUnavailable, "could not verify deployment")
			return
		}
		if dynamicload.Enabled(current) {
			httpx.Error(w, http.StatusConflict, "use the gateway for dynamically managed models")
			return
		}
	}

	var report benchmarkReport
	runtimeName := m.Runtime
	if md != nil {
		if a := s.svc.ArtifactSummary(ctx, cfg.Model); a.Phase != platform.ArtifactRegistered && a.Phase != platform.ArtifactUnknown {
			report.Artifact, report.ArtifactSpec = a.Status, a.Spec
		}
		if md.Spec.Runtime != "" {
			runtimeName = md.Spec.Runtime
		}
		report.RuntimeImage = md.Spec.Image
		report.Deployment = platform.ToMap(&md.Spec)
		report.DeploymentUID, report.DeploymentGeneration = string(md.UID), md.Generation
	}
	if cfg.BypassCache && runtimeName != v1alpha1.RuntimeLlamaCPP {
		httpx.Error(w, http.StatusBadRequest, "Cache bypass is available for llama.cpp benchmarks")
		return
	}

	startedAt := time.Now().UTC()
	if !m.IsExternal() {
		// Greedy decoding makes runs comparable; providers may reject it.
		zero := 0
		report.Temperature = &zero
	}
	send := s.benchmarkSender(m, md, providerConfig, cfg, report.Temperature, request.GatewayKey)
	result, err := benchmark.Run(ctx, send, cfg)
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, err.Error())
		return
	}
	report.Input, report.Result = cfg, result
	report.ID = fmt.Sprintf("run-%d", startedAt.UnixNano())
	report.Timestamp = startedAt.Format(time.RFC3339)
	report.Errors = len(result.Samples) - result.Successes
	number, err := s.benchmarks.Save(ctx, report.ID, report.Timestamp, report)
	if err != nil {
		logger(r).Error("save benchmark", "id", report.ID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not save benchmark")
		return
	}
	report.RunNumber = number
	httpx.JSON(w, http.StatusCreated, report)
}

// benchmarkSender builds the request factory for a run. Gateway runs call this
// API through its Service so they exercise authentication and routing; the
// key is never persisted.
func (s *Server) benchmarkSender(m platform.Model, md *v1alpha1.ModelDeployment, providerConfig platform.OpenAIConfig, cfg benchmark.Input, temperature *int, gatewayKey string) platform.Sender {
	messages, _ := json.Marshal([]map[string]string{{"role": "user", "content": cfg.Prompt}})
	if cfg.Route == routeGateway {
		body := map[string]any{
			"model": cfg.Model, "messages": json.RawMessage(messages), "stream": true,
			"stream_options": map[string]bool{"include_usage": true}, "max_tokens": cfg.MaxTokens,
		}
		if cfg.BypassCache {
			body["cache_prompt"] = false
		}
		if temperature != nil {
			body["temperature"] = *temperature
		}
		payload, _ := json.Marshal(body)
		return func(ctx context.Context) (*http.Response, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.selfURL+platform.ChatCompletionsPath, bytes.NewReader(payload))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+gatewayKey)
			return s.svc.HTTP.Do(req)
		}
	}
	limit, _ := json.Marshal(cfg.MaxTokens)
	body := map[string]json.RawMessage{
		"messages":       messages,
		"stream":         json.RawMessage("true"),
		"stream_options": json.RawMessage(`{"include_usage":true}`),
	}
	if temperature != nil {
		body["temperature"] = json.RawMessage("0")
	}
	if cfg.BypassCache {
		body["cache_prompt"] = json.RawMessage("false")
	}
	return s.svc.Upstream(m, md, providerConfig, body, limit)
}

func (s *Server) benchmarkHistory(w http.ResponseWriter, r *http.Request) {
	items, err := s.benchmarks.Recent(r.Context())
	if err != nil {
		logger(r).Error("read benchmark history", "error", err)
		httpx.Error(w, http.StatusInternalServerError, "benchmark history unavailable")
		return
	}
	httpx.JSON(w, http.StatusOK, items)
}
