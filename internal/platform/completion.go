package platform

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const chatCompletionsPath = "/v1/chat/completions"
const openAIChatURL = "https://api.openai.com" + chatCompletionsPath

func (s *server) hostedModel(w http.ResponseWriter, r *http.Request, id string) (model, bool) {
	m, err := s.get(r.Context(), id)
	switch {
	case apierrors.IsNotFound(err):
		fail(w, 404, "model not found")
	case err != nil:
		fail(w, 500, "catalog unavailable")
	case m.OpenAIModel != "":
		fail(w, 409, "this model has no cluster workload")
	default:
		return m, true
	}
	return model{}, false
}

func (s *server) runtimeURL(modelID string) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:8080", modelID, s.namespace)
}

func runtimeModelName(m model, deployment *unstructured.Unstructured) string {
	if ref, _, _ := unstructured.NestedString(deployment.Object, "spec", "artifactRef"); ref != "" {
		return m.ID
	}
	return m.Repository + ":" + m.Quantization
}

// completion creates a request factory so chat and benchmarks use the same model routing and credentials.
func (s *server) completion(m model, deployment *unstructured.Unstructured, cfg openAIConfig, body map[string]json.RawMessage, limit json.RawMessage) func(context.Context) (*http.Response, error) {
	var endpoint, upstreamModel, apiKey string
	delete(body, "max_tokens")
	delete(body, "max_completion_tokens")
	if m.OpenAIModel != "" {
		endpoint, upstreamModel, apiKey = openAIChatURL, m.OpenAIModel, cfg.apiKey
		body["max_completion_tokens"] = limit
		body["store"] = json.RawMessage("false")
	} else {
		endpoint, upstreamModel = s.runtimeURL(m.ID)+chatCompletionsPath, runtimeModelName(m, deployment)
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
		return s.client.Do(req)
	}
}

func writeOpenAICompletion(w http.ResponseWriter, resp *http.Response, alias string, stream bool) {
	w.Header().Set("Cache-Control", "no-cache")
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusTooManyRequests:
		writeCompletionLimit(w, resp)
		return
	case http.StatusBadRequest:
		fail(w, http.StatusBadRequest, "model could not process the request")
		return
	default:
		fail(w, http.StatusBadGateway, "model server unavailable")
		return
	}

	if !stream {
		var completion map[string]json.RawMessage
		if err := json.NewDecoder(resp.Body).Decode(&completion); err != nil || completion == nil {
			fail(w, http.StatusBadGateway, "invalid model response")
			return
		}
		completion["model"], _ = json.Marshal(alias)
		delete(completion, "system_fingerprint")
		output(w, http.StatusOK, completion)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	modelID, _ := json.Marshal(alias)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			_ = http.NewResponseController(w).Flush()
			return
		}
		var chunk map[string]json.RawMessage
		if json.Unmarshal([]byte(data), &chunk) != nil || chunk == nil || len(chunk["error"]) > 0 {
			break
		}
		chunk["model"] = modelID
		delete(chunk, "system_fingerprint")
		payload, _ := json.Marshal(chunk)
		if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
			return
		}
		_ = http.NewResponseController(w).Flush()
	}
	_, _ = fmt.Fprint(w, "data: {\"error\":{\"message\":\"model response interrupted\"}}\n\n")
	_ = http.NewResponseController(w).Flush()
}

func writeCompletionLimit(w http.ResponseWriter, resp *http.Response) {
	var body struct {
		Error struct {
			Code string `json:"code"`
			Type string `json:"type"`
		} `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&body) == nil {
		if body.Error.Code == "insufficient_quota" || body.Error.Type == "insufficient_quota" {
			fail(w, http.StatusTooManyRequests, "model API quota is exhausted; check billing and usage limits in the provider account")
			return
		}
	}
	if retryAfter := resp.Header.Get("Retry-After"); retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	fail(w, http.StatusTooManyRequests, "model rate limit reached, try again shortly")
}
