// Package gateway implements the authenticated inference gateway: per-client
// API keys, model allow-lists, rate and estimated-token budgets, concurrency
// limits, aliases and multi-target routing groups.
//
// The gateway is a single-process implementation; limits are not shared
// between platform API replicas.
package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"inference.local/lab/internal/validation"
)

// Routing policies for multi-target groups.
const (
	PolicyLeastInflight  = "least-inflight"
	PolicyRoundRobin     = "round-robin"
	PolicyPriority       = "priority"
	PolicyRuntimeQueue   = "runtime-queue"
	PolicyPrefixAffinity = "prefix-affinity"
)

var policies = map[string]bool{
	"":                   true,
	PolicyLeastInflight:  true,
	PolicyRoundRobin:     true,
	PolicyPriority:       true,
	PolicyRuntimeQueue:   true,
	PolicyPrefixAffinity: true,
}

// Configuration bounds.
const (
	maxClients       = 100
	maxClientIDLen   = 64
	maxRoutes        = 20
	maxRouteTargets  = 10
	minAPIKeyLength  = 32
	maxAPIKeyLength  = 512
	maxRequestsPM    = 100000
	maxTokensPM      = 10000000
	maxInputBytes    = 65536
	maxOutputTokens  = 1024
	maxConcurrent    = 1000
	maxTimeoutSecond = 180
)

// Config is the gateway configuration stored in a Kubernetes Secret.
type Config struct {
	Clients []ClientConfig    `json:"clients"`
	Aliases map[string]string `json:"aliases"`
	Routes  map[string]Route  `json:"routes,omitempty"`
}

// Route is a routing group that load-balances across catalog models.
type Route struct {
	Targets []string `json:"targets"`
	Policy  string   `json:"policy,omitempty"`
}

// ClientConfig is the policy of one gateway client. APIKey is a legacy
// plaintext credential; new clients store only KeyHash.
type ClientConfig struct {
	ID                       string   `json:"id"`
	APIKey                   string   `json:"apiKey"`
	KeyHash                  string   `json:"keyHash,omitempty"`
	Models                   []string `json:"models"`
	RequestsPerMinute        int      `json:"requestsPerMinute"`
	EstimatedTokensPerMinute int      `json:"estimatedTokensPerMinute"`
	MaxInputBytes            int      `json:"maxInputBytes"`
	MaxOutputTokens          int      `json:"maxOutputTokens"`
	MaxConcurrent            int      `json:"maxConcurrent"`
	TimeoutSeconds           int      `json:"timeoutSeconds"`
}

// Redacted returns c without credentials.
func (c ClientConfig) Redacted() ClientConfig {
	c.APIKey, c.KeyHash = "", ""
	return c
}

// ParseConfig strictly decodes and validates a JSON configuration.
func ParseConfig(raw string) (*Config, error) {
	var cfg Config
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse gateway configuration: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("trailing gateway configuration")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func isGatewayModel(s string) bool { return validation.IsModelID(s) }

// Validate checks client policies, aliases and routes.
func (cfg *Config) Validate() error {
	if len(cfg.Clients) > maxClients {
		return fmt.Errorf("gateway supports at most %d clients", maxClients)
	}
	ids := map[string]bool{}
	keys := map[[32]byte]bool{}
	for _, p := range cfg.Clients {
		if err := p.validate(); err != nil {
			return err
		}
		if ids[p.ID] {
			return errors.New("invalid gateway client configuration")
		}
		digest, err := p.digest()
		if err != nil {
			return err
		}
		if keys[digest] {
			return errors.New("gateway keys must be unique")
		}
		ids[p.ID], keys[digest] = true, true
	}
	for alias, target := range cfg.Aliases {
		if !isGatewayModel(alias) || !isGatewayModel(target) {
			return errors.New("invalid gateway alias")
		}
	}
	if len(cfg.Routes) > maxRoutes {
		return errors.New("too many routing groups")
	}
	for name, route := range cfg.Routes {
		if !isGatewayModel(name) || cfg.Aliases[name] != "" || len(route.Targets) < 1 || len(route.Targets) > maxRouteTargets || !policies[route.Policy] {
			return errors.New("invalid routing group")
		}
		seen := map[string]bool{}
		for _, target := range route.Targets {
			if !isGatewayModel(target) || target == name || seen[target] {
				return errors.New("invalid routing target")
			}
			seen[target] = true
		}
	}
	return nil
}

func (p ClientConfig) validate() error {
	if p.ID == "" || len(p.ID) > maxClientIDLen || !validation.IsName(p.ID) || len(p.Models) == 0 ||
		p.RequestsPerMinute < 1 || p.RequestsPerMinute > maxRequestsPM ||
		p.EstimatedTokensPerMinute < 1 || p.EstimatedTokensPerMinute > maxTokensPM ||
		p.MaxInputBytes < 1 || p.MaxInputBytes > maxInputBytes ||
		p.MaxOutputTokens < 1 || p.MaxOutputTokens > maxOutputTokens ||
		p.MaxConcurrent < 1 || p.MaxConcurrent > maxConcurrent ||
		p.TimeoutSeconds < 1 || p.TimeoutSeconds > maxTimeoutSecond {
		return errors.New("invalid gateway client configuration")
	}
	for _, model := range p.Models {
		if !isGatewayModel(model) {
			return errors.New("invalid permitted model")
		}
	}
	return nil
}

// digest returns the SHA-256 of the client key from KeyHash or legacy APIKey.
func (p ClientConfig) digest() ([32]byte, error) {
	var digest [32]byte
	switch {
	case p.KeyHash != "" && p.APIKey == "":
		decoded, err := hex.DecodeString(p.KeyHash)
		if err != nil || len(decoded) != len(digest) {
			return digest, errors.New("invalid gateway key hash")
		}
		copy(digest[:], decoded)
	case p.KeyHash == "" && len(p.APIKey) >= minAPIKeyLength && len(p.APIKey) <= maxAPIKeyLength:
		digest = sha256.Sum256([]byte(p.APIKey))
	default:
		return digest, errors.New("invalid gateway client credential")
	}
	return digest, nil
}
