package apiserver

import (
	"net/http"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/httpx"
	"inference.local/lab/internal/validation"
)

const (
	defaultRevision  = "main"
	snapshotFilename = "snapshot"
)

func (s *Server) prepareArtifact(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	m, ok := s.hostedModel(w, r, id)
	if !ok {
		return
	}
	var input struct {
		Revision string `json:"revision"`
		Filename string `json:"filename"`
	}
	if !httpx.Decode(w, r, &input) {
		return
	}
	format := v1alpha1.ArtifactFormatFor(m.Runtime)
	if format == v1alpha1.FormatHuggingFaceSnapshot {
		input.Filename = snapshotFilename
	}
	if input.Revision == "" {
		input.Revision = defaultRevision
	}
	if format == "" || !validation.IsRepository(m.Repository) || !validation.IsRevision(input.Revision) ||
		(format == v1alpha1.FormatGGUF && !validation.IsGGUFFilename(input.Filename)) || strings.Contains(input.Filename, "..") {
		httpx.Error(w, http.StatusBadRequest, "invalid repository, revision or GGUF filename")
		return
	}

	artifact, err := s.svc.Artifact(r.Context(), id)
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "artifact service unavailable")
		return
	}
	if artifact == nil {
		artifact = &v1alpha1.ModelArtifact{
			Spec: v1alpha1.ModelArtifactSpec{Format: format, Repository: m.Repository, Revision: input.Revision, Filename: input.Filename, Attempt: 1},
		}
		artifact.Name, artifact.Namespace = id, s.namespace
		if err := s.client.Create(r.Context(), artifact); err != nil {
			httpx.Error(w, http.StatusServiceUnavailable, "could not create artifact")
			return
		}
		httpx.JSON(w, http.StatusAccepted, httpx.Status{Status: v1alpha1.ArtifactPreparing})
		return
	}

	spec := artifact.Spec
	if spec.Repository != m.Repository || spec.Revision != input.Revision || spec.Filename != input.Filename || spec.FormatOrDefault() != format {
		httpx.Error(w, http.StatusConflict, "artifact source is immutable; register a new model ID")
		return
	}
	if artifact.Status.Phase != v1alpha1.ArtifactFailed {
		httpx.Error(w, http.StatusConflict, "artifact is already preparing or ready")
		return
	}
	// A new attempt selects a new preparation Job.
	artifact.Spec.Attempt = spec.AttemptOrDefault() + 1
	if err := s.client.Update(r.Context(), artifact); err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "could not retry artifact")
		return
	}
	httpx.JSON(w, http.StatusAccepted, httpx.Status{Status: v1alpha1.ArtifactPreparing})
}

func (s *Server) deleteArtifact(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.hostedModel(w, r, id); !ok {
		return
	}
	artifact, err := s.svc.Artifact(r.Context(), id)
	switch {
	case err != nil:
		httpx.Error(w, http.StatusServiceUnavailable, "artifact service unavailable")
		return
	case artifact == nil:
		httpx.Error(w, http.StatusNotFound, "artifact not found")
		return
	case !controllerutil.ContainsFinalizer(artifact, v1alpha1.ArtifactFinalizer):
		// Without the finalizer, deletion would orphan files on the volume.
		httpx.Error(w, http.StatusConflict, "artifact cleanup is not yet initialized; retry shortly")
		return
	}
	referenced, err := s.svc.IsArtifactReferenced(r.Context(), id)
	switch {
	case err != nil:
		httpx.Error(w, http.StatusServiceUnavailable, "could not inspect deployments")
		return
	case referenced:
		httpx.Error(w, http.StatusConflict, "stop all deployments referencing this artifact first")
		return
	}
	if err := s.client.Delete(r.Context(), artifact); err != nil && !apierrors.IsNotFound(err) {
		httpx.Error(w, http.StatusServiceUnavailable, "could not delete artifact")
		return
	}
	httpx.JSON(w, http.StatusAccepted, httpx.Status{Status: "DELETING"})
}
