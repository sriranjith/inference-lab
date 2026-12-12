package platform

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
	status, deployment, err := s.status(r.Context(), id)
	if err != nil {
		fail(w, 503, "Kubernetes unavailable")
		return
	}
	if status != "READY" {
		fail(w, 503, "model is not ready: "+status)
		return
	}
	var max int
	if len(body["max_tokens"]) > 0 {
		if json.Unmarshal(body["max_tokens"], &max) != nil || max < 1 || max > 1024 {
			fail(w, 400, "max_tokens must be between 1 and 1024")
			return
		}
	} else {
		body["max_tokens"] = json.RawMessage("256")
	}
	body["model"], _ = json.Marshal(runtimeModelName(m, deployment))
	payload, _ := json.Marshal(body)
	url := s.runtimeURL(id) + chatCompletionsPath
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		fail(w, 500, "invalid request")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		fail(w, 502, "model server unavailable")
		return
	}
	defer resp.Body.Close()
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

const chatCompletionsPath = "/v1/chat/completions"

func (s *server) runtimeURL(modelID string) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:8080", modelID, s.namespace)
}

func runtimeModelName(m model, deployment *unstructured.Unstructured) string {
	if ref, _, _ := unstructured.NestedString(deployment.Object, "spec", "artifactRef"); ref != "" {
		return m.ID
	}
	return m.Repository + ":" + m.Quantization
}
