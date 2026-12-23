package preparer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	ggufMagic   = "GGUF"
	ggufMinSize = 24
)

// prepareGGUF downloads a single GGUF file and checks its header.
func (p *Preparer) prepareGGUF(ctx context.Context, repo, id, file, sha string) (map[string]any, error) {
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

	resp, err := p.get(ctx, p.fileURL(repo, sha, file))
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	n, digest, err := writeHashed(stage, file, resp.Body)
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	if n < ggufMinSize {
		return nil, errors.New("invalid GGUF: file too short")
	}
	if err := checkMagic(stage, file, ggufMagic); err != nil {
		return nil, errors.New("invalid GGUF header")
	}

	relative := filepath.Join("artifacts", id, sha+"-"+digest[:16])
	// The manifest is a map so its encoding stays byte-compatible with
	// artifacts published by earlier preparer versions.
	result := map[string]any{"resolvedRevision": sha, "sha256": digest, "sizeBytes": n, "path": filepath.ToSlash(filepath.Join(relative, file))}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	if err = stage.WriteFile("manifest.json", raw, 0o600); err != nil {
		return nil, err
	}
	if err = p.publish(tmp, relative, raw); err != nil {
		return nil, err
	}
	return result, nil
}

// writeHashed creates path exclusively and copies r into it, returning the
// size and hex SHA-256 digest.
func writeHashed(dir *os.Root, path string, r io.Reader) (int64, string, error) {
	f, err := dir.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), r)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func checkMagic(dir *os.Root, path, magic string) error {
	f, err := dir.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, len(magic))
	if _, err := io.ReadFull(f, buf); err != nil {
		return err
	}
	if string(buf) != magic {
		return errors.New("magic mismatch")
	}
	return nil
}
