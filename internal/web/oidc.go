package restweb

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	restserver "github.com/leehosanganson/factory/internal/server"
	"golang.org/x/oauth2"
)

const teamProvider = "oidc"

// Discovery is lazy. A broken service must not delay startup or password login.
type teamService struct {
	config         restserver.OIDCConfig
	setupDirectory string
	client         *http.Client
	mu             sync.Mutex
	discovery      *teamDiscovery
}

type teamDiscovery struct {
	done     chan struct{}
	checked  time.Time
	state    string
	provider *oidc.Provider
}

func TeamSignIn(config restserver.OIDCConfig, setupDirectory string) *SignInProvider {
	client := providerClient()
	client.Transport = teamTransport{}
	return &SignInProvider{Name: teamProvider, ClientID: config.ClientID, team: &teamService{config: config, setupDirectory: setupDirectory, client: client}}
}

func serviceURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.Contains(raw, "#") {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

// The same non-redirecting, bounded client serves discovery, keys and exchange.
type teamTransport struct{}

var errTeamUnavailable = errors.New("team service unavailable")

func (teamTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		return nil, errTeamUnavailable
	}
	if resp.StatusCode >= 500 {
		resp.Body.Close()
		return nil, errTeamUnavailable
	}
	// Stay below the OAuth client's 1 MiB truncation limit so oversize bodies fail.
	resp.Body = http.MaxBytesReader(nil, resp.Body, maxProviderResponseBytes-1)
	return resp, nil
}

func (s *teamService) discover(ctx context.Context, force bool) (*oidc.Provider, string, time.Time) {
	s.mu.Lock()
	d := s.discovery
	if d == nil || (!d.checked.IsZero() && (force || d.expired())) {
		d = &teamDiscovery{done: make(chan struct{})}
		s.discovery = d
		go s.fetchDiscovery(d)
	}
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, "unreachable", time.Time{}
	case <-d.done:
		return d.provider, d.state, d.checked
	}
}

func (d *teamDiscovery) expired() bool {
	ttl := 5 * time.Minute
	if d.provider == nil {
		ttl = 30 * time.Second
	}
	return time.Since(d.checked) >= ttl
}

// A caller can leave without cancelling the fetch shared by other requests.
func (s *teamService) fetchDiscovery(d *teamDiscovery) {
	var provider *oidc.Provider
	var state string
	defer func() {
		if recover() != nil {
			provider, state = nil, "invalid"
		}
		s.mu.Lock()
		d.provider, d.state, d.checked = provider, state, time.Now().UTC()
		close(d.done)
		s.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(oidc.ClientContext(context.Background(), s.client), providerTimeout)
	defer cancel()
	provider, state = s.check(ctx)
}

func (s *teamService) check(ctx context.Context) (*oidc.Provider, string) {
	c := s.config
	if !c.Valid(s.setupDirectory) || !serviceURL(c.Issuer) || strings.Contains(c.Issuer, "?") {
		return nil, "invalid"
	}
	if _, err := restserver.LoadSignInClientSecret(c.ClientSecretFile); err != nil {
		return nil, "invalid"
	}
	provider, err := oidc.NewProvider(ctx, c.Issuer)
	if err != nil {
		if errors.Is(err, errTeamUnavailable) || ctx.Err() != nil {
			return nil, "unreachable"
		}
		return nil, "invalid"
	}
	var metadata struct {
		Keys       string   `json:"jwks_uri"`
		Algorithms []string `json:"id_token_signing_alg_values_supported"`
	}
	ep := provider.Endpoint()
	if provider.Claims(&metadata) != nil || !serviceURL(ep.AuthURL) || !serviceURL(ep.TokenURL) || !serviceURL(metadata.Keys) {
		return nil, "invalid"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metadata.Keys, nil)
	if err != nil {
		return nil, "invalid"
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, "unreachable"
	}
	defer resp.Body.Close()
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	body, err := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || err != nil || json.Unmarshal(body, &set) != nil {
		return nil, "invalid"
	}
	if len(metadata.Algorithms) == 0 {
		metadata.Algorithms = []string{oidc.RS256}
	}
	for _, raw := range set.Keys {
		var key jose.JSONWebKey
		if json.Unmarshal(raw, &key) == nil && key.Valid() && key.IsPublic() && (key.Use == "" || key.Use == "sig") && supportsSigning(key, metadata.Algorithms) {
			return provider, "ok"
		}
	}
	return nil, "invalid"
}

func supportsSigning(key jose.JSONWebKey, algorithms []string) bool {
	if key.Algorithm != "" {
		if !slices.Contains(algorithms, key.Algorithm) {
			return false
		}
		algorithms = []string{key.Algorithm}
	}
	for _, alg := range algorithms {
		switch k := key.Key.(type) {
		case *rsa.PublicKey:
			switch alg {
			case oidc.RS256, oidc.RS384, oidc.RS512, oidc.PS256, oidc.PS384, oidc.PS512:
				return k.N.BitLen() >= 1024 && k.E >= 3
			}
		case *ecdsa.PublicKey:
			bits := k.Curve.Params().BitSize
			if alg == oidc.ES256 && bits == 256 || alg == oidc.ES384 && bits == 384 || alg == oidc.ES512 && bits == 521 {
				return true
			}
		case ed25519.PublicKey:
			if alg == oidc.EdDSA {
				return true
			}
		}
	}
	return false
}

func (s *teamService) authorize(ctx context.Context, flow *signInFlow, group string) string {
	provider, _, _ := s.discover(ctx, false)
	if provider == nil {
		return ""
	}
	scopes := []string{oidc.ScopeOpenID, "profile", "email"}
	if group != "" {
		scopes = append(scopes, "groups")
	}
	flow.oauth = oauth2.Config{ClientID: s.config.ClientID, Endpoint: provider.Endpoint(), RedirectURL: flow.redirectURI, Scopes: scopes}
	flow.idTokenVerifier = provider.Verifier(&oidc.Config{ClientID: s.config.ClientID})
	return flow.oauth.AuthCodeURL(flow.state, oauth2.S256ChallengeOption(flow.verifier), oidc.Nonce(flow.nonce))
}

func (s *teamService) identity(ctx context.Context, flow *signInFlow, code string) (restserver.Identity, error) {
	const failed = providerError("team sign-in failed")
	secret, err := restserver.LoadSignInClientSecret(s.config.ClientSecretFile)
	if err != nil {
		return restserver.Identity{}, failed
	}
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, s.client), providerTimeout)
	defer cancel()
	config := flow.oauth
	config.ClientSecret = secret.Value()
	token, err := config.Exchange(ctx, code, oauth2.VerifierOption(flow.verifier))
	if err != nil {
		return restserver.Identity{}, failed
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := flow.idTokenVerifier.Verify(ctx, raw)
	if err != nil || id.Issuer != s.config.Issuer || id.Subject == "" || id.Nonce != flow.nonce {
		return restserver.Identity{}, failed
	}
	// Both go-oidc and the struct below decode JSON with case folding.
	// Reject aliases even if the exact key is also present.
	var rawClaims map[string]json.RawMessage
	if id.Claims(&rawClaims) != nil {
		return restserver.Identity{}, failed
	}
	for key := range rawClaims {
		for _, name := range []string{"iss", "sub", "aud", "exp", "iat", "nbf", "nonce", "at_hash", "_claim_names", "_claim_sources", "email", "name", "groups", "azp"} {
			if key != name && strings.EqualFold(key, name) {
				return restserver.Identity{}, failed
			}
		}
	}
	var claims struct {
		Email           string   `json:"email"`
		Name            string   `json:"name"`
		Groups          []string `json:"groups"`
		AuthorizedParty string   `json:"azp"`
	}
	if id.Claims(&claims) != nil || (len(id.Audience) > 1 || claims.AuthorizedParty != "") && claims.AuthorizedParty != config.ClientID {
		return restserver.Identity{}, failed
	}
	return restserver.Identity{Provider: teamProvider, Issuer: id.Issuer, Subject: id.Subject, Label: claims.Email, DisplayName: claims.Name, Groups: claims.Groups}, nil
}
