package engine

import (
	"strings"
	"testing"

	v1alpha1 "inference.local/lab/api/v1alpha1"
)

func TestBuildVLLM(t *testing.T) {
	spec, err := Build(v1alpha1.RuntimeVLLM, Params{Name: "model", Repository: "repo", Quantization: "FP32", ArtifactName: "artifact", ArtifactPath: "artifacts/id/snapshot"})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(spec.Args, " ")
	if !strings.Contains(args, "/models/artifacts/id/snapshot") || !strings.Contains(args, "--served-model-name model") || len(spec.Mounts) != 2 {
		t.Fatalf("bad vllm spec: %+v", spec)
	}
	if _, err = Build(v1alpha1.RuntimeVLLM, Params{Name: "model"}); err == nil {
		t.Fatal("vllm without artifact should fail")
	}
}

func TestBuildLlamaCPPWithoutArtifactDownloadsFromHub(t *testing.T) {
	spec, err := Build(v1alpha1.RuntimeLlamaCPP, Params{Name: "model", Repository: "org/repo", Quantization: "Q4"})
	if err != nil || !strings.Contains(strings.Join(spec.Args, " "), "-hf org/repo:Q4") || len(spec.Volumes) != 0 {
		t.Fatalf("legacy compatibility: %+v %v", spec, err)
	}
}

func TestVLLMConfiguration(t *testing.T) {
	spec, err := Build(v1alpha1.RuntimeVLLM, Params{Name: "m", ArtifactName: "art", ArtifactPath: "artifacts/a/snapshot",
		VLLM: v1alpha1.VLLMSettings{DType: "bfloat16", MaxModelLen: 1024, MaxNumSeqs: 3, KVCacheMiB: 128, OMPThreads: 2}})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(spec.Args, " ")
	for _, v := range []string{"--dtype bfloat16", "--max-model-len 1024", "--max-num-seqs 3", "--kv-cache-memory-bytes 134217728"} {
		if !strings.Contains(args, v) {
			t.Fatalf("missing %s in %s", v, args)
		}
	}
	if spec.Env[1].Name != "OMP_NUM_THREADS" || spec.Env[1].Value != "2" {
		t.Fatal(spec.Env)
	}
}

func TestVLLMQwenToolCalling(t *testing.T) {
	for _, tc := range []struct {
		repository string
		enabled    bool
	}{{"Qwen/Qwen2.5-0.5B-Instruct", true}, {"other/model", false}} {
		spec, err := Build(v1alpha1.RuntimeVLLM, Params{Name: "model", Repository: tc.repository, ArtifactName: "art", ArtifactPath: "artifacts/a/snapshot"})
		if err != nil {
			t.Fatal(err)
		}
		args := strings.Join(spec.Args, " ")
		if got := strings.Contains(args, "--enable-auto-tool-choice --tool-call-parser hermes"); got != tc.enabled {
			t.Fatalf("repository %s: unexpected args %s", tc.repository, args)
		}
	}
}

func TestSGLangSnapshot(t *testing.T) {
	s, err := Build(v1alpha1.RuntimeSGLang, Params{Name: "shared-model", ArtifactName: "art", ArtifactPath: "artifacts/a/snapshot"})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Volumes) != 2 || s.Volumes[1].Name != "shm" || s.Volumes[1].EmptyDir == nil || s.Volumes[1].EmptyDir.SizeLimit.String() != "512Mi" || len(s.Mounts) != 2 || s.Mounts[1].MountPath != "/dev/shm" {
		t.Fatalf("missing shared memory volume: %+v", s)
	}
	if len(s.Args) < 4 || s.Args[0] != "--model-path" || s.Args[1] != "/models/artifacts/a/snapshot" {
		t.Fatalf("unexpected sglang args: %v", s.Args)
	}
	if s.ProbeTimeoutSeconds != 5 {
		t.Fatalf("probe timeout = %d", s.ProbeTimeoutSeconds)
	}
	if _, err = Build(v1alpha1.RuntimeSGLang, Params{Name: "shared-model"}); err == nil {
		t.Fatal("expected prepared snapshot requirement")
	}
}

func TestSGLangQwenToolCalling(t *testing.T) {
	for _, tc := range []struct {
		repository string
		enabled    bool
	}{{"Qwen/Qwen2.5-0.5B-Instruct", true}, {"other/model", false}} {
		spec, err := Build(v1alpha1.RuntimeSGLang, Params{Name: "model", Repository: tc.repository, ArtifactName: "art", ArtifactPath: "artifacts/a/snapshot"})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(strings.Join(spec.Args, " "), "--tool-call-parser qwen"); got != tc.enabled {
			t.Fatalf("repository %s: unexpected args %v", tc.repository, spec.Args)
		}
	}
}

func TestUnsupportedRuntime(t *testing.T) {
	if Supported("tgi") {
		t.Fatal("unexpected runtime support")
	}
	if _, err := Build("tgi", Params{}); err == nil {
		t.Fatal("expected error")
	}
}

func TestFindProfile(t *testing.T) {
	p, ok := FindProfile("", v1alpha1.RuntimeVLLM)
	if !ok || p.ArtifactFormat != v1alpha1.FormatHuggingFaceSnapshot {
		t.Fatalf("default vllm profile: %+v", p)
	}
	if _, ok := FindProfile("missing", ""); ok {
		t.Fatal("unknown profile found")
	}
	for _, p := range Profiles() {
		if v1alpha1.ArtifactFormatFor(p.Runtime) != p.ArtifactFormat {
			t.Fatalf("profile %s artifact format does not match runtime", p.ID)
		}
	}
}
