package platform

import (
	"bufio"
	"context"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

var wantedMetrics = map[string]string{"vllm:num_requests_running": "requestsRunning", "vllm:num_requests_waiting": "requestsWaiting", "vllm:kv_cache_usage_perc": "kvCacheUsage", "vllm:prompt_tokens_total": "promptTokens", "vllm:generation_tokens_total": "generationTokens", "vllm:time_to_first_token_seconds_sum": "ttftSumSeconds", "vllm:time_to_first_token_seconds_count": "ttftCount", "vllm:e2e_request_latency_seconds_sum": "latencySumSeconds", "vllm:e2e_request_latency_seconds_count": "latencyCount"}

func parseMetrics(r io.Reader) (map[string]float64, error) {
	out := map[string]float64{}
	scan := bufio.NewScanner(io.LimitReader(r, 4<<20))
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
		name := fields[0]
		if i := strings.IndexByte(name, '{'); i >= 0 {
			name = name[:i]
		}
		key, ok := wantedMetrics[name]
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
func (s *server) runtimeMetrics(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := s.get(r.Context(), id)
	if err != nil {
		fail(w, 404, "model not found")
		return
	}
	state, deployment, err := s.status(r.Context(), id)
	if err != nil || state != "READY" {
		fail(w, 409, "model is not ready")
		return
	}
	runtimeName, _, _ := unstructured.NestedString(deployment.Object, "spec", "runtime")
	if runtimeName != "vllm" {
		fail(w, 400, "metrics are available for vLLM deployments")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", s.runtimeURL(id)+"/metrics", nil)
	if err != nil {
		fail(w, 500, "invalid metrics request")
		return
	}
	resp, err := s.client.Do(req)
	if err != nil {
		fail(w, 502, "runtime metrics unavailable")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		fail(w, 502, "runtime metrics unavailable")
		return
	}
	values, err := parseMetrics(resp.Body)
	if err != nil {
		fail(w, 502, "could not read runtime metrics")
		return
	}
	output(w, 200, map[string]interface{}{"values": values, "source": "One backend replica selected by the Service; counters reset when it restarts.", "timestamp": time.Now().UTC().Format(time.RFC3339)})
}
