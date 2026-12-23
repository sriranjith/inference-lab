package benchmark

import (
	"strings"
	"testing"
)

func TestGuideLLMArgs(t *testing.T) {
	args, err := GuideLLMArgs(GuideLLMOptions{Target: "http://model.inference-lab:8080", Model: "org/model", DatasetPath: "/data/prompts.jsonl", OutputPath: "/results/run.json", Concurrency: 2, Requests: 10})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, expected := range []string{"kind=concurrent,streams=2", "kind=max_requests,count=10", `"model":"org/model"`, `"path":"/results/run.json"`} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("missing %s in %s", expected, joined)
		}
	}
	_, err = GuideLLMArgs(GuideLLMOptions{Target: "file:///etc/passwd", Model: "x", DatasetPath: "x", OutputPath: "x", Concurrency: 1, Requests: 1})
	if err == nil {
		t.Fatal("expected invalid target error")
	}
}
