package platform

import (
	"net/http"
	"sync"
	"time"

	"inference.local/lab/internal/inference"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

type server struct {
	lifecycle   sync.Mutex
	cluster     kubernetes.Interface
	models      dynamic.ResourceInterface
	benchmarks  dynamic.ResourceInterface
	deployments dynamic.ResourceInterface
	artifacts   dynamic.ResourceInterface
	namespace   string
	client      *http.Client
}

// NewHandler binds the platform API to the namespace and serves the supplied UI.
func NewHandler(cluster kubernetes.Interface, resources dynamic.Interface, namespace string, assets http.Handler) http.Handler {
	s := &server{
		cluster:     cluster,
		artifacts:   resources.Resource(inference.ModelArtifact).Namespace(namespace),
		models:      resources.Resource(inference.Model).Namespace(namespace),
		benchmarks:  resources.Resource(inference.BenchmarkRun).Namespace(namespace),
		deployments: resources.Resource(inference.ModelDeployment).Namespace(namespace),
		namespace:   namespace,
		client:      &http.Client{Timeout: 180 * time.Second, Transport: &http.Transport{}},
	}
	return s.routes(assets)
}

func (s *server) routes(assets http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	mux.HandleFunc("GET /api/catalog/models", s.catalog)
	mux.HandleFunc("GET /api/admin/models", s.catalog)
	mux.HandleFunc("GET /api/admin/runtime-profiles", listRuntimeProfiles)
	mux.HandleFunc("POST /api/admin/models", s.withLifecycleLock(s.register))
	mux.HandleFunc("GET /api/admin/models/{id}", s.manageModel)
	mux.HandleFunc("PATCH /api/admin/models/{id}", s.withLifecycleLock(s.manageModel))
	mux.HandleFunc("DELETE /api/admin/models/{id}", s.withLifecycleLock(s.manageModel))
	mux.HandleFunc("POST /api/admin/models/{id}/artifact/prepare", s.withLifecycleLock(s.prepareArtifact))
	mux.HandleFunc("DELETE /api/admin/models/{id}/artifact", s.withLifecycleLock(s.deleteArtifact))
	mux.HandleFunc("GET /api/admin/models/{id}/deployment", s.deployment)
	mux.HandleFunc("POST /api/admin/models/{id}/deployment", s.withLifecycleLock(s.deployment))
	mux.HandleFunc("DELETE /api/admin/models/{id}/deployment", s.withLifecycleLock(s.deployment))
	mux.HandleFunc("PATCH /api/admin/models/{id}/deployment", s.withLifecycleLock(s.updateDeployment))
	mux.HandleFunc("GET /api/admin/capacity", s.capacity)
	mux.HandleFunc("GET /api/admin/models/{id}/metrics", s.runtimeMetrics)
	mux.HandleFunc("GET /v1/models", s.listModels)
	mux.HandleFunc("POST /v1/chat/completions", s.infer)
	mux.HandleFunc("POST /api/admin/benchmarks", s.benchmark)
	mux.HandleFunc("GET /api/admin/benchmarks", s.benchmarkHistory)
	mux.Handle("/", assets)
	return mux
}

// Serialize local lifecycle mutations to avoid in-process check/create races.
func (s *server) withLifecycleLock(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.lifecycle.Lock()
		defer s.lifecycle.Unlock()
		next(w, r)
	}
}
