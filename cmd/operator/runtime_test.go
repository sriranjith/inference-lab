package main

import (
	"strings"
	"testing"
)

func TestBuildRuntime(t *testing.T) {
	spec, err := buildRuntime("vllm", "model", "repo", "FP32", "artifact", "artifacts/id/snapshot")
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(spec.Args, " ")
	if !strings.Contains(args, "/models/artifacts/id/snapshot") || !strings.Contains(args, "--served-model-name model") || len(spec.Mounts) != 2 {
		t.Fatalf("bad vllm spec: %+v", spec)
	}
	if _, err = buildRuntime("vllm", "model", "repo", "FP32", "", ""); err == nil {
		t.Fatal("vllm without artifact should fail")
	}
	legacy, err := buildRuntime("llama-cpp", "model", "org/repo", "Q4", "", "")
	if err != nil || !strings.Contains(strings.Join(legacy.Args, " "), "org/repo:Q4") {
		t.Fatalf("legacy compatibility: %+v %v", legacy, err)
	}
}
func TestVLLMConfiguration(t *testing.T) {
	spec, e := buildRuntimeConfigured("vllm", "m", "repo", "FP32", "art", "artifacts/a/snapshot", vllmSettings{DType: "bfloat16", MaxModelLen: 1024, MaxNumSeqs: 3, KVCacheMiB: 128, OMPThreads: 2})
	if e != nil {
		t.Fatal(e)
	}
	args := strings.Join(spec.Args, " ")
	for _, v := range []string{"--dtype bfloat16", "--max-model-len 1024", "--max-num-seqs 3", "--kv-cache-memory-bytes 134217728"} {
		if !strings.Contains(args, v) {
			t.Fatalf("missing %s in %s", v, args)
		}
	}
	if spec.Env[1].Value != "2" {
		t.Fatal(spec.Env)
	}
}

func TestSGLangSnapshotAdapter(t *testing.T) {
	s, err := buildRuntime("sglang", "shared-model", "repo", "FP32", "art", "artifacts/a/snapshot")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Volumes) != 2 || s.Volumes[1].Name != "shm" || s.Volumes[1].EmptyDir == nil || s.Volumes[1].EmptyDir.SizeLimit.String() != "512Mi" || len(s.Mounts) != 2 || s.Mounts[1].MountPath != "/dev/shm" {
		t.Fatalf("missing shared memory volume: %+v", s)
	}
	if len(s.Args) < 4 || s.Args[0] != "--model-path" || s.Args[1] != "/models/artifacts/a/snapshot" {
		t.Fatalf("unexpected sglang args: %v", s.Args)
	}
	if _, err = buildRuntime("sglang", "shared-model", "repo", "FP32", "", ""); err == nil {
		t.Fatal("expected prepared snapshot requirement")
	}
}

func buildRuntime(runtimeName, name, repo, quant, artifactName, artifactPath string) (runtimeSpec, error) {
	return buildRuntimeConfigured(runtimeName, name, repo, quant, artifactName, artifactPath, vllmSettings{})
}
