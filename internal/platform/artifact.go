package platform

import (
	"net/http"
	"regexp"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

var artifactRepo = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
var artifactFilename = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.gguf$`)
var artifactRevision = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func (s *server) prepareArtifact(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	m, err := s.get(r.Context(), id)
	if apierrors.IsNotFound(err) {
		fail(w, 404, "model not found")
		return
	}
	if err != nil {
		fail(w, 500, "catalog unavailable")
		return
	}
	var input struct {
		Revision string `json:"revision"`
		Filename string `json:"filename"`
	}
	if !decode(w, r, &input) {
		return
	}
	format := "gguf"
	if m.Runtime == "vllm" {
		format = "huggingface-snapshot"
		input.Filename = "snapshot"
	}
	if input.Revision == "" {
		input.Revision = "main"
	}
	if !artifactRepo.MatchString(m.Repository) || !artifactRevision.MatchString(input.Revision) || (format == "gguf" && !artifactFilename.MatchString(input.Filename)) || strings.Contains(input.Filename, "..") {
		fail(w, 400, "invalid repository, revision or GGUF filename")
		return
	}
	a, err := s.artifacts.Get(r.Context(), id, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		a = newResource("ModelArtifact", id, s.namespace, map[string]any{
			"format":     format,
			"repository": m.Repository,
			"revision":   input.Revision,
			"filename":   input.Filename,
			"attempt":    int64(1),
		})
		_, err = s.artifacts.Create(r.Context(), a, metav1.CreateOptions{})
		if err != nil {
			fail(w, 503, "could not create artifact")
			return
		}
		output(w, 202, map[string]string{"status": "PREPARING"})
		return
	}
	if err != nil {
		fail(w, 503, "artifact service unavailable")
		return
	}
	repo, _, _ := unstructured.NestedString(a.Object, "spec", "repository")
	rev, _, _ := unstructured.NestedString(a.Object, "spec", "revision")
	file, _, _ := unstructured.NestedString(a.Object, "spec", "filename")
	actualFormat, _, _ := unstructured.NestedString(a.Object, "spec", "format")
	if actualFormat == "" {
		actualFormat = "gguf"
	}
	if repo != m.Repository || rev != input.Revision || file != input.Filename || actualFormat != format {
		fail(w, 409, "artifact source is immutable; register a new model ID")
		return
	}
	phase, _, _ := unstructured.NestedString(a.Object, "status", "phase")
	if phase != "FAILED" {
		fail(w, 409, "artifact is already preparing or ready")
		return
	}
	attempt, _, _ := unstructured.NestedInt64(a.Object, "spec", "attempt")
	_ = unstructured.SetNestedField(a.Object, attempt+1, "spec", "attempt")
	if _, err = s.artifacts.Update(r.Context(), a, metav1.UpdateOptions{}); err != nil {
		fail(w, 503, "could not retry artifact")
		return
	}
	output(w, 202, map[string]string{"status": "PREPARING"})
}

func (s *server) deleteArtifact(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.get(r.Context(), id); apierrors.IsNotFound(err) {
		fail(w, 404, "model not found")
		return
	} else if err != nil {
		fail(w, 500, "catalog unavailable")
		return
	}
	artifact, err := s.artifacts.Get(r.Context(), id, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		fail(w, 404, "artifact not found")
		return
	}
	if err != nil {
		fail(w, 503, "artifact service unavailable")
		return
	}
	protected := false
	for _, f := range artifact.GetFinalizers() {
		if f == "inference.local/artifact-cleanup" {
			protected = true
		}
	}
	if !protected {
		fail(w, 409, "artifact cleanup is not yet initialized; retry shortly")
		return
	}
	deps, err := s.deployments.List(r.Context(), metav1.ListOptions{})
	if err != nil {
		fail(w, 503, "could not inspect deployments")
		return
	}
	for _, d := range deps.Items {
		ref, _, _ := unstructured.NestedString(d.Object, "spec", "artifactRef")
		if ref == id {
			fail(w, 409, "stop all deployments referencing this artifact first")
			return
		}
	}
	if err = s.artifacts.Delete(r.Context(), id, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		fail(w, 503, "could not delete artifact")
		return
	}
	output(w, 202, map[string]string{"status": "DELETING"})
}
