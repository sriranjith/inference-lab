package platform

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const openAISecret = "inference-openai"

type openAIConfig struct {
	apiKey      string
	allowPublic bool
}

func openAIConfigFromSecret(secret *corev1.Secret) openAIConfig {
	key := strings.TrimSpace(string(secret.Data["api-key"]))
	return openAIConfig{apiKey: key, allowPublic: key != "" && string(secret.Data["allow-public"]) == "true"}
}

func (s *server) readOpenAIConfig(ctx context.Context) (openAIConfig, error) {
	if s.cluster == nil {
		return openAIConfig{}, errors.New("Kubernetes unavailable")
	}
	secret, err := s.cluster.CoreV1().Secrets(s.namespace).Get(ctx, openAISecret, metav1.GetOptions{})
	if err != nil {
		return openAIConfig{}, err
	}
	return openAIConfigFromSecret(secret), nil
}

func (s *server) modelOpenAIConfig(ctx context.Context, m model) (openAIConfig, error) {
	if m.OpenAIModel == "" {
		return openAIConfig{}, nil
	}
	return s.readOpenAIConfig(ctx)
}

func (cfg openAIConfig) visible(r *http.Request) bool {
	public, _ := r.Context().Value(publicInferenceKey{}).(bool)
	return !public || cfg.allowPublic
}

func (s *server) openAISettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cfg, err := s.readOpenAIConfig(r.Context())
	if err != nil {
		fail(w, 503, "OpenAI settings are unavailable")
		return
	}

	var patch struct {
		APIKey      *string `json:"apiKey"`
		AllowPublic *bool   `json:"allowPublic"`
	}
	data := map[string][]byte{}
	switch r.Method {
	case http.MethodPatch:
		if !decode(w, r, &patch) {
			return
		}
		if patch.APIKey != nil {
			key := strings.TrimSpace(*patch.APIKey)
			if key == "" || len(key) > 512 || strings.IndexFunc(key, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
				fail(w, 400, "enter a valid API key")
				return
			}
			cfg.apiKey = key
			data["api-key"] = []byte(key)
		}
		if patch.AllowPublic != nil {
			if *patch.AllowPublic && cfg.apiKey == "" {
				fail(w, 400, "configure an API key before enabling public access")
				return
			}
			data["allow-public"] = []byte(strconv.FormatBool(*patch.AllowPublic))
		}
	case http.MethodDelete:
		data["api-key"] = nil
		data["allow-public"] = nil
	}
	if len(data) > 0 {
		payload, _ := json.Marshal(map[string]any{"data": data})
		secret, err := s.cluster.CoreV1().Secrets(s.namespace).Patch(r.Context(), openAISecret, types.MergePatchType, payload, metav1.PatchOptions{})
		if err != nil {
			fail(w, 503, "could not save OpenAI settings")
			return
		}
		cfg = openAIConfigFromSecret(secret)
	}
	output(w, 200, map[string]bool{"configured": cfg.apiKey != "", "allowPublic": cfg.allowPublic})
}
