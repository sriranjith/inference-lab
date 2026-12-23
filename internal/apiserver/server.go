// Package apiserver is the HTTP layer of the platform API: catalog and
// lifecycle administration, OpenAI-compatible inference, benchmarks and
// cluster inspection.
package apiserver

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"inference.local/lab/internal/benchmark"
	"inference.local/lab/internal/httpx"
	"inference.local/lab/internal/platform"
)

// DefaultUpstreamTimeout bounds a single upstream inference request.
const DefaultUpstreamTimeout = 180 * time.Second

// Options configure a Server.
type Options struct {
	// Client accesses the Kubernetes API.
	Client client.Client
	// Namespace holds all platform resources.
	Namespace string
	// Benchmarks persists benchmark history.
	Benchmarks *benchmark.Store
	// GuideDir is where GuideLLM Jobs write results on the shared volume.
	GuideDir string
	// HTTPClient is used for upstream inference; it must not follow redirects.
	HTTPClient *http.Client
	// OpenAIURL overrides the external provider endpoint (tests).
	OpenAIURL string
	// SelfURL is the in-cluster URL of this API, used for gateway-routed
	// benchmarks.
	SelfURL string
}

// Server implements the platform API.
type Server struct {
	svc        *platform.Service
	client     client.Client
	namespace  string
	benchmarks *benchmark.Store
	guideDir   string
	selfURL    string

	// lifecycle serializes catalog and workload mutations.
	lifecycle sync.Mutex
	// benchmarkRun allows one in-process benchmark at a time.
	benchmarkRun sync.Mutex
}

// NewHTTPClient returns the upstream client used for inference.
func NewHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       DefaultUpstreamTimeout,
		Transport:     http.DefaultTransport.(*http.Transport).Clone(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// New returns a Server.
func New(o Options) *Server {
	if o.HTTPClient == nil {
		o.HTTPClient = NewHTTPClient()
	}
	if o.SelfURL == "" {
		o.SelfURL = fmt.Sprintf("http://platform-api.%s.svc.cluster.local:8080", o.Namespace)
	}
	return &Server{
		svc:        &platform.Service{Client: o.Client, Namespace: o.Namespace, HTTP: o.HTTPClient, OpenAIURL: o.OpenAIURL},
		client:     o.Client,
		namespace:  o.Namespace,
		benchmarks: o.Benchmarks,
		guideDir:   o.GuideDir,
		selfURL:    o.SelfURL,
	}
}

// Handler returns the API routes; unmatched requests are served by assets.
func (s *Server) Handler(assets http.Handler) http.Handler {
	if assets == nil {
		assets = http.NotFoundHandler()
	}
	mux := http.NewServeMux()
	locked := s.withLifecycleLock

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	// Catalog.
	mux.HandleFunc("GET /api/catalog/models", s.catalog)
	mux.HandleFunc("GET /api/catalog/ready", s.readyCatalog)

	// Administration.
	mux.HandleFunc("GET /api/admin/session", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /api/admin/gateway/metrics", func(w http.ResponseWriter, _ *http.Request) {
		httpx.Error(w, http.StatusNotFound, "gateway is not configured")
	})
	mux.HandleFunc("GET /api/admin/runtime-profiles", s.runtimeProfiles)
	mux.HandleFunc("GET /api/admin/providers/openai", s.getOpenAISettings)
	mux.HandleFunc("PATCH /api/admin/providers/openai", locked(s.updateOpenAISettings))
	mux.HandleFunc("DELETE /api/admin/providers/openai", locked(s.clearOpenAISettings))

	mux.HandleFunc("GET /api/admin/models", s.catalog)
	mux.HandleFunc("POST /api/admin/models", locked(s.registerModel))
	mux.HandleFunc("GET /api/admin/models/{id}", s.getModel)
	mux.HandleFunc("PATCH /api/admin/models/{id}", locked(s.updateModel))
	mux.HandleFunc("DELETE /api/admin/models/{id}", locked(s.deleteModel))
	mux.HandleFunc("POST /api/admin/models/{id}/artifact/prepare", locked(s.prepareArtifact))
	mux.HandleFunc("DELETE /api/admin/models/{id}/artifact", locked(s.deleteArtifact))
	mux.HandleFunc("GET /api/admin/models/{id}/deployment", s.getDeployment)
	mux.HandleFunc("POST /api/admin/models/{id}/deployment", locked(s.createDeployment))
	mux.HandleFunc("PATCH /api/admin/models/{id}/deployment", locked(s.updateDeployment))
	mux.HandleFunc("DELETE /api/admin/models/{id}/deployment", locked(s.deleteDeployment))
	mux.HandleFunc("PUT /api/admin/models/{id}/dynamic-loading", locked(s.configureDynamicLoading))
	mux.HandleFunc("GET /api/admin/models/{id}/metrics", s.runtimeMetrics)

	mux.HandleFunc("GET /api/admin/capacity", s.capacity)
	mux.HandleFunc("GET /api/admin/kubernetes/{resource}", s.kubernetesResources)

	mux.HandleFunc("POST /api/admin/benchmarks", s.runBenchmark)
	mux.HandleFunc("GET /api/admin/benchmarks", s.benchmarkHistory)
	mux.HandleFunc("POST /api/admin/guidellm", locked(s.createGuideExperiment))
	mux.HandleFunc("GET /api/admin/guidellm", s.listGuideExperiments)
	mux.HandleFunc("GET /api/admin/guidellm/{id}", s.getGuideExperiment)
	mux.HandleFunc("DELETE /api/admin/guidellm/{id}", s.cancelGuideExperiment)
	mux.HandleFunc("GET /api/admin/guidellm/{id}/results/{index}", s.guideResult)

	// OpenAI-compatible inference.
	mux.HandleFunc("GET /v1/models", s.listOpenAIModels)
	mux.HandleFunc("POST "+platform.ChatCompletionsPath, s.chatCompletions)

	mux.Handle("/", assets)
	return mux
}

func (s *Server) withLifecycleLock(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.lifecycle.Lock()
		defer s.lifecycle.Unlock()
		next(w, r)
	}
}
