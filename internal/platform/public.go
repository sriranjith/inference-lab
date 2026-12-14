package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

type publicInferenceKey struct{}

// PublicHandler restricts the internet-facing API and allows the Pages origin.
func PublicHandler(next http.Handler, origin, adminKey string) (http.Handler, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || origin != "https://"+u.Host {
		return nil, errors.New("INFERENCE_LAB_PUBLIC_ORIGIN must be an HTTPS origin without a path")
	}
	if _, err := hex.DecodeString(adminKey); err != nil || len(adminKey) != 64 {
		return nil, errors.New("INFERENCE_LAB_ADMIN_KEY must be a 32-byte hex key")
	}
	expected := sha256.Sum256([]byte("Bearer " + adminKey))
	inferenceRate := rate.NewLimiter(rate.Every(6*time.Second), 2)
	catalogRate := rate.NewLimiter(rate.Limit(10), 20)
	inFlight := make(chan struct{}, 2)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		w.Header().Set("Cache-Control", "no-store")
		if requestOrigin := r.Header.Get("Origin"); requestOrigin != "" {
			if requestOrigin != origin {
				fail(w, http.StatusForbidden, "origin not allowed")
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Expose-Headers", "X-Inference-Route, X-Inference-Target, X-Inference-Routing-Signal")
		}
		if r.URL.RawPath != "" || r.URL.Path != path.Clean(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		method := r.Method
		if method == http.MethodOptions {
			method = r.Header.Get("Access-Control-Request-Method")
		}
		publicCatalog := method == http.MethodGet && r.URL.Path == "/api/catalog/ready"
		inference := method == http.MethodPost && r.URL.Path == chatCompletionsPath
		gatewayInference := method == http.MethodPost && r.URL.Path == "/gateway/v1/chat/completions"
		health := method == http.MethodGet && r.URL.Path == "/healthz"
		admin := strings.HasPrefix(r.URL.Path, "/api/admin/") &&
			(method == http.MethodGet || method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete)
		if !publicCatalog && !inference && !gatewayInference && !health && !admin {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", method)
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if admin {
			supplied := sha256.Sum256([]byte(r.Header.Get("Authorization")))
			if subtle.ConstantTimeCompare(supplied[:], expected[:]) != 1 {
				w.Header().Set("WWW-Authenticate", "Bearer")
				fail(w, http.StatusUnauthorized, "a valid admin key is required")
				return
			}
		}
		if publicCatalog && !catalogRate.Allow() {
			w.Header().Set("Retry-After", "1")
			fail(w, http.StatusTooManyRequests, "catalog busy, try again shortly")
			return
		}
		if inference || gatewayInference {
			select {
			case inFlight <- struct{}{}:
				defer func() { <-inFlight }()
			default:
				w.Header().Set("Retry-After", "6")
				fail(w, http.StatusTooManyRequests, "inference busy, try again shortly")
				return
			}
			if !inferenceRate.Allow() {
				w.Header().Set("Retry-After", "6")
				fail(w, http.StatusTooManyRequests, "inference busy, try again shortly")
				return
			}
			if !limitPublicPrompt(w, r) {
				return
			}
		}
		if inference || gatewayInference || publicCatalog {
			r = r.WithContext(context.WithValue(r.Context(), publicInferenceKey{}, true))
		}
		next.ServeHTTP(w, r)
	}), nil
}

func limitPublicPrompt(w http.ResponseWriter, r *http.Request) bool {
	var request struct {
		Model     string `json:"model"`
		MaxTokens int    `json:"max_tokens"`
		Stream    bool   `json:"stream"`
		Messages  []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF ||
		!modelID.MatchString(request.Model) || len(request.Model) > 50 ||
		request.MaxTokens < 1 || request.MaxTokens > 128 || !request.Stream ||
		len(request.Messages) != 1 || request.Messages[0].Role != "user" ||
		strings.TrimSpace(request.Messages[0].Content) == "" || len(request.Messages[0].Content) > 4096 {
		fail(w, http.StatusBadRequest, "use one user prompt up to 4096 bytes and stream 1–128 output tokens")
		return false
	}
	body, _ := json.Marshal(request)
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	return true
}
