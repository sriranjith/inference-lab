package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	demoID         = "qwen-demo"
	demoRepository = "Qwen/Qwen2.5-0.5B-Instruct-GGUF"
	demoRevision   = "9217f5db79a29953eb74d5343926648285ec7e67"
	demoFile       = "qwen2.5-0.5b-instruct-q4_k_m.gguf"
	demoProfile    = "llama-cpp-cpu-v2"
)

type playground struct {
	url    string
	client *http.Client
}

type catalogEntry struct {
	Model struct {
		ID         string
		Repository string
	}
	Status            string
	DeploymentMessage string
	ArtifactStatus    string
	Artifact          struct{ Message string }
}

func (l lab) serve(ctx context.Context, address string, port int, onReady func() error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := l.kube(ctx, "port-forward", "--address=127.0.0.1", "service/platform-api", strconv.Itoa(port)+":8080")
	cmd.Stderr = os.Stderr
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
		cancel()
		<-done
	}()
	p := playground{
		url:    "http://" + address,
		client: &http.Client{Transport: &http.Transport{}, Timeout: 90 * time.Second},
	}
	defer p.client.CloseIdleConnections()
	if err := p.start(ctx); err != nil {
		if ctx.Err() != nil {
			<-done
			if forwardErr != nil {
				return fmt.Errorf("Playground port forward ended: %w", forwardErr)
			}
		}
		return err
	}
	if err := onReady(); err != nil {
		return err
	}
	fmt.Printf("Playground ready at %s (Ctrl+C closes the port forward)\n", p.url)
	<-done
	return forwardErr
}

func (p playground) start(ctx context.Context) error {
	if err := waitFor(ctx, time.Minute, "Playground API", func(ctx context.Context) (bool, error) {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		return p.request(ctx, http.MethodGet, "/healthz", nil, nil) == nil, nil
	}); err != nil {
		return err
	}

	fmt.Println("Preparing the starter model (the first run downloads model weights)")
	path := "/api/admin/models/" + demoID
	var changes = struct{ registered, prepared, deployed bool }{}
	var catalogUnavailableSince time.Time
	if err := waitFor(ctx, 30*time.Minute, "starter model", func(ctx context.Context) (bool, error) {
		var entries []catalogEntry
		if err := p.request(ctx, http.MethodGet, "/api/admin/models", nil, &entries); err != nil {
			if catalogUnavailableSince.IsZero() {
				catalogUnavailableSince = time.Now()
			}
			if time.Since(catalogUnavailableSince) >= 90*time.Second {
				return false, err
			}
			return false, nil
		}
		catalogUnavailableSince = time.Time{}
		for _, entry := range entries {
			if entry.Model.ID != demoID {
				continue
			}
			if entry.Model.Repository != demoRepository {
				return false, fmt.Errorf("the catalog ID %q is in use by a different model", demoID)
			}
			switch entry.ArtifactStatus {
			case "FAILED":
				if changes.prepared {
					return false, fmt.Errorf("starter artifact failed: %s", entry.Artifact.Message)
				}
				fallthrough
			case "REGISTERED":
				if !changes.prepared {
					changes.prepared = true
					return false, p.request(ctx, http.MethodPost, path+"/artifact/prepare",
						map[string]string{"revision": demoRevision, "filename": demoFile}, nil)
				}
			case "READY":
				switch entry.Status {
				case "NOT_DEPLOYED":
					if !changes.deployed {
						changes.deployed = true
						return false, p.request(ctx, http.MethodPost, path+"/deployment", map[string]any{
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
		if changes.registered {
			return false, nil
		}
		changes.registered = true
		return false, p.request(ctx, http.MethodPost, "/api/admin/models", map[string]string{
			"id": demoID, "name": "Qwen 2.5 0.5B", "repository": demoRepository,
			"quantization": "Q4_K_M", "runtime": "llama-cpp",
		}, nil)
	}); err != nil {
		return err
	}
	var chatErr error
	if err := waitFor(ctx, 2*time.Minute, "a streamed chat reply", func(ctx context.Context) (bool, error) {
		chatErr = p.checkChat(ctx)
		return chatErr == nil, nil
	}); err != nil {
		return fmt.Errorf("%w (%v)", err, chatErr)
	}
	return nil
}

func (p playground) request(ctx context.Context, method, path string, payload, result any) error {
	resp, err := p.send(ctx, method, path, payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if result != nil {
		return json.NewDecoder(resp.Body).Decode(result)
	}
	return nil
}

func (p playground) send(ctx context.Context, method, path string, payload any) (*http.Response, error) {
	var body bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&body).Encode(payload); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, p.url+path, &body)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	var details struct{ Error struct{ Message string } }
	_ = json.NewDecoder(resp.Body).Decode(&details)
	return nil, fmt.Errorf("%s %s: HTTP %d %s", method, path, resp.StatusCode, details.Error.Message)
}

func (p playground) checkChat(ctx context.Context) error {
	resp, err := p.send(ctx, http.MethodPost, "/v1/chat/completions", map[string]any{
		"model": demoID, "messages": []map[string]string{{"role": "user", "content": "Say hello."}},
		"stream": true, "max_tokens": 16,
	})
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
		if payload == "[DONE]" && sawContent {
			return nil
		}
		if payload == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct{ Delta struct{ Content string } }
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
