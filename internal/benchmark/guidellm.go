package benchmark

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
)

// GuideLLMImage pins the multi-architecture image whose CLI is used below.
const GuideLLMImage = "ghcr.io/vllm-project/guidellm:v0.7.0"

// GuideLLMOptions describes one fixed-concurrency benchmark of a ready endpoint.
type GuideLLMOptions struct {
	Target, Model, DatasetPath, OutputPath string
	Concurrency, Requests                  int
}

// GuideLLMArgs returns arguments for the image's guidellm entrypoint.
// The caller must provide paths inside the container and manage their lifecycle.
func GuideLLMArgs(o GuideLLMOptions) ([]string, error) {
	u, err := url.Parse(o.Target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("invalid benchmark target")
	}
	if o.Model == "" || o.DatasetPath == "" || o.OutputPath == "" || o.Concurrency < 1 || o.Concurrency > 64 || o.Requests < 1 || o.Requests > 10000 {
		return nil, fmt.Errorf("invalid GuideLLM options")
	}
	backend, err := json.Marshal(map[string]string{"kind": "openai_http", "target": o.Target, "model": o.Model})
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(map[string]any{"kind": "json_file", "path": o.DatasetPath, "load_kwargs": map[string]string{"split": "train"}})
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(map[string]string{"kind": "json", "path": o.OutputPath})
	if err != nil {
		return nil, err
	}
	return []string{"run", "--backend", string(backend), "--profile", "kind=concurrent,streams=" + strconv.Itoa(o.Concurrency), "--constraint", "kind=max_requests,count=" + strconv.Itoa(o.Requests), "--data", string(data), "--metrics", "kind=generative,sample_size=0", "--output", string(out), "--disable-progress"}, nil
}
