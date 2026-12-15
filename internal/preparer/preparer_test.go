package preparer

import (
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1alpha1 "inference.local/lab/api/v1alpha1"
)

const testSHA = "0123456789abcdef0123456789abcdef01234567"

func siblings(names ...string) hubModel {
	var m hubModel
	for _, n := range names {
		m.Siblings = append(m.Siblings, struct {
			Filename string `json:"rfilename"`
		}{n})
	}
	return m
}

func TestSnapshotFiles(t *testing.T) {
	files, err := snapshotFiles(siblings("config.json", "tokenizer.json", "model.safetensors", "training_args.bin", "nested/bad.safetensors", "model.safetensors.index.json"))
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(files, ",")
	if strings.Contains(all, "training_args") || strings.Contains(all, "nested/") || !strings.Contains(all, "model.safetensors") {
		t.Fatalf("unexpected files: %s", all)
	}
}

func TestSnapshotFilesRequiresWeightsAndTokenizer(t *testing.T) {
	if _, err := snapshotFiles(siblings("config.json")); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestRequestValidation(t *testing.T) {
	for _, r := range []Request{
		{ArtifactID: "../x", Mode: ModeCleanup},
		{ArtifactID: "a", Repository: "bad", Revision: "main", Filename: "m.gguf", Format: v1alpha1.FormatGGUF},
		{ArtifactID: "a", Repository: "org/repo", Revision: "main", Filename: "m.bin", Format: v1alpha1.FormatGGUF},
		{ArtifactID: "a", Repository: "org/repo", Revision: "main", Format: "zip"},
	} {
		if err := r.validate(); err == nil {
			t.Fatalf("accepted %+v", r)
		}
	}
}

// fakeHub serves the model metadata and file endpoints used by the preparer.
func fakeHub(t *testing.T, files map[string][]byte) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/models/org/repo/revision/main", func(w http.ResponseWriter, _ *http.Request) {
		names := make([]string, 0, len(files))
		for n := range files {
			names = append(names, n)
		}
		meta := siblings(names...)
		meta.SHA = testSHA
		_ = json.NewEncoder(w).Encode(meta)
	})
	mux.HandleFunc("GET /org/repo/resolve/"+testSHA+"/{file}", func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[r.PathValue("file")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestPrepareGGUFIsIdempotent(t *testing.T) {
	gguf := append([]byte("GGUF"), make([]byte, 60)...)
	srv := fakeHub(t, map[string][]byte{"m.gguf": gguf})
	p := &Preparer{Root: t.TempDir(), HubURL: srv.URL, Client: srv.Client()}
	req := Request{ArtifactID: "qwen", Repository: "org/repo", Revision: "main", Filename: "m.gguf", Format: v1alpha1.FormatGGUF}

	raw, err := p.Run(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	var got v1alpha1.PreparedArtifact
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.ResolvedRevision != testSHA || got.SizeBytes != int64(len(gguf)) || !strings.HasSuffix(got.Path, "/m.gguf") {
		t.Fatalf("unexpected manifest: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(p.Root, got.Path)); err != nil {
		t.Fatal(err)
	}
	again, err := p.Run(t.Context(), req)
	if err != nil || string(again) != string(raw) {
		t.Fatalf("second preparation: %s %v", again, err)
	}
	if _, err := p.Run(t.Context(), Request{Mode: ModeCleanup, ArtifactID: "qwen"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.Root, "artifacts", "qwen")); !os.IsNotExist(err) {
		t.Fatalf("artifact not removed: %v", err)
	}
}

func TestPrepareGGUFRejectsInvalidHeader(t *testing.T) {
	srv := fakeHub(t, map[string][]byte{"m.gguf": make([]byte, 64)})
	p := &Preparer{Root: t.TempDir(), HubURL: srv.URL, Client: srv.Client()}
	_, err := p.Run(t.Context(), Request{ArtifactID: "qwen", Repository: "org/repo", Revision: "main", Filename: "m.gguf", Format: v1alpha1.FormatGGUF})
	if err == nil || !strings.Contains(err.Error(), "GGUF") {
		t.Fatalf("expected header error, got %v", err)
	}
}

func TestPrepareSnapshot(t *testing.T) {
	header := []byte(`{"w":{}}`)
	weights := binary.LittleEndian.AppendUint64(nil, uint64(len(header)))
	weights = append(weights, header...)
	srv := fakeHub(t, map[string][]byte{
		"config.json":       []byte(`{}`),
		"tokenizer.json":    []byte(`{}`),
		"model.safetensors": weights,
		"README.md":         []byte("ignored"),
	})
	p := &Preparer{Root: t.TempDir(), HubURL: srv.URL, Client: srv.Client()}
	raw, err := p.Run(t.Context(), Request{ArtifactID: "snap", Repository: "org/repo", Revision: "main", Filename: "snapshot", Format: v1alpha1.FormatHuggingFaceSnapshot})
	if err != nil {
		t.Fatal(err)
	}
	var got v1alpha1.PreparedArtifact
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Format != v1alpha1.FormatHuggingFaceSnapshot || !strings.HasSuffix(got.Path, "/snapshot") {
		t.Fatalf("unexpected manifest: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(p.Root, got.Path, "README.md")); !os.IsNotExist(err) {
		t.Fatal("unexpected file copied into snapshot")
	}
}
