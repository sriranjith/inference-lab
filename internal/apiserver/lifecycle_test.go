package apiserver

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/engine"
	"inference.local/lab/internal/platform"
)

func TestRegisterAndDeployAreSeparate(t *testing.T) {
	h := newHarness(t)
	if w := h.call("POST", "/api/admin/models", `{"id":"test-model","name":"Test","repository":"org/model","quantization":"Q4_K_M"}`); w.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	status, _, err := h.server.svc.DeploymentStatus(t.Context(), "test-model")
	if err != nil || status != platform.StatusNotDeployed {
		t.Fatalf("registration unexpectedly deployed: %s %v", status, err)
	}
	const deploy = `{"cpu":"1","memory":"1Gi","replicas":1}`
	if w := h.call("POST", "/api/admin/models/test-model/deployment", deploy); w.Code != http.StatusConflict {
		t.Fatalf("deploy without artifact: %d", w.Code)
	}
	if w := h.call("POST", "/api/admin/models/test-model/artifact/prepare", `{"revision":"main","filename":"model.gguf"}`); w.Code != http.StatusAccepted {
		t.Fatalf("prepare: %d %s", w.Code, w.Body)
	}
	artifact := &v1alpha1.ModelArtifact{}
	h.get("test-model", artifact)
	artifact.Status = v1alpha1.ModelArtifactStatus{Phase: v1alpha1.ArtifactReady, PreparedArtifact: v1alpha1.PreparedArtifact{Path: "artifacts/test/model.gguf"}}
	if err := h.client.Update(t.Context(), artifact); err != nil {
		t.Fatal(err)
	}
	if w := h.call("POST", "/api/admin/models/test-model/deployment", deploy); w.Code != http.StatusAccepted {
		t.Fatalf("deploy: %d %s", w.Code, w.Body)
	}
	status, md, err := h.server.svc.DeploymentStatus(t.Context(), "test-model")
	if err != nil || status != platform.StatusDeploying || md == nil {
		t.Fatalf("deployment state %s %v", status, err)
	}
	if w := h.call("POST", "/api/admin/models/test-model/deployment", deploy); w.Code != http.StatusConflict {
		t.Fatalf("duplicate deployment: %d", w.Code)
	}
	if w := h.call("DELETE", "/api/admin/models/test-model/deployment", ""); w.Code != http.StatusAccepted {
		t.Fatalf("delete: %d", w.Code)
	}
	if _, err := h.server.svc.GetModel(t.Context(), "test-model"); err != nil {
		t.Fatalf("deleting deployment removed catalog: %v", err)
	}
}

func TestRejectsInvalidModelAndUnavailableInference(t *testing.T) {
	h := newHarness(t)
	if w := h.call("POST", "/api/admin/models", `{"id":"INVALID","name":"X","repository":"x","quantization":"Q4"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid id: %d", w.Code)
	}
	w := h.call("POST", platform.ChatCompletionsPath, `{"model":"missing"}`)
	var body map[string]any
	if w.Code != http.StatusNotFound || json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatalf("missing model: %d %s", w.Code, w.Body)
	}
}

func TestVLLMRequiresSnapshotArtifact(t *testing.T) {
	h := newHarness(t)
	h.seedModel("vllm-model", v1alpha1.RuntimeVLLM, "FP32")
	if w := h.call("POST", "/api/admin/models/vllm-model/artifact/prepare", `{"revision":"main"}`); w.Code != http.StatusAccepted {
		t.Fatalf("prepare: %d %s", w.Code, w.Body)
	}
	artifact := &v1alpha1.ModelArtifact{}
	h.get("vllm-model", artifact)
	if artifact.Spec.Format != v1alpha1.FormatHuggingFaceSnapshot {
		t.Fatal(artifact.Spec.Format)
	}
	artifact.Status = v1alpha1.ModelArtifactStatus{Phase: v1alpha1.ArtifactReady, PreparedArtifact: v1alpha1.PreparedArtifact{Path: "artifacts/test/snapshot"}}
	if err := h.client.Update(t.Context(), artifact); err != nil {
		t.Fatal(err)
	}
	if w := h.call("POST", "/api/admin/models/vllm-model/deployment", `{"cpu":"2","memory":"4Gi","replicas":1}`); w.Code != http.StatusAccepted {
		t.Fatalf("deploy: %d %s", w.Code, w.Body)
	}
	md := &v1alpha1.ModelDeployment{}
	h.get("vllm-model", md)
	if md.Spec.Runtime != v1alpha1.RuntimeVLLM {
		t.Fatal(md.Spec.Runtime)
	}
}

func TestModelLifecycle(t *testing.T) {
	h := newHarness(t)
	h.seedModel("sample", v1alpha1.RuntimeLlamaCPP, "Q4")
	artifact := &v1alpha1.ModelArtifact{ObjectMeta: meta("sample")}
	consumer := &v1alpha1.ModelDeployment{ObjectMeta: meta("different-id"), Spec: v1alpha1.ModelDeploymentSpec{ArtifactRef: "sample"}}
	h.create(artifact)
	h.create(consumer)

	const path = "/api/admin/models/sample"
	if w := h.call("PATCH", path, `{"name":"Updated","description":"edited"}`); w.Code != http.StatusOK {
		t.Fatalf("metadata update: %d %s", w.Code, w.Body)
	}
	if w := h.call("PATCH", path, `{"repository":"other/model"}`); w.Code != http.StatusConflict {
		t.Fatalf("source with deployment: %d %s", w.Code, w.Body)
	}
	if w := h.call("DELETE", path, ""); w.Code != http.StatusConflict {
		t.Fatalf("delete with deployment: %d %s", w.Code, w.Body)
	}
	if err := h.client.Delete(t.Context(), consumer); err != nil {
		t.Fatal(err)
	}
	if w := h.call("PATCH", path, `{"repository":"other/model"}`); w.Code != http.StatusConflict {
		t.Fatalf("source with artifact: %d %s", w.Code, w.Body)
	}
	if w := h.call("DELETE", path, ""); w.Code != http.StatusConflict {
		t.Fatalf("delete with artifact: %d %s", w.Code, w.Body)
	}
	if err := h.client.Delete(t.Context(), artifact); err != nil {
		t.Fatal(err)
	}
	if w := h.call("PATCH", path, `{"repository":"other/model"}`); w.Code != http.StatusOK {
		t.Fatalf("source update: %d %s", w.Code, w.Body)
	}
	if w := h.call("DELETE", path, ""); w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if w := h.call("GET", path, ""); w.Code != http.StatusNotFound {
		t.Fatalf("deleted model: %d", w.Code)
	}
}

func TestModelEditRejectsInvalidChanges(t *testing.T) {
	h := newHarness(t)
	h.seedModel("sample", v1alpha1.RuntimeLlamaCPP, "Q4")
	if w := h.call("PATCH", "/api/admin/models/sample", `{"name":" "}`); w.Code != http.StatusBadRequest {
		t.Fatalf("blank name: %d", w.Code)
	}
	if w := h.call("PATCH", "/api/admin/models/sample", `{"runtime":"sglang"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("unsupported runtime: %d", w.Code)
	}
}

func TestArtifactDeletionBlocksReferencedDeployment(t *testing.T) {
	h := newHarness(t)
	h.seedModel("test", v1alpha1.RuntimeLlamaCPP, "Q4")
	artifact := &v1alpha1.ModelArtifact{ObjectMeta: meta("test")}
	artifact.Finalizers = []string{v1alpha1.ArtifactFinalizer}
	h.create(artifact)
	h.create(&v1alpha1.ModelDeployment{ObjectMeta: meta("other"), Spec: v1alpha1.ModelDeploymentSpec{ArtifactRef: "test"}})

	w := h.call("DELETE", "/api/admin/models/test/artifact", "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "stop all deployments") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	h.get("test", &v1alpha1.ModelArtifact{})
}

func TestUpdateDeployment(t *testing.T) {
	h := newHarness(t)
	h.seedModel("ops", v1alpha1.RuntimeVLLM, "FP32")
	h.create(&v1alpha1.ModelDeployment{ObjectMeta: meta("ops"), Spec: v1alpha1.ModelDeploymentSpec{Resources: v1alpha1.ResourceSettings{CPU: "1", Memory: "1Gi"}}})

	const path = "/api/admin/models/ops/deployment"
	if w := h.call("PATCH", path, `{"cpu":"2","memory":"6Gi","replicas":1,"vllm":{"dtype":"float32","maxModelLen":1024,"maxNumSeqs":2,"kvCacheMiB":128,"ompThreads":2}}`); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	md := &v1alpha1.ModelDeployment{}
	h.get("ops", md)
	if md.Spec.VLLM == nil || md.Spec.VLLM.MaxModelLen != 1024 || md.Spec.Resources.Memory != "6Gi" {
		t.Fatalf("unexpected update: %+v", md.Spec)
	}
	if w := h.call("PATCH", path, `{"cpu":"2","memory":"6Gi","replicas":1,"vllm":{"dtype":"float32","maxModelLen":0,"maxNumSeqs":2,"kvCacheMiB":128,"ompThreads":2}}`); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid config: %d", w.Code)
	}
}

func TestDeploymentSnapshotsProfileAndRejectsMismatch(t *testing.T) {
	h := newHarness(t, withObjects(readyArtifact("test", v1alpha1.FormatGGUF)))
	h.seedModel("test", v1alpha1.RuntimeLlamaCPP, "Q4")
	deploy := func(profile string) int {
		return h.call("POST", "/api/admin/models/test/deployment", `{"cpu":"1","memory":"1Gi","replicas":1,"profileId":"`+profile+`"}`).Code
	}
	if code := deploy("vllm-cpu-arm64-v0-35-0"); code != http.StatusConflict {
		t.Fatalf("mismatch: %d", code)
	}
	if code := deploy("missing"); code != http.StatusBadRequest {
		t.Fatalf("unknown: %d", code)
	}
	if code := deploy(""); code != http.StatusAccepted {
		t.Fatalf("deploy: %d", code)
	}
	md := &v1alpha1.ModelDeployment{}
	h.get("test", md)
	profile, _ := engine.FindProfile("llama-cpp-cpu-v2", "")
	if p := md.Spec.RuntimeProfile; md.Spec.Image != profile.Image || p == nil || p.ID != "llama-cpp-cpu-v2" || p.Architecture != "amd64,arm64" {
		t.Fatalf("profile not snapshotted: %s %+v", md.Spec.Image, p)
	}
}

func TestSnapshotModelCanUseSGLang(t *testing.T) {
	h := newHarness(t, withObjects(readyArtifact("shared", v1alpha1.FormatHuggingFaceSnapshot)))
	h.seedModel("shared", v1alpha1.RuntimeVLLM, "FP32")
	if w := h.call("POST", "/api/admin/models/shared/deployment", `{"cpu":"2","memory":"4Gi","replicas":1,"profileId":"sglang-cpu-arm64-9a309d1e"}`); w.Code != http.StatusAccepted {
		t.Fatalf("deploy: %d %s", w.Code, w.Body)
	}
	md := &v1alpha1.ModelDeployment{}
	h.get("shared", md)
	if md.Spec.Runtime != v1alpha1.RuntimeSGLang {
		t.Fatalf("runtime %q", md.Spec.Runtime)
	}
}

func TestRequestsAccountForInitAndOverhead(t *testing.T) {
	requests := func(cpu, mem string) corev1.ResourceRequirements {
		return corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(mem)}}
	}
	p := &corev1.Pod{Spec: corev1.PodSpec{
		Containers:     []corev1.Container{{Resources: requests("250m", "100Mi")}},
		InitContainers: []corev1.Container{{Resources: requests("500m", "50Mi")}},
		Overhead:       corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m")},
	}}
	if r := podRequests(p); r.cpu != 550 || r.mem != 100<<20 {
		t.Fatalf("unexpected requests: %+v", r)
	}
}

func TestCapacityReportsNodeReservations(t *testing.T) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node-a"},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4"), corev1.ResourceMemory: resource.MustParse("8Gi")},
			Conditions:  []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "other"},
		Spec: corev1.PodSpec{NodeName: "node-a", Containers: []corev1.Container{{Name: "c", Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("1Gi")},
		}}}},
	}
	h := newHarness(t, withObjects(node, pod))
	w := h.call("GET", "/api/admin/capacity", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"availableMilliCPU":3000`) || !strings.Contains(w.Body.String(), `"ready":true`) {
		t.Fatalf("capacity: %d %s", w.Code, w.Body)
	}
}
