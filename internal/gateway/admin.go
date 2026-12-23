package gateway

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	"inference.local/lab/internal/httpx"
)

// Secret holds the gateway configuration under ConfigKey.
const (
	Secret    = "inference-gateway"
	ConfigKey = "config.json"

	clientsPath = "/api/admin/gateway/clients"
	routesPath  = "/api/admin/gateway/routes"
	keyPrefix   = "il_"
)

// Managed serves the gateway and its admin API. Client credentials are stored
// as SHA-256 hashes in a Kubernetes Secret; the in-process gateway is swapped
// after each successful update.
type Managed struct {
	client    ctrlclient.Client
	namespace string
	next      http.Handler

	mu      sync.RWMutex
	handler http.Handler
	mutate  sync.Mutex
}

// WrapManaged returns a gateway configured from raw JSON whose clients and
// routes can be changed through the admin API.
func WrapManaged(next http.Handler, raw string, c ctrlclient.Client, namespace string) (*Managed, error) {
	h, err := Wrap(next, raw)
	if err != nil {
		return nil, err
	}
	return &Managed{client: c, namespace: namespace, next: next, handler: h}, nil
}

// ServeHTTP implements http.Handler.
func (m *Managed) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == routesPath || r.URL.Path == clientsPath || strings.HasPrefix(r.URL.Path, clientsPath+"/") {
		m.admin(w, r)
		return
	}
	m.mu.RLock()
	h := m.handler
	m.mu.RUnlock()
	h.ServeHTTP(w, r)
}

// adminError is an admin API failure with its HTTP status.
type adminError struct {
	code int
	msg  string
}

func (e *adminError) Error() string { return e.msg }

func fail(code int, msg string) error { return &adminError{code, msg} }

func writeError(w http.ResponseWriter, err error) {
	if ae, ok := errors.AsType[*adminError](err); ok {
		httpx.Error(w, ae.code, ae.msg)
		return
	}
	httpx.Error(w, http.StatusInternalServerError, "gateway configuration update failed")
}

func (m *Managed) admin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if m.client == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "gateway configuration unavailable")
		return
	}
	m.mutate.Lock()
	defer m.mutate.Unlock()

	secret := &corev1.Secret{}
	if err := m.client.Get(r.Context(), types.NamespacedName{Namespace: m.namespace, Name: Secret}, secret); err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "gateway Secret unavailable")
		return
	}
	var cfg Config
	if raw := secret.Data[ConfigKey]; len(raw) > 0 && json.Unmarshal(raw, &cfg) != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "invalid gateway configuration")
		return
	}

	// Reads never return existing hashes or legacy plaintext credentials.
	if r.Method == http.MethodGet {
		switch r.URL.Path {
		case routesPath:
			if cfg.Routes == nil {
				cfg.Routes = map[string]Route{}
			}
			httpx.JSON(w, http.StatusOK, cfg.Routes)
			return
		case clientsPath:
			clients := make([]ClientConfig, 0, len(cfg.Clients))
			for _, c := range cfg.Clients {
				clients = append(clients, c.Redacted())
			}
			httpx.JSON(w, http.StatusOK, clients)
			return
		}
	}

	key, err := m.apply(r, &cfg)
	if err == nil {
		err = m.save(r.Context(), secret, &cfg)
	}
	if err != nil {
		writeError(w, err)
		return
	}
	if key != "" {
		httpx.JSON(w, http.StatusOK, map[string]string{"apiKey": key})
	} else {
		httpx.JSON(w, http.StatusOK, map[string]bool{"saved": true})
	}
}

// apply performs the requested change on cfg and returns any generated key.
func (m *Managed) apply(r *http.Request, cfg *Config) (string, error) {
	path := r.URL.Path
	switch {
	case r.Method == http.MethodPut && path == routesPath:
		return "", m.setRoutes(r, cfg)
	case r.Method == http.MethodPost && path == clientsPath:
		return createClient(r, cfg)
	}
	id, ok := strings.CutPrefix(path, clientsPath+"/")
	if !ok {
		return "", fail(http.StatusNotFound, "client not found")
	}
	if r.Method == http.MethodPost {
		if id, ok := strings.CutSuffix(id, "/rotate"); ok {
			return rotateClient(cfg, id)
		}
	}
	idx := clientIndex(cfg, id)
	switch {
	case idx < 0:
		return "", fail(http.StatusNotFound, "client not found")
	case r.Method == http.MethodPut:
		return "", updateClient(r, cfg, idx)
	case r.Method == http.MethodDelete:
		cfg.Clients = append(cfg.Clients[:idx], cfg.Clients[idx+1:]...)
		return "", nil
	}
	return "", fail(http.StatusNotFound, "client not found")
}

func clientIndex(cfg *Config, id string) int {
	for i, c := range cfg.Clients {
		if c.ID == id {
			return i
		}
	}
	return -1
}

func decodeBody(r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(nil, r.Body, httpx.MaxBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return fail(http.StatusBadRequest, "invalid JSON request")
	}
	return nil
}

func (m *Managed) setRoutes(r *http.Request, cfg *Config) error {
	var routes map[string]Route
	if err := decodeBody(r, &routes); err != nil {
		return err
	}
	if routes == nil {
		return fail(http.StatusBadRequest, "routing groups are required")
	}
	models, err := HandlerCatalog{Handler: m.next}.ModelIDs(r.Context())
	if err != nil {
		return fail(http.StatusServiceUnavailable, "model catalog unavailable")
	}
	for name, route := range routes {
		if models[name] {
			return fail(http.StatusConflict, "routing group ID conflicts with a registered model")
		}
		for _, target := range route.Targets {
			if !models[target] {
				return fail(http.StatusBadRequest, "routing targets must be registered models")
			}
		}
	}
	cfg.Routes = routes
	return nil
}

func createClient(r *http.Request, cfg *Config) (string, error) {
	var p ClientConfig
	if err := decodeBody(r, &p); err != nil {
		return "", err
	}
	if p.APIKey != "" || p.KeyHash != "" {
		return "", fail(http.StatusBadRequest, "credentials are generated by the server")
	}
	if clientIndex(cfg, p.ID) >= 0 {
		return "", fail(http.StatusConflict, "client already exists")
	}
	key, err := newKey()
	if err != nil {
		return "", fail(http.StatusInternalServerError, "could not generate key")
	}
	p.KeyHash = hashKey(key)
	cfg.Clients = append(cfg.Clients, p)
	return key, nil
}

func updateClient(r *http.Request, cfg *Config, idx int) error {
	var p ClientConfig
	if err := decodeBody(r, &p); err != nil {
		return err
	}
	if p.ID != cfg.Clients[idx].ID || p.APIKey != "" || p.KeyHash != "" {
		return fail(http.StatusBadRequest, "invalid client update")
	}
	p.APIKey, p.KeyHash = cfg.Clients[idx].APIKey, cfg.Clients[idx].KeyHash
	cfg.Clients[idx] = p
	return nil
}

func rotateClient(cfg *Config, id string) (string, error) {
	idx := clientIndex(cfg, id)
	if idx < 0 {
		return "", fail(http.StatusNotFound, "client not found")
	}
	key, err := newKey()
	if err != nil {
		return "", fail(http.StatusInternalServerError, "could not generate key")
	}
	cfg.Clients[idx].APIKey = ""
	cfg.Clients[idx].KeyHash = hashKey(key)
	return key, nil
}

// save validates cfg, persists it with optimistic concurrency and swaps the
// running gateway.
func (m *Managed) save(ctx context.Context, secret *corev1.Secret, cfg *Config) error {
	// Migrate legacy plaintext keys in the same write, preserving their validity.
	for i := range cfg.Clients {
		if cfg.Clients[i].APIKey != "" {
			cfg.Clients[i].KeyHash = hashKey(cfg.Clients[i].APIKey)
			cfg.Clients[i].APIKey = ""
		}
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return fail(http.StatusBadRequest, "invalid client configuration")
	}
	h, err := Wrap(m.next, string(raw))
	if err != nil {
		return fail(http.StatusBadRequest, "invalid client configuration")
	}
	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	secret.Data[ConfigKey] = raw
	if err := m.client.Update(ctx, secret); err != nil {
		return fail(http.StatusConflict, "gateway configuration changed or could not be saved; refresh and retry")
	}
	m.mu.Lock()
	m.handler = h
	m.mu.Unlock()
	return nil
}

func newKey() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return keyPrefix + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}
