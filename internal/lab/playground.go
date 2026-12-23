package lab

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The starter model the playground prepares and deploys.
const (
	demoID         = "qwen-demo"
	demoRepository = "Qwen/Qwen2.5-0.5B-Instruct-GGUF"
	demoRevision   = "9217f5db79a29953eb74d5343926648285ec7e67"
	demoFile       = "qwen2.5-0.5b-instruct-q4_k_m.gguf"
	demoProfile    = "llama-cpp-cpu-v2"
	gatewayClients = "/api/admin/gateway/clients"
)

const (
	apiReadyWait       = time.Minute
	starterModelWait   = 30 * time.Minute
	chatWait           = 2 * time.Minute
	catalogOutageLimit = 90 * time.Second
	requestTimeout     = 90 * time.Second
	healthTimeout      = 3 * time.Second
)

// Serve port-forwards the platform API to address, prepares the starter
// model, then blocks until ctx is cancelled or the forward ends. onReady runs
// once the playground is usable.
func (l *Lab) Serve(ctx context.Context, address string, port int, onReady func() error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Keep the forward available while Start cleans up after cancellation.
	forwardCtx, stopForward := context.WithCancel(context.WithoutCancel(ctx))
	defer stopForward()
	cmd := l.kube(forwardCtx, "port-forward", "--address=127.0.0.1", "service/platform-api", strconv.Itoa(port)+":8080")
	cmd.Stderr = l.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start port forward: %w", err)
	}
	done := make(chan struct{})
	var forwardErr error
	go func() {
		forwardErr = cmd.Wait()
		close(done)
		cancel()
	}()
	defer func() {
		stopForward()
		<-done
	}()
	p := Playground{
		URL:    "http://" + address,
		Client: &http.Client{Transport: &http.Transport{}, Timeout: requestTimeout},
		Out:    l.Stdout,
	}
	defer p.Client.CloseIdleConnections()
	if err := p.Start(ctx); err != nil {
		select {
		case <-done:
			if forwardErr != nil {
				return fmt.Errorf("playground port forward ended: %w", forwardErr)
			}
		default:
		}
		return err
	}
	if err := onReady(); err != nil {
		return err
	}
	fmt.Fprintf(l.Stdout, "Playground ready at %s (Ctrl+C closes the port forward)\n", p.URL)
	select {
	case <-done:
		return forwardErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Playground drives the platform API to bring up the starter model.
type Playground struct {
	URL    string
	Client *http.Client
	Out    io.Writer
}

type catalogEntry struct {
	Model struct {
		ID         string `json:"id"`
		Repository string `json:"repository"`
	} `json:"model"`
	Status            string `json:"status"`
	DeploymentMessage string `json:"deploymentMessage"`
	ArtifactStatus    string `json:"artifactStatus"`
	Artifact          struct {
		Message string `json:"message"`
	} `json:"artifact"`
}

// Start waits for the API, registers, prepares and deploys the starter model
// as needed, and verifies a streamed chat reply. It is idempotent.
func (p Playground) Start(ctx context.Context) error {
	if err := waitFor(ctx, apiReadyWait, "Playground API", func(ctx context.Context) (bool, error) {
		ctx, cancel := context.WithTimeout(ctx, healthTimeout)
		defer cancel()
		return p.request(ctx, http.MethodGet, "/healthz", nil, nil) == nil, nil
	}); err != nil {
		return err
	}

	fmt.Fprintln(p.Out, "Preparing the starter model (the first run downloads model weights)")
	s := &starter{p: p}
	if err := waitFor(ctx, starterModelWait, "starter model", s.step); err != nil {
		return err
	}
	return p.verifyChat(ctx)
}

func (p Playground) verifyChat(ctx context.Context) (err error) {
	clientID := "launcher-check-" + strings.ToLower(rand.Text())
	var client struct {
		APIKey string `json:"apiKey"`
	}
	if err := p.request(ctx, http.MethodPost, gatewayClients, map[string]any{
		"id": clientID, "models": []string{demoID}, "requestsPerMinute": 60,
		"estimatedTokensPerMinute": 10000, "maxInputBytes": 1024,
		"maxOutputTokens": 16, "maxConcurrent": 1, "timeoutSeconds": 90,
	}, &client); err != nil {
		return fmt.Errorf("create startup check client: %w", err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), healthTimeout)
		defer cancel()
		if cleanupErr := p.request(cleanupCtx, http.MethodDelete, gatewayClients+"/"+clientID, nil, nil); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("remove startup check client: %w", cleanupErr))
		}
	}()
	if client.APIKey == "" {
		return errors.New("startup check client did not return a key")
	}

	var chatErr error
	if err := waitFor(ctx, chatWait, "a streamed chat reply", func(ctx context.Context) (bool, error) {
		chatErr = p.checkChat(ctx, client.APIKey)
		return chatErr == nil, nil
	}); err != nil {
		return fmt.Errorf("%w (%w)", err, chatErr)
	}
	return nil
}

// starter advances the starter model one step per poll; each mutation is
// issued at most once.
type starter struct {
	p                              Playground
	registered, prepared, deployed bool
	catalogUnavailableSince        time.Time
}

func (s *starter) step(ctx context.Context) (bool, error) {
	var entries []catalogEntry
	if err := s.p.request(ctx, http.MethodGet, "/api/admin/models", nil, &entries); err != nil {
		// Tolerate brief outages while the platform restarts.
		if s.catalogUnavailableSince.IsZero() {
			s.catalogUnavailableSince = time.Now()
		}
		if time.Since(s.catalogUnavailableSince) >= catalogOutageLimit {
			return false, err
		}
		return false, nil
	}
	s.catalogUnavailableSince = time.Time{}
	path := "/api/admin/models/" + demoID
	for _, entry := range entries {
		if entry.Model.ID != demoID {
			continue
		}
		if entry.Model.Repository != demoRepository {
			return false, fmt.Errorf("the catalog ID %q is in use by a different model", demoID)
		}
		switch entry.ArtifactStatus {
		case "FAILED":
			if s.prepared {
				return false, fmt.Errorf("starter artifact failed: %s", entry.Artifact.Message)
			}
			fallthrough
		case "REGISTERED":
			if !s.prepared {
				s.prepared = true
				return false, s.p.request(ctx, http.MethodPost, path+"/artifact/prepare",
					map[string]string{"revision": demoRevision, "filename": demoFile}, nil)
			}
		case "READY":
			switch entry.Status {
			case "NOT_DEPLOYED":
				if !s.deployed {
					s.deployed = true
					return false, s.p.request(ctx, http.MethodPost, path+"/deployment", map[string]any{
						"profileId": demoProfile, "replicas": 1, "cpu": "1", "memory": "2Gi",
					}, nil)
				}
			case "FAILED":
				return false, fmt.Errorf("starter deployment failed: %s", entry.DeploymentMessage)
			case "READY":
				return true, nil
			}
		}
		return false, nil
	}
	if s.registered {
		return false, nil
	}
	s.registered = true
	return false, s.p.request(ctx, http.MethodPost, "/api/admin/models", map[string]string{
		"id": demoID, "name": "Qwen 2.5 0.5B", "repository": demoRepository,
		"quantization": "Q4_K_M", "runtime": "llama-cpp",
	}, nil)
}

func (p Playground) request(ctx context.Context, method, path string, payload, result any) error {
	resp, err := p.send(ctx, method, path, payload, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if result != nil {
		return json.NewDecoder(resp.Body).Decode(result)
	}
	return nil
}

func (p Playground) send(ctx context.Context, method, path string, payload any, key string) (*http.Response, error) {
	var body bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&body).Encode(payload); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, p.URL+path, &body)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := p.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	var details struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&details)
	return nil, fmt.Errorf("%s %s: HTTP %d %s", method, path, resp.StatusCode, details.Error.Message)
}

func (p Playground) checkChat(ctx context.Context, key string) error {
	resp, err := p.send(ctx, http.MethodPost, "/v1/chat/completions", map[string]any{
		"model": demoID, "messages": []map[string]string{{"role": "user", "content": "Say hello."}},
		"stream": true, "max_tokens": 16,
	}, key)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	stream := bufio.NewScanner(resp.Body)
	sawContent := false
	for stream.Scan() {
		payload, ok := strings.CutPrefix(stream.Text(), "data:")
		if !ok {
			continue
		}
		payload = strings.TrimSpace(payload)
		if payload == "[DONE]" {
			if sawContent {
				return nil
			}
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(payload), &chunk) == nil {
			for _, choice := range chunk.Choices {
				sawContent = sawContent || choice.Delta.Content != ""
			}
		}
	}
	if err := stream.Err(); err != nil {
		return fmt.Errorf("check chat stream: %w", err)
	}
	return fmt.Errorf("starter model did not return a complete chat stream with text")
}
