package platform

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	maxMetricsBytes = 4 << 20
	metricsTimeout  = 5 * time.Second
)

// runtimeMetrics maps vLLM Prometheus metric names to API keys.
var runtimeMetrics = map[string]string{
	"vllm:num_requests_running":              "requestsRunning",
	"vllm:num_requests_waiting":              "requestsWaiting",
	"vllm:kv_cache_usage_perc":               "kvCacheUsage",
	"vllm:prompt_tokens_total":               "promptTokens",
	"vllm:generation_tokens_total":           "generationTokens",
	"vllm:time_to_first_token_seconds_sum":   "ttftSumSeconds",
	"vllm:time_to_first_token_seconds_count": "ttftCount",
	"vllm:e2e_request_latency_seconds_sum":   "latencySumSeconds",
	"vllm:e2e_request_latency_seconds_count": "latencyCount",
}

// ParseRuntimeMetrics extracts the supported vLLM metrics from Prometheus
// text format. Series are summed across labels, except KV cache usage, which
// reports the maximum.
func ParseRuntimeMetrics(r io.Reader) (map[string]float64, error) {
	out := map[string]float64{}
	scan := bufio.NewScanner(io.LimitReader(r, maxMetricsBytes))
	scan.Buffer(make([]byte, 4096), 1<<20)
	for scan.Scan() {
		line := scan.Text()
		if line == "" || line[0] == '#' {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name, _, _ := strings.Cut(fields[0], "{")
		key, ok := runtimeMetrics[name]
		if !ok {
			continue
		}
		value, err := strconv.ParseFloat(fields[1], 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		if key == "kvCacheUsage" {
			if old, ok := out[key]; !ok || value > old {
				out[key] = value
			}
		} else {
			out[key] += value
		}
	}
	return out, scan.Err()
}

// FetchRuntimeMetrics scrapes one replica of the model server Service.
func (s *Service) FetchRuntimeMetrics(ctx context.Context, id string) (map[string]float64, error) {
	ctx, cancel := context.WithTimeout(ctx, metricsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.RuntimeURL(id)+"/metrics", nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("runtime metrics: HTTP %d", resp.StatusCode)
	}
	return ParseRuntimeMetrics(resp.Body)
}
