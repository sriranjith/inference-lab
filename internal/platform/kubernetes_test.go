package platform

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"inference.local/lab/internal/inference"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
)

func TestKubernetesResourceBrowser(t *testing.T) {
	model := func(name, namespace string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "inference.local/v1alpha1", "kind": "Model", "metadata": map[string]any{"name": name, "namespace": namespace}}}
	}
	client := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{inference.Model: "ModelList"}, model("local", "lab"), model("other", "elsewhere"))
	s := &server{resources: client, namespace: "lab"}
	routes := s.routes(http.NotFoundHandler())
	w := httptest.NewRecorder()
	routes.ServeHTTP(w, httptest.NewRequest("GET", "/api/admin/kubernetes/models", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	var result struct {
		Namespace string                      `json:"namespace"`
		Items     []unstructured.Unstructured `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Namespace != "lab" || len(result.Items) != 1 || result.Items[0].GetName() != "local" {
		t.Fatalf("unexpected response: %+v", result)
	}
	actions := client.Actions()
	if len(actions) != 1 || actions[0].GetNamespace() != "lab" {
		t.Fatalf("unexpected actions: %v", actions)
	}
	w = httptest.NewRecorder()
	routes.ServeHTTP(w, httptest.NewRequest("GET", "/api/admin/kubernetes/configmaps", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unsupported resources should be unavailable: %d", w.Code)
	}
	if len(client.Actions()) != 1 {
		t.Fatal("unsupported resource reached Kubernetes")
	}
}

func TestKubernetesSecretsExposeOnlySafeMetadata(t *testing.T) {
	gvr := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
	secret := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"name": "credentials", "namespace": "lab", "annotations": map[string]any{"leak": "annotation-private"}},
		"data":     map[string]any{"key": "encoded-private"}, "stringData": map[string]any{"key": "plain-private"}, "unexpected": "extra-private",
	}}
	client := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{gvr: "SecretList"}, secret)
	s := &server{resources: client, namespace: "lab"}
	w := httptest.NewRecorder()
	s.routes(http.NotFoundHandler()).ServeHTTP(w, httptest.NewRequest("GET", "/api/admin/kubernetes/secrets", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "credentials") || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "stringData") || strings.Contains(w.Body.String(), "annotations") {
		t.Fatalf("unexpected secret response: %d %s", w.Code, w.Body.String())
	}
}
