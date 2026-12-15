package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// OpenAISecret stores the external provider key.
const OpenAISecret = "inference-openai"

const (
	secretKeyAPIKey      = "api-key"
	secretKeyAllowPublic = "allow-public"
	maxAPIKeyLength      = 512
)

// ErrInvalidAPIKey is returned for keys that are empty, too long or contain
// non-printable characters.
var ErrInvalidAPIKey = errors.New("enter a valid API key")

// ErrPublicWithoutKey is returned when enabling public access without a key.
var ErrPublicWithoutKey = errors.New("configure an API key before enabling public access")

// OpenAIConfig is the external provider configuration.
type OpenAIConfig struct {
	APIKey      string
	AllowPublic bool
}

// Configured reports whether an API key is set.
func (c OpenAIConfig) Configured() bool { return c.APIKey != "" }

// Visible reports whether external models may be served for ctx; anonymous
// public requests require an explicit opt-in.
func (c OpenAIConfig) Visible(ctx context.Context) bool {
	return !IsPublic(ctx) || c.AllowPublic
}

func openAIConfigFromSecret(secret *corev1.Secret) OpenAIConfig {
	key := strings.TrimSpace(string(secret.Data[secretKeyAPIKey]))
	return OpenAIConfig{APIKey: key, AllowPublic: key != "" && string(secret.Data[secretKeyAllowPublic]) == "true"}
}

// OpenAIConfig reads the provider configuration.
func (s *Service) OpenAIConfig(ctx context.Context) (OpenAIConfig, error) {
	secret := &corev1.Secret{}
	if err := s.Client.Get(ctx, s.Key(OpenAISecret), secret); err != nil {
		return OpenAIConfig{}, err
	}
	return openAIConfigFromSecret(secret), nil
}

// ModelOpenAIConfig reads the provider configuration only for external models.
func (s *Service) ModelOpenAIConfig(ctx context.Context, m Model) (OpenAIConfig, error) {
	if !m.IsExternal() {
		return OpenAIConfig{}, nil
	}
	return s.OpenAIConfig(ctx)
}

// OpenAIUpdate changes provider settings; nil fields are left unchanged.
type OpenAIUpdate struct {
	APIKey      *string `json:"apiKey"`
	AllowPublic *bool   `json:"allowPublic"`
}

// UpdateOpenAI validates and persists u.
func (s *Service) UpdateOpenAI(ctx context.Context, u OpenAIUpdate) (OpenAIConfig, error) {
	cfg, err := s.OpenAIConfig(ctx)
	if err != nil {
		return cfg, err
	}
	data := map[string]any{}
	if u.APIKey != nil {
		key := strings.TrimSpace(*u.APIKey)
		if key == "" || len(key) > maxAPIKeyLength || strings.IndexFunc(key, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
			return cfg, ErrInvalidAPIKey
		}
		cfg.APIKey = key
		data[secretKeyAPIKey] = []byte(key)
	}
	if u.AllowPublic != nil {
		if *u.AllowPublic && cfg.APIKey == "" {
			return cfg, ErrPublicWithoutKey
		}
		data[secretKeyAllowPublic] = []byte(strconv.FormatBool(*u.AllowPublic))
	}
	if len(data) == 0 {
		return cfg, nil
	}
	return s.patchOpenAI(ctx, data)
}

// ClearOpenAI removes the provider key and public access.
func (s *Service) ClearOpenAI(ctx context.Context) (OpenAIConfig, error) {
	return s.patchOpenAI(ctx, map[string]any{secretKeyAPIKey: nil, secretKeyAllowPublic: nil})
}

func (s *Service) patchOpenAI(ctx context.Context, data map[string]any) (OpenAIConfig, error) {
	payload, err := json.Marshal(map[string]any{"data": data})
	if err != nil {
		return OpenAIConfig{}, err
	}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: OpenAISecret, Namespace: s.Namespace}}
	if err := s.Client.Patch(ctx, secret, client.RawPatch(types.MergePatchType, payload)); err != nil {
		return OpenAIConfig{}, err
	}
	return openAIConfigFromSecret(secret), nil
}

type publicKey struct{}

// WithPublic marks ctx as an anonymous request from the public internet.
func WithPublic(ctx context.Context) context.Context {
	return context.WithValue(ctx, publicKey{}, true)
}

// IsPublic reports whether ctx belongs to an anonymous public request.
func IsPublic(ctx context.Context) bool {
	public, _ := ctx.Value(publicKey{}).(bool)
	return public
}
