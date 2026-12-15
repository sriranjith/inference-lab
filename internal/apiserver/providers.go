package apiserver

import (
	"errors"
	"net/http"

	"inference.local/lab/internal/httpx"
	"inference.local/lab/internal/platform"
)

type providerSettings struct {
	Configured  bool `json:"configured"`
	AllowPublic bool `json:"allowPublic"`
}

func writeProviderSettings(w http.ResponseWriter, cfg platform.OpenAIConfig) {
	httpx.JSON(w, http.StatusOK, providerSettings{Configured: cfg.Configured(), AllowPublic: cfg.AllowPublic})
}

func (s *Server) getOpenAISettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cfg, err := s.svc.OpenAIConfig(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "OpenAI settings are unavailable")
		return
	}
	writeProviderSettings(w, cfg)
}

func (s *Server) updateOpenAISettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var u platform.OpenAIUpdate
	if !httpx.Decode(w, r, &u) {
		return
	}
	cfg, err := s.svc.UpdateOpenAI(r.Context(), u)
	switch {
	case errors.Is(err, platform.ErrInvalidAPIKey), errors.Is(err, platform.ErrPublicWithoutKey):
		httpx.Error(w, http.StatusBadRequest, err.Error())
	case err != nil:
		httpx.Error(w, http.StatusServiceUnavailable, "could not save OpenAI settings")
	default:
		writeProviderSettings(w, cfg)
	}
}

func (s *Server) clearOpenAISettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cfg, err := s.svc.ClearOpenAI(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "could not save OpenAI settings")
		return
	}
	writeProviderSettings(w, cfg)
}
