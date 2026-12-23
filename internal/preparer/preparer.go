// Package preparer downloads model weights from the Hugging Face Hub into the
// shared artifacts volume, validates them, and publishes them atomically.
//
// Artifacts are written to a staging directory and renamed into
// artifacts/<id>/<commit>-<digest> so a partially downloaded artifact is
// never visible to model servers.
package preparer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/validation"
)

// Environment variables set on preparer Jobs by the operator.
const (
	EnvMode       = "MODE"
	EnvArtifactID = "ARTIFACT_ID"
	EnvRepository = "REPOSITORY"
	EnvRevision   = "REVISION"
	EnvFilename   = "FILENAME"
	EnvFormat     = "FORMAT"

	// ModeCleanup removes an artifact instead of preparing one.
	ModeCleanup = "cleanup"
)

// Defaults for the container environment.
const (
	DefaultRoot            = "/models"
	DefaultHubURL          = "https://huggingface.co"
	DefaultTerminationPath = "/dev/termination-log"
	DefaultTimeout         = 45 * time.Minute

	maxMetadataBytes = 1 << 20
)

// Request describes one preparation or cleanup.
type Request struct {
	Mode       string
	ArtifactID string
	Repository string
	Revision   string
	Filename   string
	Format     string
}

// RequestFromEnv reads a Request from the Job environment.
func RequestFromEnv() Request {
	r := Request{
		Mode:       os.Getenv(EnvMode),
		ArtifactID: os.Getenv(EnvArtifactID),
		Repository: os.Getenv(EnvRepository),
		Revision:   os.Getenv(EnvRevision),
		Filename:   os.Getenv(EnvFilename),
		Format:     os.Getenv(EnvFormat),
	}
	if r.Format == "" {
		r.Format = v1alpha1.FormatGGUF
	}
	return r
}

func (r Request) validate() error {
	if !validation.IsRevision(r.ArtifactID) || strings.Contains(r.ArtifactID, "..") {
		return errors.New("invalid artifact ID")
	}
	if r.Mode == ModeCleanup {
		return nil
	}
	validFormat := r.Format == v1alpha1.FormatGGUF || r.Format == v1alpha1.FormatHuggingFaceSnapshot
	if !validation.IsRepository(r.Repository) || !validation.IsRevision(r.Revision) || !validFormat ||
		(r.Format == v1alpha1.FormatGGUF && !validation.IsGGUFFilename(r.Filename)) {
		return errors.New("invalid repository, revision, filename or ID")
	}
	return nil
}

// Preparer prepares artifacts below Root using the Hub at HubURL.
type Preparer struct {
	Root   string
	HubURL string
	Client *http.Client
}

// New returns a Preparer with production defaults.
func New() *Preparer {
	return &Preparer{Root: DefaultRoot, HubURL: DefaultHubURL, Client: &http.Client{Timeout: DefaultTimeout}}
}

// Run executes a request. For preparations it returns the manifest JSON that
// the operator reads from the container termination message.
func (p *Preparer) Run(ctx context.Context, r Request) ([]byte, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	if r.Mode == ModeCleanup {
		return nil, os.RemoveAll(filepath.Join(p.Root, "artifacts", r.ArtifactID))
	}
	meta, err := p.resolve(ctx, r.Repository, r.Revision)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if r.Format == v1alpha1.FormatHuggingFaceSnapshot {
		result, err = p.prepareSnapshot(ctx, r.Repository, r.ArtifactID, meta)
	} else {
		result, err = p.prepareGGUF(ctx, r.Repository, r.ArtifactID, r.Filename, meta.SHA)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

// hubModel is the subset of the Hub model API used by the preparer.
type hubModel struct {
	SHA      string `json:"sha"`
	Siblings []struct {
		Filename string `json:"rfilename"`
	} `json:"siblings"`
}

// resolve pins a revision to a commit SHA and lists the repository files.
func (p *Preparer) resolve(ctx context.Context, repo, revision string) (hubModel, error) {
	var meta hubModel
	resp, err := p.get(ctx, p.HubURL+"/api/models/"+repo+"/revision/"+url.PathEscape(revision))
	if err != nil {
		return meta, fmt.Errorf("resolve revision: %w", err)
	}
	defer resp.Body.Close()
	if err = json.NewDecoder(io.LimitReader(resp.Body, maxMetadataBytes)).Decode(&meta); err != nil {
		return meta, fmt.Errorf("resolve revision: %w", err)
	}
	if !validation.IsCommitSHA(meta.SHA) {
		return meta, errors.New("source returned invalid revision")
	}
	return meta, nil
}

func (p *Preparer) fileURL(repo, sha, name string) string {
	return p.HubURL + "/" + repo + "/resolve/" + sha + "/" + url.PathEscape(name)
}

// get issues a GET and returns the response only for HTTP 200.
func (p *Preparer) get(ctx context.Context, address string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

// stage creates a private staging directory on the artifacts volume so the
// final rename stays on one filesystem.
func (p *Preparer) stage(id string) (string, error) {
	staging := filepath.Join(p.Root, "staging")
	if err := os.MkdirAll(staging, 0o750); err != nil {
		return "", err
	}
	return os.MkdirTemp(staging, id+"-")
}

// publish atomically moves a staged artifact to its final path. An existing
// artifact is accepted only when its manifest is byte-identical.
func (p *Preparer) publish(tmp, relative string, manifest []byte) error {
	final := filepath.Join(p.Root, relative)
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil { // #nosec G301 -- serving containers need to traverse the shared artifacts volume.
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		root, openErr := os.OpenRoot(p.Root)
		if openErr != nil {
			return fmt.Errorf("open artifact storage: %w", errors.Join(err, openErr))
		}
		defer root.Close()
		existing, readErr := root.ReadFile(filepath.Join(relative, "manifest.json"))
		if readErr != nil || string(existing) != string(manifest) {
			return fmt.Errorf("existing artifact manifest mismatch: %w", err)
		}
	}
	return nil
}
