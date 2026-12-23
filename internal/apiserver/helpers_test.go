package apiserver

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/benchmark"
	"inference.local/lab/internal/platform"
)

const testNamespace = "inference-lab"

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// harness is a Server backed by a fake Kubernetes API.
type harness struct {
	t       *testing.T
	server  *Server
	client  client.Client
	routes  http.Handler
	options Options
}

type harnessOption func(*fake.ClientBuilder, *Options)

// withUpstream routes upstream inference to fn.
func withUpstream(fn roundTrip) harnessOption {
	return func(_ *fake.ClientBuilder, o *Options) { o.HTTPClient = &http.Client{Transport: fn} }
}

// withObjects seeds the fake API.
func withObjects(objs ...client.Object) harnessOption {
	return func(b *fake.ClientBuilder, _ *Options) { b.WithObjects(objs...) }
}

// withInterceptor intercepts fake API calls.
func withInterceptor(funcs interceptor.Funcs) harnessOption {
	return func(b *fake.ClientBuilder, _ *Options) { b.WithInterceptorFuncs(funcs) }
}

// withNamespace overrides the platform namespace.
func withNamespace(ns string) harnessOption {
	return func(_ *fake.ClientBuilder, o *Options) { o.Namespace = ns }
}

// withBenchmarks opens a benchmark store in a temporary directory.
func withBenchmarks(t *testing.T) harnessOption {
	store, err := benchmark.OpenStore(t.Context(), filepath.Join(t.TempDir(), "benchmarks.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return func(_ *fake.ClientBuilder, o *Options) { o.Benchmarks = store }
}

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func newHarness(t *testing.T, opts ...harnessOption) *harness {
	t.Helper()
	b := fake.NewClientBuilder().WithScheme(testScheme(t))
	o := Options{Namespace: testNamespace, GuideDir: t.TempDir()}
	for _, opt := range opts {
		opt(b, &o)
	}
	o.Client = b.Build()
	s := New(o)
	return &harness{t: t, server: s, client: o.Client, routes: s.Handler(nil), options: o}
}

func (h *harness) call(method, path, body string) *httptest.ResponseRecorder {
	return serve(h.routes, method, path, body)
}

func serve(handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(method, path, reader))
	return w
}

func (h *harness) create(obj client.Object) {
	h.t.Helper()
	if obj.GetNamespace() == "" {
		obj.SetNamespace(h.options.Namespace)
	}
	if err := h.client.Create(h.t.Context(), obj); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) get(name string, obj client.Object) {
	h.t.Helper()
	if err := h.client.Get(h.t.Context(), client.ObjectKey{Namespace: h.options.Namespace, Name: name}, obj); err != nil {
		h.t.Fatal(err)
	}
}

// seedModel registers a hosted model.
func (h *harness) seedModel(id, runtime, quantization string) {
	h.t.Helper()
	m := platform.Model{ID: id, Name: id, Repository: "org/model", Quantization: quantization, Image: "image", Runtime: runtime}
	h.create(m.Resource(h.options.Namespace))
}

func meta(name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: testNamespace}
}

// readyDeployment returns a ModelDeployment the platform reports as READY.
// The fake API does not track generation, so observedGeneration is 0.
func readyDeployment(name string, spec v1alpha1.ModelDeploymentSpec) *v1alpha1.ModelDeployment {
	return &v1alpha1.ModelDeployment{
		ObjectMeta: meta(name),
		Spec:       spec,
		Status: v1alpha1.ModelDeploymentStatus{Conditions: []metav1.Condition{{
			Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonDeploymentReady,
			LastTransitionTime: metav1.Now(),
		}}},
	}
}

func readyArtifact(name, format string) *v1alpha1.ModelArtifact {
	return &v1alpha1.ModelArtifact{
		ObjectMeta: meta(name),
		Spec:       v1alpha1.ModelArtifactSpec{Format: format, Repository: "org/model", Revision: "main", Filename: "model.gguf"},
		Status:     v1alpha1.ModelArtifactStatus{Phase: v1alpha1.ArtifactReady},
	}
}

func eventStream(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
}
