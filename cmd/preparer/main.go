package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var safeRepo = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
var safeFile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.gguf$`)
var safeRevision = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func run() error {
	if os.Getenv("MODE") == "cleanup" {
		id := os.Getenv("ARTIFACT_ID")
		if !safeRevision.MatchString(id) || strings.Contains(id, "..") {
			return fmt.Errorf("invalid artifact ID")
		}
		return os.RemoveAll(filepath.Join("/models", "artifacts", id))
	}
	repo, revision, file, id := os.Getenv("REPOSITORY"), os.Getenv("REVISION"), os.Getenv("FILENAME"), os.Getenv("ARTIFACT_ID")
	format := os.Getenv("FORMAT")
	if format == "" {
		format = "gguf"
	}
	if !safeRepo.MatchString(repo) || !safeRevision.MatchString(revision) || (format == "gguf" && !safeFile.MatchString(file)) || (format != "gguf" && format != "huggingface-snapshot") || !safeRevision.MatchString(id) {
		return fmt.Errorf("invalid repository, revision, filename or ID")
	}
	client := &http.Client{Timeout: 45 * time.Minute}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()
	request := func(address string) (*http.Response, error) {
		r, e := http.NewRequestWithContext(ctx, "GET", address, nil)
		if e != nil {
			return nil, e
		}
		return client.Do(r)
	}
	resp, e := request("https://huggingface.co/api/models/" + repo + "/revision/" + url.PathEscape(revision))
	if e != nil {
		return fmt.Errorf("resolve revision: %w", e)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("resolve revision: HTTP %d", resp.StatusCode)
	}
	var meta hubModel
	if e = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&meta); e != nil {
		return e
	}
	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(meta.SHA) {
		return fmt.Errorf("source returned invalid revision")
	}
	root := "/models"
	if format == "huggingface-snapshot" {
		result, err := prepareSnapshot(ctx, client, repo, meta.SHA, id, root, meta)
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(result)
		if err = os.WriteFile("/dev/termination-log", raw, 0644); err != nil {
			return err
		}
		fmt.Println(string(raw))
		return nil
	}
	if e = os.MkdirAll(filepath.Join(root, "staging"), 0755); e != nil {
		return e
	}
	tmp, e := os.MkdirTemp(filepath.Join(root, "staging"), id+"-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	resp2, e := request("https://huggingface.co/" + repo + "/resolve/" + meta.SHA + "/" + url.PathEscape(file))
	if e != nil {
		return fmt.Errorf("download: %w", e)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != 200 {
		return fmt.Errorf("download: HTTP %d", resp2.StatusCode)
	}
	f, e := os.OpenFile(filepath.Join(tmp, file), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if e != nil {
		return e
	}
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, h), resp2.Body)
	if e2 := f.Close(); e == nil {
		e = e2
	}
	if e != nil {
		return fmt.Errorf("download: %w", e)
	}
	if n < 24 {
		return fmt.Errorf("invalid GGUF: file too short")
	}
	f, e = os.Open(filepath.Join(tmp, file))
	if e != nil {
		return e
	}
	var magic [4]byte
	_, e = io.ReadFull(f, magic[:])
	f.Close()
	if e != nil || string(magic[:]) != "GGUF" {
		return fmt.Errorf("invalid GGUF header")
	}
	digest := hex.EncodeToString(h.Sum(nil))
	relative := filepath.Join("artifacts", id, meta.SHA+"-"+digest[:16])
	final := filepath.Join(root, relative)
	if e = os.MkdirAll(filepath.Dir(final), 0755); e != nil {
		return e
	}
	result := map[string]interface{}{"resolvedRevision": meta.SHA, "sha256": digest, "sizeBytes": n, "path": filepath.ToSlash(filepath.Join(relative, file))}
	raw, _ := json.Marshal(result)
	if e = os.WriteFile(filepath.Join(tmp, "manifest.json"), raw, 0644); e != nil {
		return e
	}
	if e = os.Rename(tmp, final); e != nil {
		if !os.IsExist(e) && !strings.Contains(e.Error(), "directory not empty") {
			return e
		}
		existing, err := os.ReadFile(filepath.Join(final, "manifest.json"))
		if err != nil || string(existing) != string(raw) {
			return fmt.Errorf("existing artifact manifest mismatch")
		}
	}
	if e = os.WriteFile("/dev/termination-log", raw, 0644); e != nil {
		return e
	}
	fmt.Println(string(raw))
	return nil
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
