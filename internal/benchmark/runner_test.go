package benchmark

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestMeasureUsesCompletionMarkerAndReportedUsage(t *testing.T) {
	stream := `data: {"choices":[{"delta":{"role":"assistant"}}]}
data: {"choices":[{"delta":{"content":"Hello"}}]}
data: {"choices":[{"delta":{"content":" there"},"finish_reason":"length"}]}
data: {"timings":{"cache_n":14,"prompt_ms":200,"predicted_ms":400},"usage":{"completion_tokens":3,"prompt_tokens":17,"prompt_tokens_details":{"cached_tokens":16}}}
data: [DONE]
data: invalid content after completion
`
	result := measure(t.Context(), func(context.Context) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(stream))}, nil
	})
	if result.Error != "" || result.OutputTokens == nil || *result.OutputTokens != 3 ||
		result.InputTokens == nil || *result.InputTokens != 17 || result.FinishReason != "length" ||
		result.TPOT == nil || *result.TPOT <= 0 || result.Latency < result.TTFT ||
		result.CachedTokens == nil || *result.CachedTokens != 16 ||
		result.UncachedTokens == nil || *result.UncachedTokens != 1 ||
		result.Prefill == nil || *result.Prefill != 200 || result.Decode == nil || *result.Decode != 400 {
		t.Fatalf("unexpected sample: %+v", result)
	}
}

func TestSummarizeUsesSuccessesAndNearestRank(t *testing.T) {
	var samples []Sample
	output := 2
	for i := 1; i <= 20; i++ {
		samples = append(samples, Sample{TTFT: float64(i), Latency: float64(i + 100), OutputTokens: &output})
	}
	samples = append(samples, Sample{Error: "stream truncated", TTFT: 1000, Latency: 1000})
	result := summarize(samples, 2)
	if result.Successes != 20 || result.RequestsPerSecond != 10 || *result.OutputTokensPerSecond != 20 ||
		*result.P50TTFT != 10 || *result.P95TTFT != 19 || *result.P95Latency != 119 {
		t.Fatalf("unexpected summary: %+v", result)
	}
	samples[0].OutputTokens = nil
	if result := summarize(samples, 2); result.OutputTokensPerSecond != nil {
		t.Fatal("reported token throughput with incomplete usage")
	}
}

func TestSummarizeUsesOnlyPairedCacheCounts(t *testing.T) {
	input, cached, uncached, zero := 20, 15, 5, 0
	samples := []Sample{
		{InputTokens: &input, CachedTokens: &cached, UncachedTokens: &uncached},
		{InputTokens: &input},
		{InputTokens: &input, CachedTokens: &zero, UncachedTokens: &input},
		{InputTokens: &input, Error: "failed"},
	}
	result := summarize(samples, 1)
	if result.InputTokens.Total != 60 || result.InputTokens.Samples != 3 ||
		result.CachedTokens.Total != 15 || result.CachedTokens.Samples != 2 ||
		result.UncachedTokens.Total != 25 || result.CacheHitPercent == nil || *result.CacheHitPercent != 37.5 {
		t.Fatalf("unexpected cache summary: %+v", result)
	}
}

func TestMeasureClassifiesTimeouts(t *testing.T) {
	result := measure(t.Context(), func(context.Context) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})
	if result.ErrorKind != "timeout" || result.Error == "" {
		t.Fatalf("expected timeout classification, got %+v", result)
	}
}
