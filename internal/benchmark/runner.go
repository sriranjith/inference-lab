// Package benchmark measures OpenAI-compatible streaming completions.
package benchmark

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

type Input struct {
	Route          string  `json:"route,omitempty"`
	Model          string  `json:"model"`
	Requests       int     `json:"requests"`
	Concurrency    int     `json:"concurrency"`
	MaxTokens      int     `json:"maxTokens"`
	Prompt         string  `json:"prompt"`
	BypassCache    bool    `json:"bypassCache"`
	ExperimentID   string  `json:"experimentId,omitempty"`
	ExperimentName string  `json:"experimentName,omitempty"`
	TTFTSLOMs      float64 `json:"ttftSloMs,omitempty"`
	TPOTSLOMs      float64 `json:"tpotSloMs,omitempty"`
}

type Sample struct {
	TTFT           float64  `json:"ttftMs"`
	Latency        float64  `json:"latencyMs"`
	TPOT           *float64 `json:"tpotMs"`
	InputTokens    *int     `json:"inputTokens"`
	OutputTokens   *int     `json:"outputTokens"`
	CachedTokens   *int     `json:"cachedTokens"`
	UncachedTokens *int     `json:"uncachedTokens"`
	Prefill        *float64 `json:"prefillMs"`
	Decode         *float64 `json:"decodeMs"`
	FinishReason   string   `json:"finishReason,omitempty"`
	Error          string   `json:"error,omitempty"`
	ErrorKind      string   `json:"errorKind,omitempty"`
}

type Result struct {
	Warmup                Sample   `json:"warmup"`
	Samples               []Sample `json:"samples"`
	DurationSeconds       float64  `json:"durationSeconds"`
	Successes             int      `json:"successes"`
	RequestsPerSecond     float64  `json:"requestsPerSecond"`
	OutputTokensPerSecond *float64 `json:"outputTokensPerSecond"`
	P50TTFT               *float64 `json:"p50TtftMs"`
	P95TTFT               *float64 `json:"p95TtftMs"`
	P50Latency            *float64 `json:"p50LatencyMs"`
	P95Latency            *float64 `json:"p95LatencyMs"`
	P50TPOT               *float64 `json:"p50TpotMs"`
	P95TPOT               *float64 `json:"p95TpotMs"`
	P50Prefill            *float64 `json:"p50PrefillMs"`
	P50Decode             *float64 `json:"p50DecodeMs"`
	TPOTSamples           int      `json:"tpotSamples"`
	InputTokens           Count    `json:"inputTokens"`
	OutputTokens          Count    `json:"outputTokens"`
	CachedTokens          Count    `json:"cachedTokens"`
	UncachedTokens        Count    `json:"uncachedTokens"`
	CacheHitPercent       *float64 `json:"cacheHitPercent"`
}

type Count struct {
	Total   int `json:"total"`
	Samples int `json:"samples"`
}

func (c *Count) add(n *int) {
	if n != nil {
		c.Total += *n
		c.Samples++
	}
}

// Run sends one unmeasured warm-up, then executes the validated workload.
func Run(ctx context.Context, send func(context.Context) (*http.Response, error), cfg Input) (Result, error) {
	warmup := measure(ctx, send)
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
				results[index] = measure(ctx, send)
			}
		}()
	}
	for i := range results {
		select {
		case queue <- i:
		case <-ctx.Done():
			close(queue)
			wg.Wait()
			return Result{}, ctx.Err()
		}
	}
	close(queue)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	result := summarize(results, time.Since(start).Seconds())
	result.Warmup = warmup
	return result, nil
}

func summarize(results []Sample, seconds float64) Result {
	var ttfts, latencies, tpots, prefill, decode []float64
	result := Result{Samples: results, DurationSeconds: seconds}
	for _, sample := range results {
		if sample.Error != "" {
			continue
		}
		result.Successes++
		ttfts = append(ttfts, sample.TTFT)
		latencies = append(latencies, sample.Latency)
		if sample.TPOT != nil {
			tpots = append(tpots, *sample.TPOT)
		}
		if sample.Prefill != nil {
			prefill = append(prefill, *sample.Prefill)
		}
		if sample.Decode != nil {
			decode = append(decode, *sample.Decode)
		}
		result.InputTokens.add(sample.InputTokens)
		result.OutputTokens.add(sample.OutputTokens)
		if sample.UncachedTokens != nil {
			result.CachedTokens.add(sample.CachedTokens)
			result.UncachedTokens.add(sample.UncachedTokens)
		}
	}
	if total := result.CachedTokens.Total + result.UncachedTokens.Total; total > 0 {
		ratio := 100 * float64(result.CachedTokens.Total) / float64(total)
		result.CacheHitPercent = &ratio
	}
	result.RequestsPerSecond = float64(result.Successes) / seconds
	if result.Successes > 0 && result.OutputTokens.Samples == result.Successes {
		rate := float64(result.OutputTokens.Total) / seconds
		result.OutputTokensPerSecond = &rate
	}
	result.P50TTFT = percentile(ttfts, .5)
	result.P95TTFT = percentile(ttfts, .95)
	result.P50Latency = percentile(latencies, .5)
	result.P95Latency = percentile(latencies, .95)
	result.P50TPOT = percentile(tpots, .5)
	result.P95TPOT = percentile(tpots, .95)
	result.TPOTSamples = len(tpots)
	result.P50Prefill = percentile(prefill, .5)
	result.P50Decode = percentile(decode, .5)
	return result
}

func percentile(values []float64, p float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	sort.Float64s(values)
	return &values[int(math.Ceil(float64(len(values))*p))-1]
}

func measure(ctx context.Context, send func(context.Context) (*http.Response, error)) Sample {
	start := time.Now()
	result := Sample{}
	err := readStream(ctx, send, start, &result)
	if err != nil {
		result.Error = err.Error()
		var networkError net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkError) && networkError.Timeout()) {
			result.ErrorKind = "timeout"
		} else {
			result.ErrorKind = "error"
		}
		result.Latency = milliseconds(time.Since(start))
	}
	return result
}

func readStream(ctx context.Context, send func(context.Context) (*http.Response, error), start time.Time, result *Sample) error {
	response, err := send(ctx)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("upstream HTTP %d", response.StatusCode)
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	var firstContent, lastContent time.Time
	hasReasoning := false
	var cachedUsage *int
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			if firstContent.IsZero() {
				return fmt.Errorf("stream completed without visible content")
			}
			result.Latency = milliseconds(time.Since(start))
			if cachedUsage != nil {
				result.CachedTokens = cachedUsage
			}
			if result.InputTokens != nil && result.CachedTokens != nil {
				if *result.CachedTokens <= *result.InputTokens {
					uncached := *result.InputTokens - *result.CachedTokens
					result.UncachedTokens = &uncached
				} else {
					result.CachedTokens = nil
				}
			}
			if result.OutputTokens != nil && *result.OutputTokens > 1 && lastContent.After(firstContent) && !hasReasoning {
				tpot := milliseconds(lastContent.Sub(firstContent)) / float64(*result.OutputTokens-1)
				result.TPOT = &tpot
			}
			return nil
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					Refusal          string `json:"refusal"`
					Reasoning        string `json:"reasoning"`
					ReasoningContent string `json:"reasoning_content"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				CompletionTokens *int `json:"completion_tokens"`
				PromptTokens     *int `json:"prompt_tokens"`
				PromptDetails    *struct {
					CachedTokens *int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
				CompletionDetails *struct {
					ReasoningTokens int `json:"reasoning_tokens"`
				} `json:"completion_tokens_details"`
			} `json:"usage"`
			Timings *struct {
				CachedTokens *int     `json:"cache_n"`
				Prefill      *float64 `json:"prompt_ms"`
				Decode       *float64 `json:"predicted_ms"`
			} `json:"timings"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return fmt.Errorf("invalid stream data")
		}
		if chunk.Error != nil {
			return fmt.Errorf("upstream stream error: %s", chunk.Error.Message)
		}
		if chunk.Usage != nil {
			hasReasoning = hasReasoning || (chunk.Usage.CompletionDetails != nil && chunk.Usage.CompletionDetails.ReasoningTokens > 0)
			if tokens := chunk.Usage.PromptTokens; tokens != nil && *tokens >= 0 {
				result.InputTokens = tokens
			}
			if details := chunk.Usage.PromptDetails; details != nil && details.CachedTokens != nil && *details.CachedTokens >= 0 {
				cachedUsage = details.CachedTokens
			}
			if tokens := chunk.Usage.CompletionTokens; tokens != nil && *tokens >= 0 {
				result.OutputTokens = tokens
			}
		}
		if timings := chunk.Timings; timings != nil {
			if tokens := timings.CachedTokens; tokens != nil && *tokens >= 0 {
				result.CachedTokens = tokens
			}
			if timings.Prefill != nil && *timings.Prefill >= 0 {
				result.Prefill = timings.Prefill
			}
			if timings.Decode != nil && *timings.Decode >= 0 {
				result.Decode = timings.Decode
			}
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		if choice.FinishReason != "" {
			result.FinishReason = choice.FinishReason
		}
		hasReasoning = hasReasoning || choice.Delta.Reasoning != "" || choice.Delta.ReasoningContent != ""
		if choice.Delta.Content != "" || choice.Delta.Refusal != "" {
			lastContent = time.Now()
			if firstContent.IsZero() {
				firstContent = lastContent
				result.TTFT = milliseconds(firstContent.Sub(start))
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return fmt.Errorf("stream ended before [DONE]")
}

func milliseconds(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
