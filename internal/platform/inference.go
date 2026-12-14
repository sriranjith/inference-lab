package platform

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"sort"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func (s *server) listModels(w http.ResponseWriter, r *http.Request) {
	items, err := s.models.List(r.Context(), metav1.ListOptions{})
	if err != nil {
		fail(w, 500, "catalog unavailable")
		return
	}
	list := []map[string]string{}
	for _, item := range items.Items {
		list = append(list, map[string]string{"id": item.GetName(), "object": "model", "owned_by": "local"})
	}
	sort.Slice(list, func(i, j int) bool { return list[i]["id"] < list[j]["id"] })
	output(w, 200, map[string]any{"object": "list", "data": list})
}

func (s *server) infer(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if !decode(w, r, &body) {
		return
	}
	var id string
	_ = json.Unmarshal(body["model"], &id)
	m, err := s.get(r.Context(), id)
	if apierrors.IsNotFound(err) {
		fail(w, 404, "model not found")
		return
	}
	if err != nil {
		fail(w, 500, "catalog unavailable")
		return
	}
	cfg, err := s.modelOpenAIConfig(r.Context(), m)
	if err != nil {
		fail(w, 503, "model status unavailable")
		return
	}
	if m.OpenAIModel != "" && !cfg.visible(r) {
		fail(w, 404, "model not found")
		return
	}
	status, deployment, err := s.modelStatus(r.Context(), m, cfg)
	if err != nil {
		fail(w, 503, "model status unavailable")
		return
	}
	if status != "READY" && !dynamicEnabled(deployment) {
		fail(w, 503, "model is not ready: "+status)
		return
	}
	cap := body["max_tokens"]
	if alternate := body["max_completion_tokens"]; len(alternate) > 0 {
		if len(cap) > 0 {
			fail(w, 400, "specify only one token limit")
			return
		}
		cap = alternate
	}
	var max int
	if len(cap) == 0 {
		cap = json.RawMessage("256")
	}
	if json.Unmarshal(cap, &max) != nil || max < 1 || max > 1024 {
		fail(w, 400, "token limit must be between 1 and 1024")
		return
	}
	if dynamicEnabled(deployment) {
		release, err := s.acquireDynamic(r.Context(), id)
		if err != nil {
			fail(w, 503, "could not start model")
			return
		}
		defer release()
		for {
			status, deployment, err = s.status(r.Context(), id)
			if err != nil {
				fail(w, 503, "model status unavailable")
				return
			}
			if status == "READY" {
				break
			}
			if status == "FAILED" || status == "STOPPING" || status == "NOT_DEPLOYED" {
				fail(w, 503, "model failed to load: "+status)
				return
			}
			select {
			case <-r.Context().Done():
				fail(w, 504, "timed out waiting for model to load")
				return
			case <-time.After(2 * time.Second):
			}
		}
	}
	resp, err := s.completion(m, deployment, cfg, body, cap)(r.Context())
	if err != nil {
		if errors.Is(r.Context().Err(), context.DeadlineExceeded) {
			fail(w, 504, "inference deadline exceeded")
			return
		}
		fail(w, 502, "model server unavailable")
		return
	}
	defer resp.Body.Close()
	if m.OpenAIModel != "" {
		var stream bool
		_ = json.Unmarshal(body["stream"], &stream)
		writeOpenAICompletion(w, resp, m.ID, stream)
		return
	}
	w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(resp.StatusCode)
	buf := make([]byte, 4096)
	for {
		n, e := resp.Body.Read(buf)
		if n > 0 {
			if _, err = w.Write(buf[:n]); err != nil {
				return
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		if e != nil {
			if e != io.EOF {
				log.Printf("inference stream: %v", e)
			}
			break
		}
	}
}
