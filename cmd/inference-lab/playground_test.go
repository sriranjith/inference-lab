package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestPlaygroundWaitsForCatalogAfterRestart(t *testing.T) {
	var catalogReads atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /api/admin/models", func(w http.ResponseWriter, _ *http.Request) {
		if catalogReads.Add(1) == 1 {
			http.Error(w, "catalog unavailable", http.StatusInternalServerError)
			return
		}
		fmt.Fprintf(w, `[{"model":{"id":%q,"repository":%q},"status":"READY","artifactStatus":"READY"}]`, demoID, demoRepository)
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\ndata: [DONE]\n\n")
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p := playground{url: server.URL, client: server.Client()}
	if err := p.start(ctx); err != nil {
		t.Fatal(err)
	}
	if reads := catalogReads.Load(); reads != 2 {
		t.Fatalf("got %d catalog reads, want 2", reads)
	}
}
