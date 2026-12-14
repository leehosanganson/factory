//go:build e2efake

package gateway_test

import (
	"testing"

	"github.com/leehosanganson/factory/internal/gateway"
)

// The end-to-end build may call the fake model on the Compose network over
// plain HTTP, and no other plain-HTTP origin.
func TestE2EFakeBuildAcceptsOnlyTheFakeModelOverHTTP(t *testing.T) {
	for _, provider := range []gateway.Provider{gateway.Anthropic, gateway.OpenAI} {
		if _, err := gateway.New(gateway.Config{Upstreams: map[gateway.Provider]gateway.Upstream{provider: {BaseURL: "http://model:8080"}}}); err != nil {
			t.Fatalf("%s: the fake model was refused: %v", provider, err)
		}
	}
	for _, base := range []string{"http://model:9090", "http://models:8080", "http://api.example.com"} {
		if _, err := gateway.New(gateway.Config{Upstreams: map[gateway.Provider]gateway.Upstream{gateway.Anthropic: {BaseURL: base}}}); err == nil {
			t.Errorf("accepted plain-HTTP upstream %s", base)
		}
	}
}
