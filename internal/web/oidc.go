package restweb

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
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
	checked        time.Time
	state          string
	provider       *oidc.Provider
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
	defer s.mu.Unlock()
	ttl := 5 * time.Minute
	if s.provider == nil {
		ttl = 30 * time.Second
	}
	if force || time.Since(s.checked) >= ttl {
		ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, s.client), providerTimeout)
		defer cancel()
		s.provider, s.state = s.check(ctx)
		s.checked = time.Now().UTC()
	}
	return s.provider, s.state, s.checked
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
		Keys string `json:"jwks_uri"`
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
		Keys []struct {
			Type string `json:"kty"`
		} `json:"keys"`
	}
	body, err := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || err != nil || json.Unmarshal(body, &set) != nil || len(set.Keys) == 0 || set.Keys[0].Type == "" {
		return nil, "invalid"
	}
	return provider, "ok"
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
