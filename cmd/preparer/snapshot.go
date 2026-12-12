package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type hubModel struct {
	SHA      string `json:"sha"`
	Siblings []struct {
		Filename string `json:"rfilename"`
	} `json:"siblings"`
}

func snapshotFiles(m hubModel) ([]string, error) {
	allowed := map[string]bool{"config.json": true, "generation_config.json": true, "tokenizer.json": true, "tokenizer_config.json": true, "special_tokens_map.json": true, "vocab.json": true, "merges.txt": true, "tokenizer.model": true, "added_tokens.json": true, "model.safetensors.index.json": true}
	present := map[string]bool{}
	files := []string{}
	weights := 0
	for _, item := range m.Siblings {
		name := item.Filename
		if filepath.Base(name) != name || name == "." || strings.Contains(name, "..") {
			continue
		}
		if allowed[name] || strings.HasSuffix(name, ".safetensors") {
			files = append(files, name)
			present[name] = true
			if strings.HasSuffix(name, ".safetensors") {
				weights++
			}
		}
	}
	if !present["config.json"] || weights == 0 || !(present["tokenizer.json"] || present["tokenizer.model"] || present["vocab.json"] && present["merges.txt"]) {
		return nil, fmt.Errorf("snapshot needs config.json, Safetensors weights, and tokenizer files")
	}
	sort.Strings(files)
	return files, nil
}
func prepareSnapshot(ctx context.Context, client *http.Client, repo, sha, id, root string, meta hubModel) (map[string]interface{}, error) {
	files, err := snapshotFiles(meta)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Join(root, "staging"), 0755); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(filepath.Join(root, "staging"), id+"-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	snapshot := filepath.Join(tmp, "snapshot")
	if err = os.Mkdir(snapshot, 0755); err != nil {
		return nil, err
	}
	hashes := map[string]string{}
	sizes := map[string]int64{}
	var total int64
	for _, name := range files {
		req, err := http.NewRequestWithContext(ctx, "GET", "https://huggingface.co/"+repo+"/resolve/"+sha+"/"+url.PathEscape(name), nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("download %s: %w", name, err)
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			return nil, fmt.Errorf("download %s: HTTP %d", name, resp.StatusCode)
		}
		f, err := os.OpenFile(filepath.Join(snapshot, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			resp.Body.Close()
			return nil, err
		}
		hash := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(f, hash), resp.Body)
		closeErr := f.Close()
		resp.Body.Close()
		if copyErr != nil {
			return nil, copyErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if n == 0 {
			return nil, fmt.Errorf("empty file %s", name)
		}
		if strings.HasSuffix(name, ".safetensors") {
			header, err := os.Open(filepath.Join(snapshot, name))
			if err != nil {
				return nil, err
			}
			var prefix [8]byte
			_, err = io.ReadFull(header, prefix[:])
			header.Close()
			if err != nil || binary.LittleEndian.Uint64(prefix[:]) == 0 || binary.LittleEndian.Uint64(prefix[:]) > uint64(n-8) {
				return nil, fmt.Errorf("invalid safetensors header in %s", name)
			}
		}
		if name == "config.json" || name == "tokenizer_config.json" || name == "tokenizer.json" {
			b, err := os.ReadFile(filepath.Join(snapshot, name))
			if err != nil || !json.Valid(b) {
				return nil, fmt.Errorf("invalid JSON in %s", name)
			}
		}
		hashes[name] = hex.EncodeToString(hash.Sum(nil))
		sizes[name] = n
		total += n
	}
	if _, ok := hashes["model.safetensors.index.json"]; ok {
		raw, err := os.ReadFile(filepath.Join(snapshot, "model.safetensors.index.json"))
		if err != nil {
			return nil, err
		}
		var index struct {
			WeightMap map[string]string `json:"weight_map"`
		}
		if err = json.Unmarshal(raw, &index); err != nil || len(index.WeightMap) == 0 {
			return nil, fmt.Errorf("invalid safetensors weight index")
		}
		for _, name := range index.WeightMap {
			if _, ok := hashes[name]; !ok {
				return nil, fmt.Errorf("missing indexed weight shard %s", name)
			}
		}
	}
	manifest := map[string]interface{}{"format": "huggingface-snapshot", "resolvedRevision": sha, "files": hashes, "sizes": sizes}
	raw, _ := json.Marshal(manifest)
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if err = os.WriteFile(filepath.Join(tmp, "manifest.json"), raw, 0644); err != nil {
		return nil, err
	}
	relative := filepath.Join("artifacts", id, sha+"-"+digest[:16])
	final := filepath.Join(root, relative)
	if err = os.MkdirAll(filepath.Dir(final), 0755); err != nil {
		return nil, err
	}
	if err = os.Rename(tmp, final); err != nil {
		existing, e := os.ReadFile(filepath.Join(final, "manifest.json"))
		if e != nil || string(existing) != string(raw) {
			return nil, err
		}
	}
	return map[string]interface{}{"resolvedRevision": sha, "sha256": digest, "sizeBytes": total, "format": "huggingface-snapshot", "path": filepath.ToSlash(filepath.Join(relative, "snapshot"))}, nil
}
