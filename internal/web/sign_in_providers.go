package restweb

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	providerTimeout          = 10 * time.Second
	maxProviderResponseBytes = 1 << 20
	// idTokenSkew is how far the server's clock may differ from Google's.
	idTokenSkew = time.Minute
	// signingKeysTTL is how long Google's signing keys are kept before they are fetched again.
	signingKeysTTL = time.Hour
	// signingKeysRetry is how soon after one fetch of the keys another may start,
	// so tokens naming unknown keys cannot make the server fetch them over and over.
	signingKeysRetry = 10 * time.Second
	minRSAKeyBits    = 2048
	googleProvider   = "google"
	githubProvider   = "github"
)

// SignInProvider is an OAuth app at Google or GitHub that an account can sign
// in with once the account has linked its identity there. Google is OpenID
// Connect: the identity is the ID token's subject. GitHub is OAuth: the identity
// is the numeric user ID that GET /user returns. Both use PKCE.
type SignInProvider struct {
	Name         string
	ClientID     string
	clientSecret string
	AuthorizeURL string
	TokenURL     string
	// Issuers and KeysURL check Google's ID token.
	Issuers []string
	KeysURL string
	// UserURL is GitHub's user endpoint.
	UserURL string
	client  *http.Client

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	fetched time.Time
	// attempted is when the last fetch of the keys started, whether or not it worked.
	attempted time.Time
}

// GoogleSignIn is sign-in with Google for the OAuth client clientID.
func GoogleSignIn(clientID, clientSecret string) *SignInProvider {
	return &SignInProvider{Name: googleProvider, ClientID: clientID, clientSecret: clientSecret, AuthorizeURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token", KeysURL: "https://www.googleapis.com/oauth2/v3/certs", Issuers: []string{"https://accounts.google.com", "accounts.google.com"}, client: providerClient()}
}

// GitHubSignIn is sign-in with GitHub for the OAuth app clientID.
func GitHubSignIn(clientID, clientSecret string) *SignInProvider {
	return &SignInProvider{Name: githubProvider, ClientID: clientID, clientSecret: clientSecret, AuthorizeURL: "https://github.com/login/oauth/authorize", TokenURL: "https://github.com/login/oauth/access_token", UserURL: "https://api.github.com/user", client: providerClient()}
}

func providerClient() *http.Client {
	return &http.Client{Timeout: providerTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// UseSignInTestOrigin points every provider endpoint at origin, a fake
// provider on this computer, for browser tests. origin must be an http URL
// with a loopback host and nothing after the port.
func UseSignInTestOrigin(origin string, providers ...*SignInProvider) error {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme != "http" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("FACTORY_SIGN_IN_TEST_ORIGIN must be http://127.0.0.1:<port> or http://localhost:<port>")
	}
	host := parsed.Hostname()
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("FACTORY_SIGN_IN_TEST_ORIGIN must be http://127.0.0.1:<port> or http://localhost:<port>")
	}
	for _, provider := range providers {
		base := origin + "/" + provider.Name
		provider.AuthorizeURL, provider.TokenURL = base+"/authorize", base+"/token"
		if provider.Name == googleProvider {
			provider.KeysURL, provider.Issuers = base+"/keys", []string{base}
		} else {
			provider.UserURL = base + "/user"
		}
	}
	return nil
}

// authorizeURL is where the browser goes to sign in at the provider.
func (p *SignInProvider) authorizeURL(flow *signInFlow) string {
	challenge := sha256.Sum256([]byte(flow.verifier))
	query := url.Values{
		"client_id":             {p.ClientID},
		"redirect_uri":          {flow.redirectURI},
		"response_type":         {"code"},
		"state":                 {flow.state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}
	if p.Name == googleProvider {
		query.Set("scope", "openid email")
		query.Set("nonce", flow.nonce)
		query.Set("prompt", "select_account")
	} else {
		query.Set("allow_signup", "false")
	}
	return p.AuthorizeURL + "?" + query.Encode()
}

// providerError is a failed exchange. Its text names the step, never a token or a response body.
type providerError string

func (e providerError) Error() string { return string(e) }

// identity exchanges the authorization code for the identity it signs in. The
// access token is used at once and then dropped; nothing from the provider is
// kept except the identity.
func (p *SignInProvider) identity(ctx context.Context, flow *signInFlow, code string, now time.Time) (restserver.Identity, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {flow.redirectURI}, "client_id": {p.ClientID}, "client_secret": {p.clientSecret}, "code_verifier": {flow.verifier}}
	var tokens struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
		Error       string `json:"error"`
	}
	if err := p.call(ctx, http.MethodPost, p.TokenURL, form, "", &tokens); err != nil {
		return restserver.Identity{}, providerError("code exchange failed")
	}
	if tokens.Error != "" {
		return restserver.Identity{}, providerError("code exchange refused")
	}
	if p.Name == googleProvider {
		return p.verifyIDToken(ctx, tokens.IDToken, flow.nonce, now)
	}
	if tokens.AccessToken == "" {
		return restserver.Identity{}, providerError("code exchange refused")
	}
	var user struct {
		ID    json.Number `json:"id"`
		Login string      `json:"login"`
	}
	if err := p.call(ctx, http.MethodGet, p.UserURL, nil, tokens.AccessToken, &user); err != nil {
		return restserver.Identity{}, providerError("user lookup failed")
	}
	if id, err := strconv.ParseInt(user.ID.String(), 10, 64); err != nil || id <= 0 {
		return restserver.Identity{}, providerError("user lookup returned no user ID")
	}
	return restserver.Identity{Provider: githubProvider, Subject: user.ID.String(), Label: user.Login}, nil
}

// call sends one request to the provider and decodes its JSON reply. A form
// is posted; a bearer token authorizes a GET.
func (p *SignInProvider) call(ctx context.Context, method, endpoint string, form url.Values, bearer string, into any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "Factory")
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
		request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	response, err := p.client.Do(request)
	if err != nil {
		return errors.New("provider unreachable")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("provider replied %d", response.StatusCode)
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, maxProviderResponseBytes))
	decoder.UseNumber()
	return decoder.Decode(into)
}

// verifyIDToken checks Google's ID token: its RS256 signature against Google's
// published keys, the issuer, the audience, the times, the nonce this sign-in
// sent and a verified email address.
func (p *SignInProvider) verifyIDToken(ctx context.Context, token, nonce string, now time.Time) (restserver.Identity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return restserver.Identity{}, providerError("ID token is malformed")
	}
	var header struct {
		Algorithm string `json:"alg"`
		KeyID     string `json:"kid"`
	}
	if decodeSegment(parts[0], &header) != nil {
		return restserver.Identity{}, providerError("ID token header is malformed")
	}
	if header.Algorithm != "RS256" || header.KeyID == "" {
		return restserver.Identity{}, providerError("ID token is not signed with RS256 under a named key")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return restserver.Identity{}, providerError("ID token signature is malformed")
	}
	key, err := p.signingKey(ctx, header.KeyID, now)
	if err != nil {
		return restserver.Identity{}, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) != nil {
		return restserver.Identity{}, providerError("ID token signature is not valid")
	}
	var claims struct {
		Issuer        string          `json:"iss"`
		Audience      json.RawMessage `json:"aud"`
		AuthorizedBy  string          `json:"azp"`
		Subject       string          `json:"sub"`
		Expires       json.Number     `json:"exp"`
		IssuedAt      json.Number     `json:"iat"`
		Nonce         string          `json:"nonce"`
		Email         string          `json:"email"`
		EmailVerified bool            `json:"email_verified"`
	}
	if decodeSegment(parts[1], &claims) != nil {
		return restserver.Identity{}, providerError("ID token claims are malformed")
	}
	if !slices.Contains(p.Issuers, claims.Issuer) {
		return restserver.Identity{}, providerError("ID token issuer is wrong")
	}
	if !p.audienceMatches(claims.Audience, claims.AuthorizedBy) {
		return restserver.Identity{}, providerError("ID token audience is wrong")
	}
	expires, expiresErr := claims.Expires.Int64()
	issued, issuedErr := claims.IssuedAt.Int64()
	if expiresErr != nil || issuedErr != nil || !now.Before(time.Unix(expires, 0).Add(idTokenSkew)) || now.Add(idTokenSkew).Before(time.Unix(issued, 0)) {
		return restserver.Identity{}, providerError("ID token is expired or not yet valid")
	}
	if nonce == "" || subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(nonce)) != 1 {
		return restserver.Identity{}, providerError("ID token nonce is wrong")
	}
	if !claims.EmailVerified {
		return restserver.Identity{}, providerError("ID token email is not verified")
	}
	if claims.Subject == "" {
		return restserver.Identity{}, providerError("ID token has no subject")
	}
	return restserver.Identity{Provider: googleProvider, Subject: claims.Subject, Label: claims.Email}, nil
}

// audienceMatches accepts an audience that is this client, or a list that
// holds it; a list of several needs this client as the authorized party.
func (p *SignInProvider) audienceMatches(raw json.RawMessage, authorizedBy string) bool {
	if authorizedBy != "" && authorizedBy != p.ClientID {
		return false
	}
	var single string
	if json.Unmarshal(raw, &single) == nil {
		return single == p.ClientID
	}
	var list []string
	if json.Unmarshal(raw, &list) != nil || !slices.Contains(list, p.ClientID) {
		return false
	}
	return len(list) == 1 || authorizedBy == p.ClientID
}

// signingKey returns Google's key kid. Keys are kept for signingKeysTTL; an
// unknown kid fetches them again, since Google rotates its keys, but at most
// once per signingKeysRetry. The lock is not held during the fetch, so a slow
// key server holds up only the sign-ins that need the new keys.
func (p *SignInProvider) signingKey(ctx context.Context, kid string, now time.Time) (*rsa.PublicKey, error) {
	p.mu.Lock()
	key, known := p.keys[kid]
	if known && now.Sub(p.fetched) < signingKeysTTL {
		p.mu.Unlock()
		return key, nil
	}
	if !p.attempted.IsZero() && now.Sub(p.attempted) < signingKeysRetry {
		p.mu.Unlock()
		if known {
			return key, nil
		}
		return nil, providerError("ID token is signed with an unknown key")
	}
	p.attempted = now
	p.mu.Unlock()
	var set struct {
		Keys []struct {
			Type      string `json:"kty"`
			ID        string `json:"kid"`
			Algorithm string `json:"alg"`
			Modulus   string `json:"n"`
			Exponent  string `json:"e"`
		} `json:"keys"`
	}
	if err := p.call(ctx, http.MethodGet, p.KeysURL, nil, "", &set); err != nil {
		return nil, providerError("signing keys could not be fetched")
	}
	keys := map[string]*rsa.PublicKey{}
	for _, item := range set.Keys {
		if item.Type != "RSA" || item.ID == "" || item.Algorithm != "" && item.Algorithm != "RS256" {
			continue
		}
		modulus, modulusErr := base64.RawURLEncoding.DecodeString(item.Modulus)
		exponent, exponentErr := base64.RawURLEncoding.DecodeString(item.Exponent)
		if modulusErr != nil || exponentErr != nil || len(exponent) == 0 || len(exponent) > 4 {
			continue
		}
		key := &rsa.PublicKey{N: new(big.Int).SetBytes(modulus), E: int(new(big.Int).SetBytes(exponent).Int64())}
		if key.N.BitLen() < minRSAKeyBits || key.E < 3 {
			continue
		}
		keys[item.ID] = key
	}
	p.mu.Lock()
	p.keys, p.fetched = keys, now
	p.mu.Unlock()
	if key, ok := keys[kid]; ok {
		return key, nil
	}
	return nil, providerError("ID token is signed with an unknown key")
}

func decodeSegment(segment string, into any) error {
	data, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	return decoder.Decode(into)
}
