package gateway_test

import (
	"context"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/gateway"
)

func TestServiceAdminListenerMustBindOneAddress(t *testing.T) {
	for _, admin := range []string{"127.0.0.1:9090", "[::1]:9090", "10.20.0.5:9090", "[fd00::5]:9090"} {
		if err := (gateway.ServiceConfig{Listen: ":8080", AdminListen: admin}).Validate(); err != nil {
			t.Errorf("admin_listen %q: %v", admin, err)
		}
	}
	for name, cfg := range map[string]gateway.ServiceConfig{
		"no sandbox listener":  {AdminListen: "127.0.0.1:9090"},
		"no admin listener":    {Listen: ":8080"},
		"same listeners":       {Listen: "127.0.0.1:9090", AdminListen: "127.0.0.1:9090"},
		"bad sandbox listener": {Listen: "8080", AdminListen: "127.0.0.1:9090"},
		"admin on every IPv4":  {Listen: ":8080", AdminListen: "0.0.0.0:9090"},
		"admin on every IPv6":  {Listen: ":8080", AdminListen: "[::]:9090"},
		"admin with no host":   {Listen: ":8080", AdminListen: ":9090"},
		"admin by host name":   {Listen: ":8080", AdminListen: "gateway:9090"},
		"admin by localhost":   {Listen: ":8080", AdminListen: "localhost:9090"},
		"admin without a port": {Listen: ":8080", AdminListen: "127.0.0.1"},
		"admin on port zero":   {Listen: ":8080", AdminListen: "127.0.0.1:0"},
	} {
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s: Validate accepted %+v", name, cfg)
		}
	}
}

func TestServeRefusesAWildcardAdminListener(t *testing.T) {
	err := gateway.Serve(context.Background(), gateway.ServiceConfig{Listen: "127.0.0.1:0", AdminListen: ":0", Admin: gateway.AdminConfig{Secret: adminSecret}})
	if err == nil || !strings.Contains(err.Error(), "admin_listen") {
		t.Fatalf("Serve with a wildcard admin listener = %v", err)
	}
}
