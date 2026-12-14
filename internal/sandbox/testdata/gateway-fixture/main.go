//go:build e2efake

// Command gateway-fixture runs the model gateway in front of a fake provider
// for the Docker integration test. It is a test fixture, not a product
// command, and calls no real provider.
//
// It reads the fake provider key from FIXTURE_UPSTREAM_KEY, issues one token
// for the job and attempt in its flags, prints "token=<token>" on standard
// output, and serves the gateway on :8080. Every gateway provider points at
// one fake provider on loopback, which replies with what it saw: whether the
// request carried the real key, and whether any header carried the token.
//
// With --tunnel it issues a tunnel grant instead, and routes every tunnel to
// a fake provider on loopback that serves TLS, as though it were the
// provider's API host. That one replies with the SHA-256 of the request's
// key header, so the test can check the sandbox's own login arrived without
// the fixture printing it, and whether any header carried the token. It
// is built only with the e2efake build tag.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/gateway"
)

func main() {
	jobID := flag.String("job-id", "", "job the token is for")
	generation := flag.Int64("generation", 0, "attempt the token is for")
	tunnel := flag.Bool("tunnel", false, "issue a tunnel grant to a fake TLS provider")
	flag.Parse()
	key := os.Getenv("FIXTURE_UPSTREAM_KEY")
	if key == "" || *jobID == "" {
		log.Fatal("gateway-fixture needs FIXTURE_UPSTREAM_KEY and --job-id")
	}

	var token string
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	go http.Serve(upstream, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawToken := false
		for _, values := range r.Header {
			for _, value := range values {
				sawToken = sawToken || strings.Contains(value, token)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"fake_upstream": true,
			"path":          r.URL.Path,
			"saw_real_key":  r.Header.Get("X-Api-Key") == key || r.Header.Get("X-Goog-Api-Key") == key || r.Header.Get("Authorization") == "Bearer "+key,
			"saw_token":     sawToken,
		})
	}))

	base := "http://" + upstream.Addr().String()
	gw, err := gateway.New(gateway.Config{
		Upstreams: map[gateway.Provider]gateway.Upstream{
			gateway.Anthropic: {BaseURL: base, Key: key},
			gateway.OpenAI:    {BaseURL: base, Key: key},
			gateway.Google:    {BaseURL: base, Key: key},
		},
		Logger: log.New(os.Stderr, "", 0),
	})
	if err != nil {
		log.Fatal(err)
	}
	if *tunnel {
		provider := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			login := r.Header.Get("X-Api-Key") + r.Header.Get("X-Goog-Api-Key")
			if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
				login = bearer
			}
			sum := sha256.Sum256([]byte(login))
			sawToken := false
			for _, values := range r.Header {
				for _, value := range values {
					sawToken = sawToken || strings.Contains(value, token)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"fake_provider": true,
				"host":          r.Host,
				"login_sha256":  hex.EncodeToString(sum[:]),
				"saw_token":     sawToken,
			})
		}))
		provider.StartTLS()
		gateway.RouteTunnelsTo(gw, provider.Listener.Addr().String())
	}
	token, err = gw.Issue(gateway.Grant{
		JobID: *jobID, Generation: *generation,
		Providers: []gateway.Provider{gateway.Anthropic, gateway.OpenAI, gateway.Google},
		ExpiresAt: time.Now().Add(10 * time.Minute), MaxRequests: 10, MaxRequestBytes: 1 << 20,
		Tunnel: *tunnel,
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("token=%s\n", token)
	server := gw.Server()
	server.Addr = ":8080"
	log.Fatal(server.ListenAndServe())
}
