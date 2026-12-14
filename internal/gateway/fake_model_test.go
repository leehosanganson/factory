//go:build !e2efake

package gateway_test

import (
	"testing"

	"github.com/leehosanganson/factory/internal/gateway"
)

// Only the end-to-end build may call the fake model over plain HTTP. This
// guards against that exception leaking into a production build.
func TestDefaultBuildRefusesTheEndToEndFakeModel(t *testing.T) {
	if _, err := gateway.New(gateway.Config{Upstreams: map[gateway.Provider]gateway.Upstream{gateway.Anthropic: {BaseURL: "http://model:8080"}}}); err == nil {
		t.Fatal("the default build accepted a plain-HTTP upstream that is not loopback")
	}
}
