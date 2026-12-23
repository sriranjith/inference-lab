package apiserver

import (
	"bytes"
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

	"inference.local/lab/internal/gateway"
	"inference.local/lab/internal/httpx"
	"inference.local/lab/internal/platform"
	"inference.local/lab/internal/validation"
)

// Public request limits.
const (
	publicMaxBody      = 16 << 10
	publicMaxTokens    = 128
	publicMaxPrompt    = 4096
	publicMaxInFlight  = 2
	publicRetryAfter   = "6"
	adminKeyHexLength  = 64
	publicExposeHeader = gateway.HeaderRoute + ", " + gateway.HeaderTarget + ", " + gateway.HeaderRoutingSignal
)

// Public restricts an internet-facing API: only the ready catalog, inference
// and health are anonymous; /api/admin requires the admin bearer key. CORS is
// allowed for origin only.
func Public(next http.Handler, origin, adminKey string) (http.Handler, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || origin != "https://"+u.Host {
		return nil, errors.New("public origin must be an HTTPS origin without a path")
	}
	if _, err := hex.DecodeString(adminKey); err != nil || len(adminKey) != adminKeyHexLength {
		return nil, errors.New("admin key must be a 32-byte hex key")
	}
	expected := sha256.Sum256([]byte("Bearer " + adminKey))
	inferenceRate := rate.NewLimiter(rate.Every(6*time.Second), 2)
	catalogRate := rate.NewLimiter(rate.Limit(10), 20)
	inFlight := make(chan struct{}, publicMaxInFlight)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		w.Header().Set("Cache-Control", "no-store")
		if requestOrigin := r.Header.Get("Origin"); requestOrigin != "" {
			if requestOrigin != origin {
				httpx.Error(w, http.StatusForbidden, "origin not allowed")
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Expose-Headers", publicExposeHeader)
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
		inference := method == http.MethodPost && (r.URL.Path == platform.ChatCompletionsPath || r.URL.Path == gateway.ChatPath)
		health := method == http.MethodGet && r.URL.Path == "/healthz"
		admin := strings.HasPrefix(r.URL.Path, "/api/admin/") && isAdminMethod(method)
		if !publicCatalog && !inference && !health && !admin {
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
				httpx.Error(w, http.StatusUnauthorized, "a valid admin key is required")
				return
			}
		}
		if publicCatalog && !catalogRate.Allow() {
			w.Header().Set("Retry-After", "1")
			httpx.Error(w, http.StatusTooManyRequests, "catalog busy, try again shortly")
			return
		}
		if inference {
			select {
			case inFlight <- struct{}{}:
				defer func() { <-inFlight }()
			default:
				w.Header().Set("Retry-After", publicRetryAfter)
				httpx.Error(w, http.StatusTooManyRequests, "inference busy, try again shortly")
				return
			}
			if !inferenceRate.Allow() {
				w.Header().Set("Retry-After", publicRetryAfter)
				httpx.Error(w, http.StatusTooManyRequests, "inference busy, try again shortly")
				return
			}
			if !limitPublicPrompt(w, r) {
				return
			}
		}
		if inference || publicCatalog {
			r = r.WithContext(platform.WithPublic(r.Context()))
		}
		next.ServeHTTP(w, r)
	}), nil
}

func isAdminMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// limitPublicPrompt accepts only a single streamed user prompt and rewrites
// the body to the validated fields.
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
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, publicMaxBody))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF ||
		!validation.IsModelID(request.Model) ||
		request.MaxTokens < 1 || request.MaxTokens > publicMaxTokens || !request.Stream ||
		len(request.Messages) != 1 || request.Messages[0].Role != "user" ||
		strings.TrimSpace(request.Messages[0].Content) == "" || len(request.Messages[0].Content) > publicMaxPrompt {
		httpx.Error(w, http.StatusBadRequest, "use one user prompt up to 4096 bytes and stream 1–128 output tokens")
		return false
	}
	body, _ := json.Marshal(request)
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	return true
}
