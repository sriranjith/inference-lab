package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	v1alpha1 "inference.local/lab/api/v1alpha1"
)

// ChatCompletionsPath is the OpenAI-compatible chat endpoint.
const ChatCompletionsPath = "/v1/chat/completions"

// DefaultOpenAIURL is the external provider chat completions endpoint.
const DefaultOpenAIURL = "https://api.openai.com" + ChatCompletionsPath

// Sender issues one upstream chat completion request.
type Sender func(context.Context) (*http.Response, error)

// runtimeModelName is the model name a hosted runtime serves: the model ID
// for prepared artifacts, or repository:quantization for llama.cpp downloads.
func runtimeModelName(m Model, md *v1alpha1.ModelDeployment) string {
	if md != nil && md.Spec.ArtifactRef != "" {
		return m.ID
	}
	return m.Repository + ":" + m.Quantization
}

// Upstream returns a request factory for model m so chat and benchmarks share
// routing and credentials. body is modified: the token limit and model are
// rewritten for the selected backend.
func (s *Service) Upstream(m Model, md *v1alpha1.ModelDeployment, cfg OpenAIConfig, body map[string]json.RawMessage, limit json.RawMessage) Sender {
	var endpoint, upstreamModel, apiKey string
	delete(body, "max_tokens")
	delete(body, "max_completion_tokens")
	if m.IsExternal() {
		endpoint, upstreamModel, apiKey = s.openAIURL(), m.OpenAIModel, cfg.APIKey
		body["max_completion_tokens"] = limit
		body["store"] = json.RawMessage("false")
	} else {
		endpoint, upstreamModel = s.RuntimeURL(m.ID)+ChatCompletionsPath, runtimeModelName(m, md)
		body["max_tokens"] = limit
	}
	body["model"], _ = json.Marshal(upstreamModel)
	payload, _ := json.Marshal(body)
	return func(ctx context.Context) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}
		return s.HTTP.Do(req)
	}
}

func (s *Service) openAIURL() string {
	if s.OpenAIURL != "" {
		return s.OpenAIURL
	}
	return DefaultOpenAIURL
}
