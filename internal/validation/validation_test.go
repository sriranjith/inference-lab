package validation

import (
	"strings"
	"testing"
)

func TestValidators(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fn    func(string) bool
		valid []string
		bad   []string
	}{
		{"model ID", IsModelID, []string{"a", "qwen-demo", "m1"}, []string{"", "A", "-a", "a-", "a_b", strings.Repeat("a", 51)}},
		{"OpenAI model ID", IsOpenAIModelID, []string{"gpt-4o", "org:model.v1"}, []string{"", "-x", "a b", strings.Repeat("a", 129)}},
		{"repository", IsRepository, []string{"Qwen/Qwen2.5-0.5B"}, []string{"qwen", "a/b/c", "../x", "a/"}},
		{"revision", IsRevision, []string{"main", "v1.0", "9217f5db"}, []string{"", "-main", "a/b", "../x"}},
		{"GGUF filename", IsGGUFFilename, []string{"model.gguf", "q4_k_m.gguf"}, []string{"model.bin", "../model.gguf", "dir/model.gguf", ".gguf"}},
		{"commit SHA", IsCommitSHA, []string{strings.Repeat("a", 40)}, []string{strings.Repeat("a", 39), strings.Repeat("A", 40)}},
		{"CPU", IsCPU, []string{"1", "500m", "16"}, []string{"0", "0.5", "-1", "1Gi", "05"}},
		{"memory", IsMemory, []string{"512Mi", "4Gi"}, []string{"0Gi", "4G", "4", "1.5Gi"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, s := range tc.valid {
				if !tc.fn(s) {
					t.Errorf("%q should be valid", s)
				}
			}
			for _, s := range tc.bad {
				if tc.fn(s) {
					t.Errorf("%q should be invalid", s)
				}
			}
		})
	}
}
