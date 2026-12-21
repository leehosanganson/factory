package restserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/leehosanganson/factory/internal/gateway"
)

// gatewayFileConfig is the strict JSON file `factory gateway --config` reads.
// Secrets live in their own private files, never in this JSON.
type gatewayFileConfig struct {
	Listen             string                           `json:"listen"`
	AdminListen        string                           `json:"admin_listen"`
	AdminSecretFile    string                           `json:"admin_secret_file"`
	Upstreams          map[string]gatewayUpstreamConfig `json:"upstreams"`
	DefaultMaxRequests int                              `json:"default_max_requests,omitempty"`
	DefaultMaxBytes    int64                            `json:"default_max_bytes,omitempty"`
}

type gatewayUpstreamConfig struct {
	BaseURL string `json:"base_url,omitempty"`
	// KeyFile holds an optional static key, used for grants that bring no
	// key of their own.
	KeyFile string `json:"key_file,omitempty"`
}

// LoadGatewayConfig reads and checks the model gateway's config and the
// secret files it names.
func LoadGatewayConfig(path string) (gateway.ServiceConfig, error) {
	file, err := os.Open(path)
	if err != nil {
		return gateway.ServiceConfig{}, fmt.Errorf("open gateway config: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, configFileLimit+1))
	if err != nil || len(data) > configFileLimit {
		return gateway.ServiceConfig{}, errors.New("read gateway config: invalid or oversized config")
	}
	if err := validateUniqueJSON(data); err != nil {
		return gateway.ServiceConfig{}, errors.New("parse gateway config: invalid JSON")
	}
	var fileConfig gatewayFileConfig
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fileConfig); err != nil || decoder.Decode(new(any)) != io.EOF {
		return gateway.ServiceConfig{}, errors.New("parse gateway config: invalid schema")
	}
	cfg, err := fileConfig.load()
	if err != nil {
		return gateway.ServiceConfig{}, fmt.Errorf("invalid gateway config: %w", err)
	}
	return cfg, nil
}

func (c gatewayFileConfig) load() (gateway.ServiceConfig, error) {
	if err := (gateway.ServiceConfig{Listen: c.Listen, AdminListen: c.AdminListen}).Validate(); err != nil {
		return gateway.ServiceConfig{}, err
	}
	if c.DefaultMaxRequests < 0 || c.DefaultMaxBytes < 0 {
		return gateway.ServiceConfig{}, errors.New("default budgets must not be negative")
	}
	secret, err := readGatewaySecretFile(c.AdminSecretFile)
	if err != nil {
		return gateway.ServiceConfig{}, fmt.Errorf("admin_secret_file: %w", err)
	}
	if len(c.Upstreams) == 0 {
		return gateway.ServiceConfig{}, errors.New("upstreams must name at least one provider")
	}
	upstreams := map[gateway.Provider]gateway.Upstream{}
	for name, upstream := range c.Upstreams {
		key := ""
		if upstream.KeyFile != "" {
			if key, err = readGatewaySecretFile(upstream.KeyFile); err != nil {
				return gateway.ServiceConfig{}, fmt.Errorf("upstreams.%s.key_file: %w", name, err)
			}
		}
		upstreams[gateway.Provider(name)] = gateway.Upstream{BaseURL: upstream.BaseURL, Key: key}
	}
	cfg := gateway.ServiceConfig{
		Listen:      c.Listen,
		AdminListen: c.AdminListen,
		Gateway:     gateway.Config{Upstreams: upstreams},
		Admin:       gateway.AdminConfig{Secret: secret, DefaultMaxRequests: c.DefaultMaxRequests, DefaultMaxRequestBytes: c.DefaultMaxBytes},
	}
	// New and AdminHandler hold the provider, URL, key, and secret rules.
	gw, err := gateway.New(cfg.Gateway)
	if err != nil {
		return gateway.ServiceConfig{}, err
	}
	if _, err := gw.AdminHandler(cfg.Admin); err != nil {
		return gateway.ServiceConfig{}, err
	}
	return cfg, nil
}

// LoadGatewayAdminSecret reads the secret a sandboxed Worker presents to the
// model gateway's admin API, under the same file rules as the gateway's own.
func LoadGatewayAdminSecret(path string) (string, error) {
	secret, err := readGatewaySecretFile(path)
	if err != nil {
		return "", fmt.Errorf("sandbox gateway.admin_secret_file %w", err)
	}
	return secret, nil
}

// readGatewaySecretFile reads a private, owner-only file holding one secret.
func readGatewaySecretFile(path string) (string, error) {
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return "", errors.New("must be an absolute path")
	}
	secret, err := LoadWebhookSecret(path)
	if err != nil {
		return "", errors.New("must be a private (0600 or 0400), owner-readable regular file, or a read-only root-owned file such as a Kubernetes Secret, holding one secret of 32 to 4096 bytes without a newline")
	}
	return string(secret.Value()), nil
}
