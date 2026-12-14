package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"time"

	"inference.local/lab/internal/platform"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func main() {
	config, err := rest.InClusterConfig()
	if err != nil {
		log.Fatal(err)
	}
	resources, err := dynamic.NewForConfig(config)
	if err != nil {
		log.Fatal(err)
	}
	cluster, err := kubernetes.NewForConfig(config)
	if err != nil {
		log.Fatal(err)
	}
	namespace := os.Getenv("POD_NAMESPACE")
	if namespace == "" {
		namespace = "inference-lab"
	}
	go platform.RunDynamicLoadingController(context.Background(), resources, namespace)
	dbPath := os.Getenv("INFERENCE_LAB_BENCHMARK_DB")
	if dbPath == "" {
		dbPath = "/var/lib/inference-lab/benchmarks.sqlite"
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	store, err := platform.OpenBenchmarkStore(ctx, dbPath)
	cancel()
	if err != nil {
		log.Fatal(err)
	}
	handler := platform.NewHandler(cluster, resources, namespace, store, http.FileServer(http.Dir("/app/ui")))
	handler, err = platform.WithManagedGateway(handler, os.Getenv("INFERENCE_GATEWAY_CONFIG"), cluster, namespace)
	if err != nil {
		log.Fatalf("invalid gateway configuration: %v", err)
	}
	origin, adminKey := os.Getenv("INFERENCE_LAB_PUBLIC_ORIGIN"), os.Getenv("INFERENCE_LAB_ADMIN_KEY")
	if origin != "" || adminKey != "" {
		handler, err = platform.PublicHandler(handler, origin, adminKey)
		if err != nil {
			log.Fatal(err)
		}
	}
	server := &http.Server{
		Addr:              ":8080",
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Print("platform listening on :8080")
	log.Fatal(server.ListenAndServe())
}
