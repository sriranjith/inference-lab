// Package benchmark measures OpenAI-compatible streaming completions.
package benchmark

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

type Input struct {
	Model       string `json:"model"`
	Requests    int    `json:"requests"`
	Concurrency int    `json:"concurrency"`
	MaxTokens   int    `json:"maxTokens"`
	Prompt      string `json:"prompt"`
}
type Sample struct {
	TTFT     float64 `json:"ttftMs"`
	Latency  float64 `json:"latencyMs"`
	Tokens   int     `json:"tokens"`
	HasUsage bool    `json:"hasUsage"`
	Error    string  `json:"error,omitempty"`
}

type Result struct {
	Samples               []Sample
	DurationSeconds       float64
	Successes             int
	RequestsPerSecond     float64
	OutputTokensPerSecond *float64
	P50TTFT               *float64
	P95TTFT               *float64
	P95Latency            *float64
}

// Run sends one unmeasured warm-up, then executes the validated workload.
func Run(ctx context.Context, client *http.Client, target, runtimeModel string, cfg Input) (Result, error) {
	payload, _ := json.Marshal(map[string]any{
		"model":          runtimeModel,
		"messages":       []map[string]string{{"role": "user", "content": cfg.Prompt}},
		"max_tokens":     cfg.MaxTokens,
		"temperature":    0,
		"stream":         true,
		"stream_options": map[string]bool{"include_usage": true},
	})

	warmup := measure(ctx, client, target, payload)
	if warmup.Error != "" {
		return Result{}, fmt.Errorf("benchmark warmup failed: %s", warmup.Error)
	}
	results := make([]Sample, cfg.Requests)
	queue := make(chan int)
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < cfg.Concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range queue {
				results[index] = measure(ctx, client, target, payload)
			}
		}()
	}
	for i := range results {
		queue <- i
	}
	close(queue)
	wg.Wait()
	seconds := time.Since(start).Seconds()
	var ttfts, latencies []float64
	success, tokens := 0, 0
	hasUsage := true
	for _, sample := range results {
		if sample.Error == "" {
			success++
			ttfts = append(ttfts, sample.TTFT)
			latencies = append(latencies, sample.Latency)
			tokens += sample.Tokens
			hasUsage = hasUsage && sample.HasUsage
		}
	}
	pct := func(v []float64, p float64) *float64 {
		if len(v) == 0 {
			return nil
		}
		sort.Float64s(v)
		i := int(float64(len(v)-1)*p + 0.999999)
		return &v[i]
	}
	var tokenRate *float64
	if success > 0 && hasUsage {
		rate := float64(tokens) / seconds
		tokenRate = &rate
	}

	return Result{
		Samples:               results,
		DurationSeconds:       seconds,
		Successes:             success,
		RequestsPerSecond:     float64(success) / seconds,
		OutputTokensPerSecond: tokenRate,
		P50TTFT:               pct(ttfts, .5),
		P95TTFT:               pct(ttfts, .95),
		P95Latency:            pct(latencies, .95),
	}, nil
}

func measure(ctx context.Context, client *http.Client, target string, payload []byte) Sample {
	start := time.Now()
	result := Sample{}
	req, e := http.NewRequestWithContext(ctx, "POST", target, bytes.NewReader(payload))
	if e != nil {
		result.Error = e.Error()
		return result
	}
	req.Header.Set("Content-Type", "application/json")
	response, e := client.Do(req)
	if e != nil {
		result.Error = e.Error()
		return result
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		result.Error = fmt.Sprintf("upstream HTTP %d", response.StatusCode)
		return result
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	done := false
	hasFirst := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			done = true
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				CompletionTokens int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			result.Error = "invalid stream data"
			return result
		}
		if chunk.Usage != nil {
			result.HasUsage = true
			result.Tokens = chunk.Usage.CompletionTokens
		}
		if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" && !hasFirst {
			hasFirst = true
			result.TTFT = float64(time.Since(start).Microseconds()) / 1000
		}
	}
	result.Latency = float64(time.Since(start).Microseconds()) / 1000
	if e := scanner.Err(); e != nil {
		result.Error = e.Error()
	} else if !hasFirst || !done {
		result.Error = "incomplete streaming response"
	}
	return result
}
