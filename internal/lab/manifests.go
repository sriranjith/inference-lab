package lab

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"inference.local/lab/config"
)

// render builds the default overlay with kubectl's embedded kustomize and
// substitutes the selected images.
func (l *Lab) render(ctx context.Context, images map[string]string) (string, error) {
	dir, err := os.MkdirTemp("", "inference-lab-config-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	if err := extract(config.Kustomize, dir); err != nil {
		return "", fmt.Errorf("extract manifests: %w", err)
	}
	cmd := l.kube(ctx, "kustomize", filepath.Join(dir, config.DefaultOverlay))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("render manifests: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return substituteImages(string(out), images), nil
}

// substituteImages replaces local image references in rendered manifests.
func substituteImages(manifests string, images map[string]string) string {
	pairs := make([]string, 0, 2*len(images))
	for local, ref := range images {
		pairs = append(pairs, local, ref)
	}
	return strings.NewReplacer(pairs...).Replace(manifests)
}

// extract copies fsys into dir.
func extract(fsys fs.FS, dir string) error {
	return fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dir, filepath.FromSlash(path))
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	})
}
