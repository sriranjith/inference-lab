package platform

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	"inference.local/lab/internal/benchmark"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func (s *server) benchmark(w http.ResponseWriter, r *http.Request) {
	var cfg benchmark.Input
	if !decode(w, r, &cfg) {
		return
	}
	if cfg.Requests < 1 || cfg.Requests > 30 || cfg.Concurrency < 1 || cfg.Concurrency > 4 || cfg.MaxTokens < 1 || cfg.MaxTokens > 256 || len(cfg.Prompt) < 1 || len(cfg.Prompt) > 4000 {
		fail(w, 400, "Use 1–30 requests, concurrency 1–4, max tokens 1–256 and a prompt up to 4000 characters")
		return
	}
	m, err := s.get(r.Context(), cfg.Model)
	if err != nil {
		fail(w, 404, "model not found")
		return
	}
	state, d, err := s.status(r.Context(), cfg.Model)
	if err != nil || state != "READY" {
		fail(w, 409, "model is not ready")
		return
	}
	result, err := benchmark.Run(r.Context(), s.client, s.runtimeURL(cfg.Model)+chatCompletionsPath, runtimeModelName(m, d), cfg)
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	var artifact map[string]interface{}
	if s.artifacts != nil {
		if a, e := s.artifacts.Get(r.Context(), cfg.Model, metav1.GetOptions{}); e == nil {
			artifact, _, _ = unstructured.NestedMap(a.Object, "status")
		}
	}
	image, _, _ := unstructured.NestedString(d.Object, "spec", "image")
	report := map[string]any{
		"model":                 cfg.Model,
		"timestamp":             time.Now().UTC().Format(time.RFC3339),
		"requests":              cfg.Requests,
		"concurrency":           cfg.Concurrency,
		"prompt":                cfg.Prompt,
		"maxTokens":             cfg.MaxTokens,
		"temperature":           0,
		"warmup":                1,
		"durationSeconds":       result.DurationSeconds,
		"successes":             result.Successes,
		"errors":                len(result.Samples) - result.Successes,
		"requestsPerSecond":     result.RequestsPerSecond,
		"outputTokensPerSecond": result.OutputTokensPerSecond,
		"p50TtftMs":             result.P50TTFT,
		"p95TtftMs":             result.P95TTFT,
		"p95LatencyMs":          result.P95Latency,
		"runtimeImage":          image,
		"artifact":              artifact,
		"samples":               result.Samples,
	}
	raw, err := json.Marshal(report)
	if err != nil {
		fail(w, 500, "could not encode benchmark")
		return
	}
	var fields map[string]interface{}
	if err = json.Unmarshal(raw, &fields); err != nil {
		fail(w, 500, "could not encode benchmark")
		return
	}
	id := fmt.Sprintf("run-%d", time.Now().UnixNano())
	obj := newResource("BenchmarkRun", id, s.namespace, map[string]any{"report": fields})
	_, err = s.benchmarks.Create(r.Context(), obj, metav1.CreateOptions{})
	if err != nil {
		fail(w, 500, "could not save benchmark")
		return
	}
	report["id"] = id
	output(w, 201, report)
}
func (s *server) benchmarkHistory(w http.ResponseWriter, r *http.Request) {
	runs, err := s.benchmarks.List(r.Context(), metav1.ListOptions{})
	if err != nil {
		fail(w, 500, "benchmark history unavailable")
		return
	}
	sort.Slice(runs.Items, func(i, j int) bool { return runs.Items[i].GetName() > runs.Items[j].GetName() })
	items := []map[string]interface{}{}
	for _, run := range runs.Items {
		if len(items) == 30 {
			break
		}
		report, _, err := unstructured.NestedMap(run.Object, "spec", "report")
		if err != nil || report == nil {
			continue
		}
		report["id"] = run.GetName()
		items = append(items, report)
	}
	output(w, 200, items)
}
