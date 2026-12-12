package platform

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestArtifactDeletionBlocksReferencedDeployment(t *testing.T) {
	s := testServer(t)
	_, e := seedModel(s, "test", "Test", "org/model", "Q4", "image", "llama-cpp", "")
	if e != nil {
		t.Fatal(e)
	}
	a := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "inference.local/v1alpha1", "kind": "ModelArtifact", "metadata": map[string]interface{}{"name": "test", "namespace": "inference-lab", "finalizers": []interface{}{"inference.local/artifact-cleanup"}}}}
	if _, e = s.artifacts.Create(context.Background(), a, metav1.CreateOptions{}); e != nil {
		t.Fatal(e)
	}
	d := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "inference.local/v1alpha1", "kind": "ModelDeployment", "metadata": map[string]interface{}{"name": "other", "namespace": "inference-lab"}, "spec": map[string]interface{}{"artifactRef": "test"}}}
	if _, e = s.deployments.Create(context.Background(), d, metav1.CreateOptions{}); e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("DELETE", "/", nil)
	r.SetPathValue("id", "test")
	w := httptest.NewRecorder()
	s.deleteArtifact(w, r)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "stop all deployments") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if _, e = s.artifacts.Get(context.Background(), "test", metav1.GetOptions{}); e != nil {
		t.Fatal("artifact was deleted")
	}
}
