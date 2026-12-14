package restserver

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/gateway"
)

func writePrivate(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadGatewayConfigReadsSecretAndStaticKeys(t *testing.T) {
	dir := t.TempDir()
	secret, key := filepath.Join(dir, "admin-secret"), filepath.Join(dir, "anthropic-key")
	writePrivate(t, secret, strings.Repeat("s", 40))
	writePrivate(t, key, "sk-ant-static-0123456789abcdef0123456789")
	path := filepath.Join(dir, "gateway.json")
	writePrivate(t, path, fmt.Sprintf(`{"listen":":8080","admin_listen":"127.0.0.1:9090","admin_secret_file":%q,"upstreams":{"anthropic":{"key_file":%q},"openai":{"base_url":"https://llm.example/compat"}},"default_max_requests":50,"default_max_bytes":1048576}`, secret, key))
	cfg, err := LoadGatewayConfig(path)
	if err != nil {
		t.Fatalf("LoadGatewayConfig: %v", err)
	}
	if cfg.Listen != ":8080" || cfg.AdminListen != "127.0.0.1:9090" || cfg.Admin.Secret != strings.Repeat("s", 40) || cfg.Admin.DefaultMaxRequests != 50 || cfg.Admin.DefaultMaxRequestBytes != 1<<20 {
		t.Fatalf("config = %+v", cfg)
	}
	anthropic, openai := cfg.Gateway.Upstreams[gateway.Anthropic], cfg.Gateway.Upstreams[gateway.OpenAI]
	if anthropic.Key != "sk-ant-static-0123456789abcdef0123456789" || anthropic.BaseURL != "" || openai.Key != "" || openai.BaseURL != "https://llm.example/compat" {
		t.Fatalf("upstreams = %+v", cfg.Gateway.Upstreams)
	}
}

func TestLoadGatewayConfigIsStrict(t *testing.T) {
	dir := t.TempDir()
	secret, key, loose := filepath.Join(dir, "admin-secret"), filepath.Join(dir, "key"), filepath.Join(dir, "loose")
	writePrivate(t, secret, strings.Repeat("s", 40))
	writePrivate(t, key, "sk-ant-static-0123456789abcdef0123456789")
	writePrivate(t, loose, strings.Repeat("l", 40))
	if err := os.Chmod(loose, 0o644); err != nil {
		t.Fatal(err)
	}
	valid := fmt.Sprintf(`{"listen":":8080","admin_listen":"127.0.0.1:9090","admin_secret_file":%q,"upstreams":{"anthropic":{"key_file":%q}}}`, secret, key)
	path := filepath.Join(dir, "gateway.json")
	writePrivate(t, path, valid)
	if _, err := LoadGatewayConfig(path); err != nil {
		t.Fatalf("valid config refused: %v", err)
	}
	for name, document := range map[string]string{
		"unknown field":          strings.Replace(valid, `"listen"`, `"debug":true,"listen"`, 1),
		"duplicate key":          strings.Replace(valid, `"listen":":8080"`, `"listen":":8080","listen":":8081"`, 1),
		"trailing value":         valid + `{}`,
		"same listeners":         strings.Replace(valid, `":8080"`, `"127.0.0.1:9090"`, 1),
		"wildcard admin":         strings.Replace(valid, `"127.0.0.1:9090"`, `":9090"`, 1),
		"admin by host name":     strings.Replace(valid, `"127.0.0.1:9090"`, `"gateway:9090"`, 1),
		"no admin listener":      strings.Replace(valid, `"admin_listen":"127.0.0.1:9090",`, ``, 1),
		"bad listener":           strings.Replace(valid, `":8080"`, `"8080"`, 1),
		"relative secret file":   strings.Replace(valid, secret, "admin-secret", 1),
		"secret readable by all": strings.Replace(valid, secret, loose, 1),
		"missing secret file":    strings.Replace(valid, secret, secret+"-missing", 1),
		"no upstreams":           strings.Replace(valid, fmt.Sprintf(`{"anthropic":{"key_file":%q}}`, key), `{}`, 1),
		"unknown provider":       strings.Replace(valid, `"anthropic"`, `"gemini"`, 1),
		"unknown upstream field": strings.Replace(valid, `{"key_file"`, `{"key":"sk-inline","key_file"`, 1),
		"relative key file":      strings.Replace(valid, key, "key", 1),
		"plain HTTP upstream":    strings.Replace(valid, `{"key_file"`, `{"base_url":"http://llm.example","key_file"`, 1),
		"negative budget":        strings.Replace(valid, `"listen"`, `"default_max_requests":-1,"listen"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			writePrivate(t, path, document)
			if _, err := LoadGatewayConfig(path); err == nil {
				t.Fatalf("accepted invalid gateway config %s", name)
			} else if strings.Contains(err.Error(), "sk-ant-static") || strings.Contains(err.Error(), strings.Repeat("s", 40)) {
				t.Fatalf("the error shows a secret: %v", err)
			}
		})
	}
}
