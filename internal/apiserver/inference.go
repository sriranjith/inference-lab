package apiserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/dynamicload"
	"inference.local/lab/internal/httpx"
	"inference.local/lab/internal/platform"
)

const (
	defaultMaxTokens  = 256
	maxTokensLimit    = 1024
	loadPollInterval  = 2 * time.Second
	maxStreamLine     = 2 << 20
	maxProviderErrors = 16 << 10
)

func logger(r *http.Request) *slog.Logger {
	return slog.Default().With("path", r.URL.Path)
}

// tokenLimit returns the single output token limit of a chat request.
func tokenLimit(body map[string]json.RawMessage) (json.RawMessage, int, string) {
	limit := body["max_tokens"]
	if alternate := body["max_completion_tokens"]; len(alternate) > 0 {
		if len(limit) > 0 {
			return nil, 0, "specify only one token limit"
		}
		limit = alternate
	}
	if len(limit) == 0 {
		limit = json.RawMessage(fmt.Sprint(defaultMaxTokens))
	}
	var n int
	if json.Unmarshal(limit, &n) != nil || n < 1 || n > maxTokensLimit {
		return nil, 0, fmt.Sprintf("token limit must be between 1 and %d", maxTokensLimit)
	}
	return limit, n, ""
}

// chatCompletions implements POST /v1/chat/completions for hosted and
// external models, waking dynamically loaded deployments on demand.
func (s *Server) chatCompletions(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if !httpx.Decode(w, r, &body) {
		return
	}
	var id string
	_ = json.Unmarshal(body["model"], &id)
	ctx := r.Context()
	m, err := s.svc.GetModel(ctx, id)
	switch {
	case apierrors.IsNotFound(err):
		httpx.Error(w, http.StatusNotFound, "model not found")
		return
	case err != nil:
		httpx.Error(w, http.StatusInternalServerError, "catalog unavailable")
		return
	}
	cfg, err := s.svc.ModelOpenAIConfig(ctx, m)
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "model status unavailable")
		return
	}
	if m.IsExternal() && !cfg.Visible(ctx) {
		httpx.Error(w, http.StatusNotFound, "model not found")
		return
	}
	status, md, err := s.svc.ModelStatus(ctx, m, cfg)
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "model status unavailable")
		return
	}
	dynamic := dynamicload.Enabled(md)
	if status != platform.StatusReady && !dynamic {
		httpx.Error(w, http.StatusServiceUnavailable, "model is not ready: "+status)
		return
	}
	limit, _, msg := tokenLimit(body)
	if msg != "" {
		httpx.Error(w, http.StatusBadRequest, msg)
		return
	}
	if dynamic {
		release, err := dynamicload.Acquire(ctx, s.client, s.svc.Key(id))
		if err != nil {
			httpx.Error(w, http.StatusServiceUnavailable, "could not start model")
			return
		}
		defer release()
		if md, status = s.awaitReady(ctx, w, id); status != platform.StatusReady {
			return
		}
	}

	resp, err := s.svc.Upstream(m, md, cfg, body, limit)(ctx)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			httpx.Error(w, http.StatusGatewayTimeout, "inference deadline exceeded")
			return
		}
		httpx.Error(w, http.StatusBadGateway, "model server unavailable")
		return
	}
	defer resp.Body.Close()
	if m.IsExternal() {
		var stream bool
		_ = json.Unmarshal(body["stream"], &stream)
		writeProviderCompletion(w, resp, m.ID, stream)
		return
	}
	relay(w, r, resp)
}

// awaitReady polls a waking deployment, writing an error response unless it
// becomes ready.
func (s *Server) awaitReady(ctx context.Context, w http.ResponseWriter, id string) (*v1alpha1.ModelDeployment, platform.Status) {
	for {
		status, md, err := s.svc.DeploymentStatus(ctx, id)
		switch {
		case err != nil:
			httpx.Error(w, http.StatusServiceUnavailable, "model status unavailable")
			return nil, platform.StatusUnknown
		case status == platform.StatusReady:
			return md, status
		case status == platform.StatusFailed || status == platform.StatusStopping || status == platform.StatusNotDeployed:
			httpx.Error(w, http.StatusServiceUnavailable, "model failed to load: "+status)
			return nil, status
		}
		select {
		case <-ctx.Done():
			httpx.Error(w, http.StatusGatewayTimeout, "timed out waiting for model to load")
			return nil, platform.StatusUnknown
		case <-time.After(loadPollInterval):
		}
	}
}

// relay streams a hosted runtime response to the client, flushing each chunk.
func relay(w http.ResponseWriter, r *http.Request, resp *http.Response) {
	w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(resp.StatusCode)
	rc := http.NewResponseController(w)
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = rc.Flush()
		}
		if err != nil {
			if err != io.EOF {
				logger(r).Warn("inference stream interrupted", "error", err)
			}
			return
		}
	}
}

// writeProviderCompletion relays an external provider response, replacing
// the upstream model ID with the catalog alias and hiding provider details.
func writeProviderCompletion(w http.ResponseWriter, resp *http.Response, alias string, stream bool) {
	w.Header().Set("Cache-Control", "no-cache")
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusTooManyRequests:
		writeProviderLimit(w, resp)
		return
	case http.StatusBadRequest:
		httpx.Error(w, http.StatusBadRequest, "model could not process the request")
		return
	default:
		httpx.Error(w, http.StatusBadGateway, "model server unavailable")
		return
	}

	if !stream {
		var completion map[string]json.RawMessage
		if err := json.NewDecoder(resp.Body).Decode(&completion); err != nil || completion == nil {
			httpx.Error(w, http.StatusBadGateway, "invalid model response")
			return
		}
		completion["model"], _ = json.Marshal(alias)
		delete(completion, "system_fingerprint")
		httpx.JSON(w, http.StatusOK, completion)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	rc := http.NewResponseController(w)
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), maxStreamLine)
	modelID, _ := json.Marshal(alias)
	for scanner.Scan() {
		data, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			_ = rc.Flush()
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
		_ = rc.Flush()
	}
	_, _ = fmt.Fprint(w, "data: {\"error\":{\"message\":\"model response interrupted\"}}\n\n")
	_ = rc.Flush()
}

// writeProviderLimit distinguishes exhausted quota from transient rate
// limits without exposing provider messages.
func writeProviderLimit(w http.ResponseWriter, resp *http.Response) {
	var body struct {
		Error struct {
			Code string `json:"code"`
			Type string `json:"type"`
		} `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, maxProviderErrors)).Decode(&body) == nil &&
		(body.Error.Code == "insufficient_quota" || body.Error.Type == "insufficient_quota") {
		httpx.Error(w, http.StatusTooManyRequests, "model API quota is exhausted; check billing and usage limits in the provider account")
		return
	}
	if retryAfter := resp.Header.Get("Retry-After"); retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	httpx.Error(w, http.StatusTooManyRequests, "model rate limit reached, try again shortly")
}
