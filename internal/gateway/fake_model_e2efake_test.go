//go:build e2efake

package gateway_test

import (
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/gateway"
)

// The end-to-end build may call the fake model on the Compose network over
// plain HTTP, and no other plain-HTTP origin.
func TestE2EFakeBuildAcceptsOnlyTheFakeModelOverHTTP(t *testing.T) {
	for _, provider := range []gateway.Provider{gateway.Anthropic, gateway.OpenAI, gateway.Google} {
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

// The end-to-end build can route a tunnel to a local fake provider; the
// gateway still admits only the grant's own hosts.
func TestE2EFakeBuildRoutesTunnelsToTheFakeProvider(t *testing.T) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	go func() {
		for {
			conn, err := upstream.Accept()
			if err != nil {
				return
			}
			conn.Write([]byte("fake provider"))
			conn.Close()
		}
	}()
	gw, err := gateway.New(gateway.Config{Upstreams: map[gateway.Provider]gateway.Upstream{gateway.Anthropic: {BaseURL: "http://127.0.0.1:1"}, gateway.OpenAI: {BaseURL: "http://127.0.0.1:1"}}})
	if err != nil {
		t.Fatal(err)
	}
	gateway.RouteTunnelsTo(gw, upstream.Addr().String())
	token, err := gw.Issue(gateway.Grant{JobID: "job-1", Generation: 1, Providers: []gateway.Provider{gateway.Anthropic}, ExpiresAt: time.Now().Add(time.Minute), MaxRequests: 5, MaxRequestBytes: 1 << 20, Tunnel: true})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(gw)
	defer server.Close()
	connect := func(host string) string {
		conn, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		auth := base64.StdEncoding.EncodeToString([]byte("factory:" + token))
		fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", host, host, auth)
		data, _ := io.ReadAll(conn)
		return string(data)
	}
	if got := connect("api.anthropic.com:443"); !strings.HasPrefix(got, "HTTP/1.1 200") || !strings.HasSuffix(got, "fake provider") {
		t.Fatalf("tunnel to the allowed host = %q", got)
	}
	if got := connect("api.openai.com:443"); !strings.HasPrefix(got, "HTTP/1.1 403") {
		t.Fatalf("tunnel to a host the grant does not allow = %q", got)
	}
	if got := connect("generativelanguage.googleapis.com:443"); !strings.HasPrefix(got, "HTTP/1.1 403") {
		t.Fatalf("tunnel to a host the grant does not allow = %q", got)
	}
	token, err = gw.Issue(gateway.Grant{JobID: "job-2", Generation: 1, Providers: []gateway.Provider{gateway.Google}, ExpiresAt: time.Now().Add(time.Minute), MaxRequests: 5, MaxRequestBytes: 1 << 20, Tunnel: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := connect("generativelanguage.googleapis.com:443"); !strings.HasPrefix(got, "HTTP/1.1 200") || !strings.HasSuffix(got, "fake provider") {
		t.Fatalf("tunnel to Google's API host = %q", got)
	}
}
