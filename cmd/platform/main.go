package main

import (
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
	server := &http.Server{
		Addr:              ":8080",
		Handler:           platform.NewHandler(cluster, resources, namespace, http.FileServer(http.Dir("/app/ui"))),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Print("platform listening on :8080")
	log.Fatal(server.ListenAndServe())
}
