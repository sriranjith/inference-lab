package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestGatewayClientLifecycle(t *testing.T) {
	cluster := newFakeClient(t, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: Secret, Namespace: "lab"}, Data: map[string][]byte{"config.json": []byte(gatewayTestConfig)}})
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	h, err := WrapManaged(next, gatewayTestConfig, cluster, "lab")
	if err != nil {
		t.Fatal(err)
	}
	client := `{"id":"new-client","models":["small"],"requestsPerMinute":60,"estimatedTokensPerMinute":10000,"maxInputBytes":1000,"maxOutputTokens":100,"maxConcurrent":1,"timeoutSeconds":1}`
	request := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	w := request("POST", "/api/admin/gateway/clients", client)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	var response map[string]string
	if err = json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	key := response["apiKey"]
	if len(key) < 32 {
		t.Fatal("missing generated key")
	}
	secret := &corev1.Secret{}
	if err := cluster.Get(t.Context(), types.NamespacedName{Namespace: "lab", Name: Secret}, secret); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(secret.Data["config.json"]), key) || strings.Contains(string(secret.Data["config.json"]), "01234567890123456789012345678901") {
		t.Fatal("plaintext key stored")
	}
	w = request("GET", "/api/admin/gateway/clients", "")
	if strings.Contains(w.Body.String(), "keyHash") || strings.Contains(w.Body.String(), key) {
		t.Fatal("credential returned by list")
	}
	if w = gatewayCall(h, key, gatewayTestRequest); w.Code != 204 {
		t.Fatalf("new key: %d", w.Code)
	}
	w = request("POST", "/api/admin/gateway/clients/new-client/rotate", "")
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &response)
	newKey := response["apiKey"]
	if w = gatewayCall(h, key, gatewayTestRequest); w.Code != 401 {
		t.Fatalf("old key: %d", w.Code)
	}
	if w = gatewayCall(h, newKey, gatewayTestRequest); w.Code != 204 {
		t.Fatalf("new key: %d", w.Code)
	}
	w = request("DELETE", "/api/admin/gateway/clients/new-client", "")
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w = gatewayCall(h, newKey, gatewayTestRequest); w.Code != 401 {
		t.Fatalf("revoked: %d", w.Code)
	}
}

func newFakeClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	return fake.NewClientBuilder().WithObjects(objs...).Build()
}
