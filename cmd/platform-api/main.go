// Command platform-api serves the inference lab HTTP API, the OpenAI-compatible
// inference endpoint, the gateway and the web UI.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/apiserver"
	"inference.local/lab/internal/benchmark"
	"inference.local/lab/internal/dynamicload"
	"inference.local/lab/internal/gateway"
	"inference.local/lab/internal/version"
)

const (
	shutdownTimeout  = 30 * time.Second
	readHeaderTimout = 10 * time.Second
	idleTimeout      = 120 * time.Second
	suspendInterval  = 15 * time.Second
)

type options struct {
	addr        string
	namespace   string
	benchmarkDB string
	assetsDir   string
	gatewayRaw  string
	origin      string
	adminKey    string
	qps         float64
	burst       int
	logLevel    string
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func parseFlags() options {
	var o options
	flag.StringVar(&o.addr, "bind-address", ":8080", "Address the HTTP server listens on.")
	flag.StringVar(&o.namespace, "namespace", envOr("POD_NAMESPACE", "inference-lab"), "Namespace holding platform resources.")
	flag.StringVar(&o.benchmarkDB, "benchmark-db", envOr("INFERENCE_LAB_BENCHMARK_DB", "/var/lib/inference-lab/benchmarks.sqlite"), "SQLite database for benchmark history.")
	flag.StringVar(&o.assetsDir, "assets-dir", envOr("INFERENCE_LAB_ASSETS_DIR", "/app/ui"), "Directory of static web UI assets; empty disables the UI.")
	flag.Float64Var(&o.qps, "kube-api-qps", 20, "Kubernetes client QPS.")
	flag.IntVar(&o.burst, "kube-api-burst", 40, "Kubernetes client burst.")
	flag.StringVar(&o.logLevel, "log-level", envOr("LOG_LEVEL", "info"), "Log level: debug, info, warn or error.")
	flag.Parse()
	// Credentials and gateway configuration are read only from the environment
	// so they never appear in process arguments.
	o.gatewayRaw = os.Getenv("INFERENCE_GATEWAY_CONFIG")
	o.origin = os.Getenv("INFERENCE_LAB_PUBLIC_ORIGIN")
	o.adminKey = os.Getenv("INFERENCE_LAB_ADMIN_KEY")
	return o
}

func main() {
	os.Exit(exitCode())
}

func exitCode() int {
	o := parseFlags()
	var level slog.Level
	if err := level.UnmarshalText([]byte(o.logLevel)); err != nil {
		fmt.Fprintf(os.Stderr, "invalid log level %q\n", o.logLevel)
		return 2
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, o, log); err != nil {
		log.Error("platform-api failed", "error", err)
		return 1
	}
	return 0
}

func newClient(o options) (client.Client, error) {
	cfg, err := ctrl.GetConfig()
	if err != nil {
		return nil, fmt.Errorf("load Kubernetes config: %w", err)
	}
	cfg.QPS, cfg.Burst = float32(o.qps), o.burst
	cfg.UserAgent = "inference-platform-api/" + version.Version

	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, err
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		return nil, err
	}
	// The API reads live state on every request; no informer cache is used.
	return client.New(cfg, client.Options{Scheme: scheme})
}

func run(ctx context.Context, o options, log *slog.Logger) error {
	log.Info("starting platform-api", "version", version.String(), "namespace", o.namespace)
	c, err := newClient(o)
	if err != nil {
		return err
	}

	openCtx, cancel := context.WithTimeout(ctx, time.Minute)
	store, err := benchmark.OpenStore(openCtx, o.benchmarkDB)
	cancel()
	if err != nil {
		return fmt.Errorf("open benchmark store: %w", err)
	}
	defer store.Close()

	var assets http.Handler
	if o.assetsDir != "" {
		assets = http.FileServer(http.Dir(o.assetsDir))
	}
	api := apiserver.New(apiserver.Options{
		Client:     c,
		Namespace:  o.namespace,
		Benchmarks: store,
		GuideDir:   filepath.Join(filepath.Dir(o.benchmarkDB), "guidellm"),
	})
	var handler http.Handler
	handler, err = gateway.WrapManaged(api.Handler(assets), o.gatewayRaw, c, o.namespace)
	if err != nil {
		return fmt.Errorf("invalid gateway configuration: %w", err)
	}
	if o.origin != "" || o.adminKey != "" {
		if handler, err = apiserver.Public(handler, o.origin, o.adminKey); err != nil {
			return err
		}
	}
	handler = apiserver.Instrument(handler, log)

	suspender := &dynamicload.Suspender{Client: c, Namespace: o.namespace, Interval: suspendInterval}
	go func() { _ = suspender.Start(ctx) }()

	server := &http.Server{
		Addr:              o.addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimout,
		IdleTimeout:       idleTimeout,
	}
	errs := make(chan error, 1)
	go func() {
		log.Info("listening", "address", o.addr)
		if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			errs <- err
		}
		close(errs)
	}()

	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return server.Shutdown(shutdownCtx)
}
