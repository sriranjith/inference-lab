package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"inference.local/lab/internal/benchmark"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func (s *server) benchmark(w http.ResponseWriter, r *http.Request) {
	var request struct {
		benchmark.Input
		GatewayKey string `json:"gatewayKey"`
	}
	if !decode(w, r, &request) {
		return
	}
	cfg := request.Input
	if cfg.Route == "" {
		cfg.Route = "direct"
	}
	if cfg.Route != "direct" && cfg.Route != "gateway" {
		fail(w, 400, "invalid benchmark route")
		return
	}
	if cfg.Route == "gateway" && request.GatewayKey == "" {
		fail(w, 400, "gateway client key required")
		return
	}
	if cfg.Requests < 1 || cfg.Requests > 30 || cfg.Concurrency < 1 || cfg.Concurrency > 4 || cfg.MaxTokens < 1 || cfg.MaxTokens > 256 || strings.TrimSpace(cfg.Prompt) == "" || len(cfg.Prompt) > 4000 {
		fail(w, 400, "Use 1–30 requests, concurrency 1–4, max tokens 1–256 and a prompt up to 4000 bytes")
		return
	}
	if len(cfg.ExperimentID) > 100 || len(cfg.ExperimentName) > 100 || (cfg.ExperimentID == "") != (cfg.ExperimentName == "") {
		fail(w, 400, "Experiment ID and name must both be supplied and at most 100 bytes")
		return
	}
	if cfg.TTFTSLOMs < 0 || cfg.TPOTSLOMs < 0 || (cfg.TTFTSLOMs == 0) != (cfg.TPOTSLOMs == 0) {
		fail(w, 400, "Specify both TTFT and TPOT SLOs as positive milliseconds, or leave both unset")
		return
	}
	m, err := s.get(r.Context(), cfg.Model)
	if err != nil {
		fail(w, 404, "model not found")
		return
	}
	providerConfig, err := s.modelOpenAIConfig(r.Context(), m)
	if err != nil {
		fail(w, 503, "model status unavailable")
		return
	}
	state, d, err := s.modelStatus(r.Context(), m, providerConfig)
	if err != nil || state != "READY" {
		fail(w, 409, "model is not ready")
		return
	}
	if cfg.Route == "direct" && dynamicEnabled(d) {
		fail(w, 409, "use the gateway for dynamically managed models")
		return
	}
	if !s.benchmarkRun.TryLock() {
		fail(w, 409, "Another benchmark is running. Try again when it finishes.")
		return
	}
	defer s.benchmarkRun.Unlock()
	if cfg.Route == "direct" && m.OpenAIModel == "" {
		current, err := s.deployments.Get(r.Context(), cfg.Model, metav1.GetOptions{})
		if err != nil {
			fail(w, 503, "could not verify deployment")
			return
		}
		if dynamicEnabled(current) {
			fail(w, 409, "use the gateway for dynamically managed models")
			return
		}
	}
	var artifact, artifactSpec map[string]any
	if d != nil && s.artifacts != nil {
		if a, e := s.artifacts.Get(r.Context(), cfg.Model, metav1.GetOptions{}); e == nil {
			artifact, _, _ = unstructured.NestedMap(a.Object, "status")
			artifactSpec, _, _ = unstructured.NestedMap(a.Object, "spec")
		}
	}
	runtime := m.Runtime
	var image, deploymentUID string
	var generation int64
	var deployment map[string]any
	if d != nil {
		if deployedRuntime, _, _ := unstructured.NestedString(d.Object, "spec", "runtime"); deployedRuntime != "" {
			runtime = deployedRuntime
		}
		image, _, _ = unstructured.NestedString(d.Object, "spec", "image")
		deployment, _, _ = unstructured.NestedMap(d.Object, "spec")
		deploymentUID, generation = string(d.GetUID()), d.GetGeneration()
	}
	if cfg.BypassCache && runtime != "llama-cpp" {
		fail(w, 400, "Cache bypass is available for llama.cpp benchmarks")
		return
	}
	startedAt := time.Now().UTC()
	messages, _ := json.Marshal([]map[string]string{{"role": "user", "content": cfg.Prompt}})
	limit, _ := json.Marshal(cfg.MaxTokens)
	body := map[string]json.RawMessage{
		"messages":       messages,
		"stream":         json.RawMessage("true"),
		"stream_options": json.RawMessage(`{"include_usage":true}`),
	}
	var temperature *int
	if m.OpenAIModel == "" {
		zero := 0
		temperature = &zero
		body["temperature"] = json.RawMessage("0")
	}
	if cfg.BypassCache {
		body["cache_prompt"] = json.RawMessage("false")
	}
	send := s.completion(m, d, providerConfig, body, limit)
	if cfg.Route == "gateway" {
		gatewayBody := map[string]any{"model": cfg.Model, "messages": json.RawMessage(messages), "stream": true, "stream_options": map[string]bool{"include_usage": true}, "max_tokens": cfg.MaxTokens}
		if cfg.BypassCache {
			gatewayBody["cache_prompt"] = false
		}
		if temperature != nil {
			gatewayBody["temperature"] = *temperature
		}
		payload, _ := json.Marshal(gatewayBody)
		send = func(ctx context.Context) (*http.Response, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://platform-api."+s.namespace+".svc.cluster.local:8080/v1/chat/completions", bytes.NewReader(payload))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+request.GatewayKey)
			return s.client.Do(req)
		}
	}
	result, err := benchmark.Run(r.Context(), send, cfg)
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	id := fmt.Sprintf("run-%d", startedAt.UnixNano())
	timestamp := startedAt.Format(time.RFC3339)
	report := struct {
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
	}{
		Input:                cfg,
		Result:               result,
		ID:                   id,
		Timestamp:            timestamp,
		Temperature:          temperature,
		Errors:               len(result.Samples) - result.Successes,
		Deployment:           deployment,
		DeploymentUID:        deploymentUID,
		DeploymentGeneration: generation,
		RuntimeImage:         image,
		Artifact:             artifact,
		ArtifactSpec:         artifactSpec,
	}
	number, err := s.benchmarks.save(r.Context(), id, timestamp, report)
	if err != nil {
		log.Printf("save benchmark %s: %v", id, err)
		fail(w, 500, "could not save benchmark")
		return
	}
	report.RunNumber = number
	output(w, 201, report)
}

func (s *server) benchmarkHistory(w http.ResponseWriter, r *http.Request) {
	items, err := s.benchmarks.recent(r.Context())
	if err != nil {
		log.Printf("read benchmark history: %v", err)
		fail(w, 500, "benchmark history unavailable")
		return
	}
	output(w, 200, items)
}
