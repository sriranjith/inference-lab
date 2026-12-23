package preparer

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	v1alpha1 "inference.local/lab/api/v1alpha1"
)

const (
	configFile        = "config.json"
	safetensorsSuffix = ".safetensors"
	weightIndexFile   = "model.safetensors.index.json"
)

// snapshotAllowlist are the non-weight files copied into a snapshot.
var snapshotAllowlist = map[string]bool{
	configFile:                true,
	"generation_config.json":  true,
	"tokenizer.json":          true,
	"tokenizer_config.json":   true,
	"special_tokens_map.json": true,
	"vocab.json":              true,
	"merges.txt":              true,
	"tokenizer.model":         true,
	"added_tokens.json":       true,
	weightIndexFile:           true,
}

// jsonFiles must contain valid JSON.
var jsonFiles = map[string]bool{configFile: true, "tokenizer_config.json": true, "tokenizer.json": true}

// snapshotFiles selects the top-level files needed to serve a Transformers
// model with Safetensors weights.
func snapshotFiles(m hubModel) ([]string, error) {
	present := map[string]bool{}
	var files []string
	weights := 0
	for _, item := range m.Siblings {
		name := item.Filename
		if filepath.Base(name) != name || name == "." || strings.Contains(name, "..") {
			continue
		}
		isWeight := strings.HasSuffix(name, safetensorsSuffix)
		if snapshotAllowlist[name] || isWeight {
			files = append(files, name)
			present[name] = true
			if isWeight {
				weights++
			}
		}
	}
	hasTokenizer := present["tokenizer.json"] || present["tokenizer.model"] || (present["vocab.json"] && present["merges.txt"])
	if !present[configFile] || weights == 0 || !hasTokenizer {
		return nil, errors.New("snapshot needs config.json, Safetensors weights, and tokenizer files")
	}
	sort.Strings(files)
	return files, nil
}

// prepareSnapshot downloads and validates a Hugging Face snapshot.
func (p *Preparer) prepareSnapshot(ctx context.Context, repo, id string, meta hubModel) (map[string]any, error) {
	files, err := snapshotFiles(meta)
	if err != nil {
		return nil, err
	}
	tmp, err := p.stage(id)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	stage, err := os.OpenRoot(tmp)
	if err != nil {
		return nil, err
	}
	defer stage.Close()
	if err = stage.Mkdir("snapshot", 0o755); err != nil { // #nosec G301 -- serving containers need to traverse the snapshot directory.
		return nil, err
	}
	snapshot, err := stage.OpenRoot("snapshot")
	if err != nil {
		return nil, err
	}

	defer snapshot.Close()

	hashes := map[string]string{}
	sizes := map[string]int64{}
	var total int64
	for _, name := range files {
		n, digest, err := p.downloadSnapshotFile(ctx, repo, meta.SHA, snapshot, name)
		if err != nil {
			return nil, err
		}
		hashes[name], sizes[name] = digest, n
		total += n
	}
	if _, ok := hashes[weightIndexFile]; ok {
		if err := checkWeightIndex(snapshot, hashes); err != nil {
			return nil, err
		}
	}

	manifest := map[string]any{"format": v1alpha1.FormatHuggingFaceSnapshot, "resolvedRevision": meta.SHA, "files": hashes, "sizes": sizes}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if err = stage.WriteFile("manifest.json", raw, 0o600); err != nil {
		return nil, err
	}
	relative := filepath.Join("artifacts", id, meta.SHA+"-"+digest[:16])
	if err = p.publish(tmp, relative, raw); err != nil {
		return nil, err
	}
	return map[string]any{
		"resolvedRevision": meta.SHA,
		"sha256":           digest,
		"sizeBytes":        total,
		"format":           v1alpha1.FormatHuggingFaceSnapshot,
		"path":             filepath.ToSlash(filepath.Join(relative, "snapshot")),
	}, nil
}

func (p *Preparer) downloadSnapshotFile(ctx context.Context, repo, sha string, dir *os.Root, name string) (int64, string, error) {
	resp, err := p.get(ctx, p.fileURL(repo, sha, name))
	if err != nil {
		return 0, "", fmt.Errorf("download %s: %w", name, err)
	}
	defer resp.Body.Close()
	n, digest, err := writeHashed(dir, name, resp.Body)
	if err != nil {
		return 0, "", fmt.Errorf("download %s: %w", name, err)
	}
	if n == 0 {
		return 0, "", fmt.Errorf("empty file %s", name)
	}
	if strings.HasSuffix(name, safetensorsSuffix) {
		if err := checkSafetensorsHeader(dir, name, n); err != nil {
			return 0, "", fmt.Errorf("invalid safetensors header in %s", name)
		}
	}
	if jsonFiles[name] {
		b, err := dir.ReadFile(name)
		if err != nil || !json.Valid(b) {
			return 0, "", fmt.Errorf("invalid JSON in %s", name)
		}
	}
	return n, digest, nil
}

// checkSafetensorsHeader validates the little-endian header length prefix.
func checkSafetensorsHeader(dir *os.Root, path string, size int64) error {
	f, err := dir.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var prefix [8]byte
	if _, err := io.ReadFull(f, prefix[:]); err != nil {
		return err
	}
	n := binary.LittleEndian.Uint64(prefix[:])
	if size < 8 || n == 0 || n > uint64(size)-8 {
		return errors.New("header length out of range")
	}
	return nil
}

// checkWeightIndex verifies every shard named by the index was downloaded.
func checkWeightIndex(dir *os.Root, downloaded map[string]string) error {
	raw, err := dir.ReadFile(weightIndexFile)
	if err != nil {
		return err
	}
	var index struct {
		WeightMap map[string]string `json:"weight_map"`
	}
	if err = json.Unmarshal(raw, &index); err != nil || len(index.WeightMap) == 0 {
		return errors.New("invalid safetensors weight index")
	}
	for _, shard := range index.WeightMap {
		if _, ok := downloaded[shard]; !ok {
			return fmt.Errorf("missing indexed weight shard %s", shard)
		}
	}
	return nil
}
