package lab

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"inference.local/lab/config"
)

func TestPlaygroundWaitsForCatalogAfterRestart(t *testing.T) {
	var catalogReads atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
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

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	p := Playground{URL: server.URL, Client: server.Client(), Out: io.Discard}
	if err := p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if reads := catalogReads.Load(); reads != 2 {
		t.Fatalf("got %d catalog reads, want 2", reads)
	}
}

func TestImagesSelectReleaseReferences(t *testing.T) {
	local := (&Lab{ImageTag: LocalTag}).images()
	if local["inference-operator:local"] != "inference-operator:local" {
		t.Fatalf("local images: %v", local)
	}
	release := (&Lab{ImageTag: "git-abc", ImagePrefix: "ghcr.io/org/inference-lab"}).images()
	want := map[string]string{
		"inference-operator:local": "ghcr.io/org/inference-lab-operator:git-abc",
		"inference-platform:local": "ghcr.io/org/inference-lab-platform:git-abc",
		"inference-preparer:local": "ghcr.io/org/inference-lab-preparer:git-abc",
	}
	for k, v := range want {
		if release[k] != v {
			t.Fatalf("%s: got %q, want %q", k, release[k], v)
		}
	}
	got := substituteImages("image: inference-platform:local\nvalue: inference-preparer:local\n", release)
	if !strings.Contains(got, want["inference-platform:local"]) || !strings.Contains(got, want["inference-preparer:local"]) {
		t.Fatal(got)
	}
}

func TestExtractWritesOverlay(t *testing.T) {
	dir := t.TempDir()
	if err := extract(config.Kustomize, dir); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"default/kustomization.yaml", "crd/bases/inference.local_models.yaml", "rbac/role.yaml", "platform/platform-api.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCheckDockerInfo(t *testing.T) {
	for info, ok := range map[string]bool{
		"linux aarch64 4 8589934592": true,
		"linux x86_64 1 8589934592":  false,
		"linux arm64 4 1073741824":   false,
		"windows amd64 4 8589934592": false,
		"garbage":                    false,
	} {
		if err := checkDockerInfo(info); (err == nil) != ok {
			t.Errorf("%q: %v", info, err)
		}
	}
}
