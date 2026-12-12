package platform

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestDeploymentSnapshotsProfileAndRejectsMismatch(t *testing.T) {
	s := testServer(t)
	_, err := seedModel(s, "test", "Test", "org/model", "Q4", "ignored-image", "llama-cpp", "")
	if err != nil {
		t.Fatal(err)
	}
	a := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "inference.local/v1alpha1", "kind": "ModelArtifact", "metadata": map[string]interface{}{"name": "test"}, "spec": map[string]interface{}{"format": "gguf"}, "status": map[string]interface{}{"phase": "READY", "observedGeneration": int64(0)}}}
	if _, err = s.artifacts.Create(context.Background(), a, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	request := func(profile string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"cpu":"1","memory":"1Gi","replicas":1,"profileId":"`+profile+`"}`))
		r.SetPathValue("id", "test")
		w := httptest.NewRecorder()
		s.deployment(w, r)
		return w
	}
	if w := request("vllm-cpu-arm64-v0-35-0"); w.Code != 409 {
		t.Fatalf("mismatch: %d %s", w.Code, w.Body)
	}
	if w := request("missing"); w.Code != 400 {
		t.Fatalf("unknown: %d %s", w.Code, w.Body)
	}
	if w := request(""); w.Code != 202 {
		t.Fatalf("deploy: %d %s", w.Code, w.Body)
	}
	d, err := s.deployments.Get(context.Background(), "test", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	image, _, _ := unstructured.NestedString(d.Object, "spec", "image")
	id, _, _ := unstructured.NestedString(d.Object, "spec", "runtimeProfile", "id")
	arch, _, _ := unstructured.NestedString(d.Object, "spec", "runtimeProfile", "architecture")
	profile, _ := findProfile("llama-cpp-cpu-v2", "")
	if image != profile.Image || id != "llama-cpp-cpu-v2" || arch != "amd64,arm64" {
		t.Fatalf("profile not snapshotted: %s %s", image, id)
	}
}

func TestSnapshotModelCanUseSGLang(t *testing.T) {
	s := testServer(t)
	if _, err := seedModel(s, "shared", "Shared", "Qwen/Qwen2.5-0.5B-Instruct", "FP32", "image", "vllm", ""); err != nil {
		t.Fatal(err)
	}
	a := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "inference.local/v1alpha1", "kind": "ModelArtifact", "metadata": map[string]interface{}{"name": "shared"}, "spec": map[string]interface{}{"format": "huggingface-snapshot"}, "status": map[string]interface{}{"phase": "READY", "observedGeneration": int64(0)}}}
	if _, err := s.artifacts.Create(context.Background(), a, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"cpu":"2","memory":"4Gi","replicas":1,"profileId":"sglang-cpu-arm64-9a309d1e"}`))
	r.SetPathValue("id", "shared")
	w := httptest.NewRecorder()
	s.deployment(w, r)
	if w.Code != 202 {
		t.Fatalf("deploy: %d %s", w.Code, w.Body)
	}
	d, err := s.deployments.Get(context.Background(), "shared", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	runtime, _, _ := unstructured.NestedString(d.Object, "spec", "runtime")
	if runtime != "sglang" {
		t.Fatalf("runtime %q", runtime)
	}
}
