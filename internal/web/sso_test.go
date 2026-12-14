package restweb

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	googleClientID     = "factory-test.apps.googleusercontent.com"
	googleClientSecret = "GOCSPX-google-client-secret"
	githubClientID     = "Iv1.factorytest"
	githubClientSecret = "github-client-secret-value"
	githubAccessToken  = "gho_github-access-token-value"
)

var (
	signingKeysOnce sync.Once
	signingKeys     [3]*rsa.PrivateKey
)

// testSigningKeys are RSA keys for the fake Google: the current key, the key
// it rotates to, and a key it never publishes.
func testSigningKeys(t *testing.T) [3]*rsa.PrivateKey {
	t.Helper()
	signingKeysOnce.Do(func() {
		for i := range signingKeys {
			key, err := rsa.GenerateKey(rand.Reader, 2048)
			if err != nil {
				panic(err)
			}
			signingKeys[i] = key
		}
	})
	return signingKeys
}

// fakeProviders is Google and GitHub as the server talks to them: an
// authorization step the test plays itself, a token endpoint that checks the
// PKCE verifier, Google's published keys and GitHub's user endpoint.
type fakeProviders struct {
	t      *testing.T
	server *httptest.Server
	keys   [3]*rsa.PrivateKey

	mu sync.Mutex
	// kid names the published key; tokens are signed with it unless signWith says otherwise.
	kid         string
	keyFetches  int
	grants      map[string]fakeGrant
	verifierMet int
	// claims changes the ID token's claims before it is signed.
	claims func(map[string]any)
	// signWith, when set, signs the ID token with that key instead of the published one.
	signWith *rsa.PrivateKey
	// googleUser and githubUser are who signs in at the next authorization.
	googleUser string
	githubUser int64
}

type fakeGrant struct {
	provider, challenge, nonce, redirectURI, subject string
	githubID                                         int64
}

func newFakeProviders(t *testing.T) *fakeProviders {
	t.Helper()
	fake := &fakeProviders{t: t, keys: testSigningKeys(t), kid: "key-1", grants: map[string]fakeGrant{}, googleUser: "google-owner", githubUser: 4242}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *fakeProviders) providers() []*SignInProvider {
	google, github := GoogleSignIn(googleClientID, googleClientSecret), GitHubSignIn(githubClientID, githubClientSecret)
	if err := UseSignInTestOrigin(f.server.URL, google, github); err != nil {
		f.t.Fatal(err)
	}
	return []*SignInProvider{google, github}
}

func (f *fakeProviders) publishedKey() *rsa.PrivateKey {
	if f.kid == "key-2" {
		return f.keys[1]
	}
	return f.keys[0]
}

func (f *fakeProviders) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/google/keys":
		f.keyFetches++
		key := f.publishedKey()
		writeJSON(w, http.StatusOK, map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": f.kid, "alg": "RS256", "use": "sig", "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
	case "/google/token", "/github/token":
		provider, clientID, secret := "google", googleClientID, googleClientSecret
		if r.URL.Path == "/github/token" {
			provider, clientID, secret = "github", githubClientID, githubClientSecret
		}
		if r.ParseForm() != nil || r.PostForm.Get("client_id") != clientID || r.PostForm.Get("client_secret") != secret {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
			return
		}
		grant, ok := f.grants[r.PostForm.Get("code")]
		delete(f.grants, r.PostForm.Get("code"))
		verifier := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || grant.provider != provider || r.PostForm.Get("redirect_uri") != grant.redirectURI || base64.RawURLEncoding.EncodeToString(verifier[:]) != grant.challenge {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		f.verifierMet++
		if provider == "github" {
			writeJSON(w, http.StatusOK, map[string]string{"access_token": githubAccessToken + fmt.Sprint(grant.githubID), "token_type": "bearer"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"access_token": "ya29.google-access-token", "id_token": f.idToken(grant), "token_type": "Bearer"})
	case "/github/user":
		id, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "+githubAccessToken)
		if !found {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprintf(w, `{"id":%s,"login":"octo-%s","email":null}`, id, id)
	default:
		http.NotFound(w, r)
	}
}

// idToken signs Google's ID token for grant.
func (f *fakeProviders) idToken(grant fakeGrant) string {
	now := time.Now()
	claims := map[string]any{"iss": f.server.URL + "/google", "aud": googleClientID, "azp": googleClientID, "sub": grant.subject, "email": grant.subject + "@example.com", "email_verified": true, "nonce": grant.nonce, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()}
	if f.claims != nil {
		f.claims(claims)
	}
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": f.kid, "typ": "JWT"})
	payload, _ := json.Marshal(claims)
	signed := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	key := f.publishedKey()
	if f.signWith != nil {
		key = f.signWith
	}
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		f.t.Fatal(err)
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(signature)
}

// authorize plays the person signing in at the provider: it checks the
// authorization address the server built and returns the callback address
// with a new code.
func (f *fakeProviders) authorize(t *testing.T, address string) string {
	t.Helper()
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	provider := strings.TrimSuffix(strings.TrimPrefix(parsed.Path, "/"), "/authorize")
	clientID := googleClientID
	if provider == "github" {
		clientID = githubClientID
	}
	if !strings.HasPrefix(address, f.server.URL+"/") || query.Get("client_id") != clientID || query.Get("response_type") != "code" || query.Get("code_challenge_method") != "S256" || query.Get("code_challenge") == "" || query.Get("state") == "" {
		t.Fatalf("authorization address = %s", address)
	}
	if provider == "google" && (query.Get("nonce") == "" || query.Get("scope") != "openid email") {
		t.Fatalf("Google authorization without a nonce or the openid scope: %s", address)
	}
	if want := "https://factory.example/ui/sign-in/" + provider + "/callback"; query.Get("redirect_uri") != want {
		t.Fatalf("redirect_uri = %q, want %q", query.Get("redirect_uri"), want)
	}
	code := "code-" + randomTestValue(t)
	f.mu.Lock()
	f.grants[code] = fakeGrant{provider: provider, challenge: query.Get("code_challenge"), nonce: query.Get("nonce"), redirectURI: query.Get("redirect_uri"), subject: f.googleUser, githubID: f.githubUser}
	f.mu.Unlock()
	return query.Get("redirect_uri") + "?" + url.Values{"state": {query.Get("state")}, "code": {code}, "scope": {"openid email"}}.Encode()
}

func randomTestValue(t *testing.T) string {
	value, err := randomValue()
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// ssoHandler is twoStepHandler with both fake providers set up and its log kept.
func ssoHandler(t *testing.T) (*Handler, *fakeProviders, *[]string) {
	t.Helper()
	h := twoStepHandler(t)
	fake := newFakeProviders(t)
	h.providers = fake.providers()
	logged := &[]string{}
	var mu sync.Mutex
	h.logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		*logged = append(*logged, fmt.Sprintf(format, args...))
	}
	return h, fake, logged
}

// request sends one request as the browser and keeps the cookies the reply
// sets. A navigation back from the provider is cross-site, so it carries only
// the cookies that are not SameSite=Strict.
func (b *browser) request(h http.Handler, method, target, body string, headers map[string]string, fromProvider bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.RemoteAddr = b.peer + ":40000"
	for name, value := range headers {
		r.Header.Set(name, value)
	}
	for _, cookie := range b.cookies {
		if strings.HasPrefix(r.URL.Path, cookie.Path) && !(fromProvider && cookie.SameSite == http.SameSiteStrictMode) {
			r.AddCookie(cookie)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	for _, cookie := range w.Result().Cookies() {
		if cookie.MaxAge < 0 {
			delete(b.cookies, cookie.Name)
		} else {
			b.cookies[cookie.Name] = cookie
		}
	}
	return w
}

// postJSON sends a same-origin JSON POST, with csrf when the browser is signed in.
func (b *browser) postJSON(h http.Handler, path, csrf string, body any) *httptest.ResponseRecorder {
	data, _ := json.Marshal(body)
	headers := map[string]string{"Origin": "https://factory.example", "Content-Type": "application/json"}
	if csrf != "" {
		headers["X-CSRF-Token"] = csrf
	}
	return b.request(h, http.MethodPost, "https://factory.example"+path, string(data), headers, false)
}

// providerURL reads the provider address from a start reply.
func providerURL(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var reply struct {
		URL string `json:"url"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.URL == "" {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	return reply.URL
}

// returnFrom follows the provider's redirect back to the server and returns where the server sends the browser.
func (b *browser) returnFrom(t *testing.T, h http.Handler, callback string) string {
	t.Helper()
	w := b.request(h, http.MethodGet, callback, "", nil, true)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("callback: %d %s", w.Code, w.Body)
	}
	return w.Header().Get("Location")
}

// providerSignIn signs the browser in through provider and returns where it lands.
func (b *browser) providerSignIn(t *testing.T, h http.Handler, fake *fakeProviders, provider string) string {
	t.Helper()
	start := b.postJSON(h, "/ui/sign-in/"+provider+"/start", "", map[string]string{"purpose": "sign-in"})
	return b.returnFrom(t, h, fake.authorize(t, providerURL(t, start)))
}

// linkProvider links provider to the signed-in account and returns where the browser lands.
func (b *browser) linkProvider(t *testing.T, h http.Handler, fake *fakeProviders, csrf, provider, password string) string {
	t.Helper()
	start := b.postJSON(h, accountLinkPath, csrf, map[string]string{"provider": provider, "password": password})
	return b.returnFrom(t, h, fake.authorize(t, providerURL(t, start)))
}

// signedInAs reads the browser's session and returns its role, or "" when it is signed out.
func (b *browser) signedInAs(h http.Handler) (string, string) {
	w := b.request(h, http.MethodGet, "https://factory.example/ui/session", "", nil, false)
	var reply map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	if reply["authenticated"] != true {
		return "", ""
	}
	return stringField(reply, "role"), stringField(reply, "csrf")
}

// passwordSession signs the browser in with a password and returns the CSRF token.
func (b *browser) passwordSession(t *testing.T, h http.Handler, username, password string) string {
	t.Helper()
	w := b.password(h, username, password)
	session, ok := b.session(w)
	if !ok {
		t.Fatalf("password sign-in: %d %s", w.Code, w.Body)
	}
	return session.csrf
}

func TestLinkedGoogleAndGitHubSignInWithoutAPassword(t *testing.T) {
	h, fake, logged := ssoHandler(t)
	owner := newBrowser("192.0.2.1")
	csrf := owner.passwordSession(t, h, "owner", teammateOperatorPassword)
	if landed := owner.linkProvider(t, h, fake, csrf, "google", teammateOperatorPassword); landed != "/ui/#account=linked" {
		t.Fatalf("link Google landed on %q", landed)
	}
	if landed := owner.linkProvider(t, h, fake, csrf, "github", teammateOperatorPassword); landed != "/ui/#account=linked" {
		t.Fatalf("link GitHub landed on %q", landed)
	}
	state := owner.request(h, http.MethodGet, "https://factory.example"+accountSignInPath, "", nil, false)
	if !strings.Contains(state.Body.String(), `"label":"google-owner@example.com","linked_at"`) || !strings.Contains(state.Body.String(), `"label":"octo-4242","linked_at"`) || !strings.Contains(state.Body.String(), `"password":true`) {
		t.Fatalf("account sign-in state: %s", state.Body)
	}
	if role, _ := owner.signedInAs(h); role != "operator" {
		t.Fatal("linking signed the browser out")
	}

	for _, provider := range []string{"google", "github"} {
		fresh := newBrowser("192.0.2.2")
		if landed := fresh.providerSignIn(t, h, fake, provider); landed != "/ui/" {
			t.Fatalf("%s sign-in landed on %q", provider, landed)
		}
		session := fresh.cookies[cookieName]
		if session == nil || session.SameSite != http.SameSiteStrictMode || !session.HttpOnly || !session.Secure {
			t.Fatalf("%s sign-in session cookie = %+v", provider, session)
		}
		if role, _ := fresh.signedInAs(h); role != "operator" {
			t.Fatalf("%s sign-in did not sign in the linked account", provider)
		}
		if fresh.cookies[knownDeviceCookieName] == nil {
			t.Fatalf("%s sign-in did not remember the device as a password sign-in does", provider)
		}
		if fresh.cookies[signInFlowCookieName] != nil {
			t.Fatalf("%s sign-in kept the flow cookie", provider)
		}
	}
	if fake.verifierMet != 4 {
		t.Fatalf("the token endpoint saw a matching PKCE verifier %d times, want 4", fake.verifierMet)
	}
	assertLogFree(t, *logged)
}

// assertLogFree fails when the log holds a client secret, a token or a code.
func assertLogFree(t *testing.T, logged []string) {
	t.Helper()
	log := strings.Join(logged, "\n")
	for _, secret := range []string{googleClientSecret, githubClientSecret, githubAccessToken, "ya29.", "eyJ", "code-", teammateOperatorPassword, "owner", "dana"} {
		if strings.Contains(log, secret) {
			t.Fatalf("the log holds %q:\n%s", secret, log)
		}
	}
}

func TestTheFlowCookieIsLaxHttpOnlyAndScopedToTheCallback(t *testing.T) {
	h, _, _ := ssoHandler(t)
	b := newBrowser("192.0.2.1")
	providerURL(t, b.postJSON(h, "/ui/sign-in/google/start", "", map[string]string{"purpose": "sign-in"}))
	flow := b.cookies[signInFlowCookieName]
	if flow == nil || flow.SameSite != http.SameSiteLaxMode || !flow.HttpOnly || !flow.Secure || flow.Path != "/ui/sign-in/" || flow.MaxAge != 600 {
		t.Fatalf("flow cookie = %+v", flow)
	}
	if w := b.request(h, http.MethodPost, "https://factory.example/ui/sign-in/google/start", `{"purpose":"sign-in"}`, map[string]string{"Origin": "https://evil.example", "Content-Type": "application/json"}, false); w.Code != http.StatusForbidden {
		t.Fatalf("a cross-site start: %d", w.Code)
	}
	for _, body := range []string{`{"purpose":"link"}`, `{"purpose":"sign-in","token":"x"}`, `{"purpose":"sign-in","extra":1}`, `{}`} {
		if w := b.request(h, http.MethodPost, "https://factory.example/ui/sign-in/google/start", body, map[string]string{"Origin": "https://factory.example", "Content-Type": "application/json"}, false); w.Code != http.StatusBadRequest {
			t.Fatalf("start %s: %d", body, w.Code)
		}
	}
	if w := b.postJSON(h, "/ui/sign-in/gitlab/start", "", map[string]string{"purpose": "sign-in"}); w.Code != http.StatusNotFound {
		t.Fatalf("an unknown provider: %d", w.Code)
	}
}

func TestAnUnlinkedIdentityGetsTheSameAnswerAsNoAccount(t *testing.T) {
	h, fake, _ := ssoHandler(t)
	b := newBrowser("192.0.2.1")
	fake.googleUser = "nobody-linked-this"
	if landed := b.providerSignIn(t, h, fake, "google"); landed != "/ui/#sign-in=unlinked" {
		t.Fatalf("unlinked Google landed on %q", landed)
	}
	if landed := b.providerSignIn(t, h, fake, "github"); landed != "/ui/#sign-in=unlinked" {
		t.Fatalf("unlinked GitHub landed on %q", landed)
	}
	if b.cookies[cookieName] != nil {
		t.Fatal("an unlinked identity got a session")
	}
}

func TestGoogleIDTokenIsChecked(t *testing.T) {
	claims := func(change func(map[string]any)) func(*fakeProviders) {
		return func(f *fakeProviders) { f.claims = change }
	}
	for name, spoil := range map[string]func(*fakeProviders){
		"wrong audience":       claims(func(c map[string]any) { c["aud"] = "someone-else.apps.googleusercontent.com" }),
		"wrong azp":            claims(func(c map[string]any) { c["azp"] = "someone-else" }),
		"wrong issuer":         claims(func(c map[string]any) { c["iss"] = "https://accounts.example.com" }),
		"wrong nonce":          claims(func(c map[string]any) { c["nonce"] = "another-sign-in" }),
		"no nonce":             claims(func(c map[string]any) { delete(c, "nonce") }),
		"expired":              claims(func(c map[string]any) { c["exp"] = time.Now().Add(-2 * time.Minute).Unix() }),
		"issued in the future": claims(func(c map[string]any) { c["iat"] = time.Now().Add(5 * time.Minute).Unix() }),
		"email not verified":   claims(func(c map[string]any) { c["email_verified"] = false }),
		"bad signature":        func(f *fakeProviders) { f.signWith = f.keys[2] },
	} {
		t.Run(name, func(t *testing.T) {
			h, fake, logged := ssoHandler(t)
			owner := newBrowser("192.0.2.1")
			csrf := owner.passwordSession(t, h, "owner", teammateOperatorPassword)
			owner.linkProvider(t, h, fake, csrf, "google", teammateOperatorPassword)
			spoil(fake)
			b := newBrowser("192.0.2.2")
			if landed := b.providerSignIn(t, h, fake, "google"); landed != "/ui/#sign-in=failed" {
				t.Fatalf("landed on %q", landed)
			}
			if b.cookies[cookieName] != nil {
				t.Fatal("a bad ID token signed in")
			}
			if log := strings.Join(*logged, "\n"); !strings.Contains(log, "google sign-in failed: ID token") {
				t.Fatalf("the failure was not logged: %s", log)
			}
			assertLogFree(t, *logged)
		})
	}
}

func TestAnUnknownSigningKeyFetchesGooglesKeysAgain(t *testing.T) {
	h, fake, _ := ssoHandler(t)
	owner := newBrowser("192.0.2.1")
	csrf := owner.passwordSession(t, h, "owner", teammateOperatorPassword)
	owner.linkProvider(t, h, fake, csrf, "google", teammateOperatorPassword)
	newBrowser("192.0.2.2").providerSignIn(t, h, fake, "google")
	if fake.keyFetches != 1 {
		t.Fatalf("keys fetched %d times for two sign-ins with one key, want 1", fake.keyFetches)
	}
	fake.mu.Lock()
	fake.kid = "key-2"
	fake.mu.Unlock()
	b := newBrowser("192.0.2.3")
	if landed := b.providerSignIn(t, h, fake, "google"); landed != "/ui/" {
		t.Fatalf("a sign-in with Google's new key landed on %q", landed)
	}
	if fake.keyFetches != 2 {
		t.Fatalf("keys fetched %d times after a rotation, want 2", fake.keyFetches)
	}
}

func TestTheFlowWorksOnceForItsBrowserWithinTenMinutes(t *testing.T) {
	h, fake, _ := ssoHandler(t)
	owner := newBrowser("192.0.2.1")
	csrf := owner.passwordSession(t, h, "owner", teammateOperatorPassword)
	owner.linkProvider(t, h, fake, csrf, "github", teammateOperatorPassword)

	// Replaying the same callback, cookie included, fails: the flow was used.
	b := newBrowser("192.0.2.2")
	callback := fake.authorize(t, providerURL(t, b.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "sign-in"})))
	flow := b.cookies[signInFlowCookieName]
	if landed := b.returnFrom(t, h, callback); landed != "/ui/" {
		t.Fatalf("first use landed on %q", landed)
	}
	replay := newBrowser("192.0.2.3")
	replay.cookies[signInFlowCookieName] = flow
	if landed := replay.returnFrom(t, h, callback); landed != "/ui/#sign-in=failed" || replay.cookies[cookieName] != nil {
		t.Fatalf("a replayed flow landed on %q", landed)
	}

	// Another browser's callback, without this browser's cookie, fails: the code is bound to the flow cookie.
	victim := newBrowser("192.0.2.4")
	attacker := newBrowser("192.0.2.5")
	stolen := fake.authorize(t, providerURL(t, attacker.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "sign-in"})))
	if landed := victim.returnFrom(t, h, stolen); landed != "/ui/#sign-in=failed" || victim.cookies[cookieName] != nil {
		t.Fatalf("a callback without the flow cookie landed on %q", landed)
	}

	// A different state for the right cookie fails.
	wrong := newBrowser("192.0.2.6")
	callback = fake.authorize(t, providerURL(t, wrong.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "sign-in"})))
	forged := strings.Replace(callback, "state=", "state=x", 1)
	if landed := wrong.returnFrom(t, h, forged); landed != "/ui/#sign-in=failed" {
		t.Fatalf("a wrong state landed on %q", landed)
	}

	// A flow older than ten minutes fails.
	late := newBrowser("192.0.2.7")
	callback = fake.authorize(t, providerURL(t, late.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "sign-in"})))
	h.now = func() time.Time { return time.Now().Add(11 * time.Minute) }
	if landed := late.returnFrom(t, h, callback); landed != "/ui/#sign-in=failed" || late.cookies[cookieName] != nil {
		t.Fatalf("an expired flow landed on %q", landed)
	}

	// The provider's error reply fails too.
	h.now = time.Now
	cancelled := newBrowser("192.0.2.8")
	providerURL(t, cancelled.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "sign-in"}))
	if landed := cancelled.returnFrom(t, h, "https://factory.example/ui/sign-in/github/callback?error=access_denied"); landed != "/ui/#sign-in=failed" {
		t.Fatalf("a refused authorization landed on %q", landed)
	}
}

func TestProviderFailuresCountTowardTheSignInLimit(t *testing.T) {
	h, _, _ := ssoHandler(t)
	b := newBrowser("192.0.2.1")
	for range clientFailureLimit {
		b.returnFrom(t, h, "https://factory.example/ui/sign-in/google/callback?state=x&code=y")
	}
	if w := b.postJSON(h, "/ui/sign-in/google/start", "", map[string]string{"purpose": "sign-in"}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a start after five failed callbacks: %d %s", w.Code, w.Body)
	}
	if w := b.password(h, "owner", teammateOperatorPassword); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a password sign-in after five failed callbacks: %d", w.Code)
	}
	// Starts alone are limited too, so a client cannot fill the flow table.
	other := newBrowser("192.0.2.2")
	for range signInStartLimit {
		providerURL(t, other.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "sign-in"}))
	}
	if w := other.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "sign-in"}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("start past the limit: %d", w.Code)
	}
}

func TestTwoStepStillAsksForTheCodeAfterAProvider(t *testing.T) {
	h, fake, _ := ssoHandler(t)
	owner := newBrowser("192.0.2.1")
	csrf := owner.passwordSession(t, h, "owner", teammateOperatorPassword)
	owner.linkProvider(t, h, fake, csrf, "google", teammateOperatorPassword)
	setup := turnOnTwoStep(t, h, webSession{cookie: owner.cookies[cookieName], csrf: csrf}, teammateOperatorPassword)

	b := newBrowser("192.0.2.2")
	if landed := b.providerSignIn(t, h, fake, "google"); landed != "/ui/#sign-in=code" {
		t.Fatalf("a two-step account landed on %q", landed)
	}
	if b.cookies[cookieName] != nil {
		t.Fatal("the provider alone started a session for a two-step account")
	}
	if role, _ := b.signedInAs(h); role != "" {
		t.Fatal("the provider alone signed in a two-step account")
	}
	done := b.code(h, authenticatorCode(t, setup.secret, setup.step+1))
	if _, ok := b.session(done); !ok {
		t.Fatalf("the code after the provider did not sign in: %d %s", done.Code, done.Body)
	}
}

func TestLinkingNeedsThePasswordAndAnIdentityLinksOnce(t *testing.T) {
	h, fake, _ := ssoHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	starting := addTeammate(t, h, operator, "dana")
	dana := newBrowser("192.0.2.3")
	danaSession, _, _ := signInAs(t, h, "dana", starting)
	if w := danaSession.send(t, h, http.MethodPost, changePasswordPath, `{"current_password":"`+starting+`","new_password":"`+teammateNewPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("change password: %d %s", w.Code, w.Body)
	}
	danaCSRF := dana.passwordSession(t, h, "dana", teammateNewPassword)

	if w := dana.postJSON(h, accountLinkPath, danaCSRF, map[string]string{"provider": "google", "password": "not the right password"}); w.Code != http.StatusForbidden || errorCode(t, w) != "wrong_password" || dana.cookies[signInFlowCookieName] != nil {
		t.Fatalf("link with a wrong password: %d %s", w.Code, w.Body)
	}
	if w := dana.postJSON(h, accountLinkPath, "", map[string]string{"provider": "google", "password": teammateNewPassword}); w.Code != http.StatusForbidden {
		t.Fatalf("link without the CSRF token: %d", w.Code)
	}

	// The owner links a Google account; Dana cannot link the same one.
	owner := newBrowser("192.0.2.1")
	ownerCSRF := owner.passwordSession(t, h, "owner", teammateOperatorPassword)
	owner.linkProvider(t, h, fake, ownerCSRF, "google", teammateOperatorPassword)
	if landed := dana.linkProvider(t, h, fake, danaCSRF, "google", teammateNewPassword); landed != "/ui/#account=taken" {
		t.Fatalf("a second link of one identity landed on %q", landed)
	}
	fake.googleUser = "google-dana"
	if landed := dana.linkProvider(t, h, fake, danaCSRF, "google", teammateNewPassword); landed != "/ui/#account=linked" {
		t.Fatalf("Dana's own link landed on %q", landed)
	}
	fake.googleUser = "google-dana-second"
	if landed := dana.linkProvider(t, h, fake, danaCSRF, "google", teammateNewPassword); landed != "/ui/#account=exists" {
		t.Fatalf("a second Google account landed on %q", landed)
	}
	list := operator.send(t, h, http.MethodGet, teammatesPath, "")
	if !strings.Contains(list.Body.String(), `"sign_in_providers":["google"]`) || strings.Contains(list.Body.String(), "google-dana") {
		t.Fatalf("the teammate list must show the provider only: %s", list.Body)
	}

	// A link whose session signed out before the provider sent the browser back fails.
	fake.googleUser = "google-dana-third"
	callback := fake.authorize(t, providerURL(t, owner.postJSON(h, accountLinkPath, ownerCSRF, map[string]string{"provider": "github", "password": teammateOperatorPassword})))
	owner.request(h, http.MethodPost, "https://factory.example/ui/logout", "", map[string]string{"Origin": "https://factory.example", "X-CSRF-Token": ownerCSRF}, false)
	if landed := owner.returnFrom(t, h, callback); landed != "/ui/#account=failed" {
		t.Fatalf("a link after sign-out landed on %q", landed)
	}
}

func TestUnlinkNeedsThePassword(t *testing.T) {
	h, fake, _ := ssoHandler(t)
	owner := newBrowser("192.0.2.1")
	csrf := owner.passwordSession(t, h, "owner", teammateOperatorPassword)
	owner.linkProvider(t, h, fake, csrf, "github", teammateOperatorPassword)
	if w := owner.postJSON(h, accountUnlinkPath, csrf, map[string]string{"provider": "github", "password": "not the right password"}); w.Code != http.StatusForbidden || errorCode(t, w) != "wrong_password" {
		t.Fatalf("unlink with a wrong password: %d %s", w.Code, w.Body)
	}
	if w := owner.postJSON(h, accountUnlinkPath, csrf, map[string]string{"provider": "github", "password": teammateOperatorPassword}); w.Code != http.StatusOK {
		t.Fatalf("unlink: %d %s", w.Code, w.Body)
	}
	if landed := newBrowser("192.0.2.2").providerSignIn(t, h, fake, "github"); landed != "/ui/#sign-in=unlinked" {
		t.Fatalf("an unlinked GitHub account landed on %q", landed)
	}
}

func TestAnInviteAcceptedThroughAProviderCreatesALinkedAccount(t *testing.T) {
	h, fake, logged := ssoHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	token, _ := createInviteAs(t, h, operator, `{"name":"Dana Lee"}`)
	if check := redeem(t, h, "/ui/api/v1/invites/check", "192.0.2.9:4000", map[string]string{"token": token}); !strings.Contains(check.Body.String(), `"sign_in_providers":["google","github"]`) {
		t.Fatalf("the invite page is not told which providers it can offer: %s", check.Body)
	}
	invitee := newBrowser("192.0.2.9")
	if w := invitee.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "invite", "token": token, "username": "owner"}); w.Code != http.StatusConflict || errorCode(t, w) != "username_taken" {
		t.Fatalf("a taken username at start: %d %s", w.Code, w.Body)
	}
	if w := invitee.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "invite", "token": "not-an-invite", "username": "dana"}); w.Code != http.StatusNotFound || errorCode(t, w) != "invite_invalid" {
		t.Fatalf("a wrong invite at start: %d %s", w.Code, w.Body)
	}
	fake.githubUser = 777
	start := invitee.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "invite", "token": token, "username": "dana"})
	if landed := invitee.returnFrom(t, h, fake.authorize(t, providerURL(t, start))); landed != "/ui/" {
		t.Fatalf("the invite landed on %q", landed)
	}
	if role, _ := invitee.signedInAs(h); role != "submitter" {
		t.Fatal("the invite did not sign the new teammate in")
	}
	state := invitee.request(h, http.MethodGet, "https://factory.example"+accountSignInPath, "", nil, false)
	if !strings.Contains(state.Body.String(), `"password":false`) || !strings.Contains(state.Body.String(), `"label":"octo-777"`) {
		t.Fatalf("the new account's sign-in state: %s", state.Body)
	}
	if w := newBrowser("192.0.2.10").password(h, "dana", ""); w.Code == http.StatusOK {
		t.Fatal("the account created through a provider has a usable password")
	}
	if landed := newBrowser("192.0.2.11").providerSignIn(t, h, fake, "github"); landed != "/ui/" {
		t.Fatalf("the new teammate's next sign-in landed on %q", landed)
	}
	// The invite is used up.
	again := newBrowser("192.0.2.12")
	if w := again.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "invite", "token": token, "username": "dana2"}); w.Code != http.StatusNotFound {
		t.Fatalf("a used invite started again: %d %s", w.Code, w.Body)
	}
	assertLogFree(t, *logged)
}

func TestAnInviteWithATakenIdentityKeepsTheInvite(t *testing.T) {
	h, fake, _ := ssoHandler(t)
	owner := newBrowser("192.0.2.1")
	csrf := owner.passwordSession(t, h, "owner", teammateOperatorPassword)
	owner.linkProvider(t, h, fake, csrf, "github", teammateOperatorPassword)
	token, _ := createInviteAs(t, h, webSession{cookie: owner.cookies[cookieName], csrf: csrf}, `{}`)
	invitee := newBrowser("192.0.2.9")
	start := invitee.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "invite", "token": token, "username": "dana"})
	if landed := invitee.returnFrom(t, h, fake.authorize(t, providerURL(t, start))); landed != "/ui/invite#"+token+"&sign-in=taken" {
		t.Fatalf("a taken identity landed on %q", landed)
	}
	if invitee.cookies[cookieName] != nil {
		t.Fatal("a refused invite signed in")
	}
	if w := accept(t, h, token, "dana", inviteePassword); w.Code != http.StatusOK {
		t.Fatalf("the invite did not stay usable: %d %s", w.Code, w.Body)
	}
}

func TestRemovedTeammatesCannotSignInThroughAProvider(t *testing.T) {
	h, fake, _ := ssoHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	token, _ := createInviteAs(t, h, operator, `{}`)
	invitee := newBrowser("192.0.2.9")
	start := invitee.postJSON(h, "/ui/sign-in/google/start", "", map[string]string{"purpose": "invite", "token": token, "username": "dana"})
	fake.googleUser = "google-dana"
	invitee.returnFrom(t, h, fake.authorize(t, providerURL(t, start)))
	if w := operator.send(t, h, http.MethodPost, teammateRemovePath, `{"username":"dana"}`); w.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if role, _ := invitee.signedInAs(h); role != "" {
		t.Fatal("the removed teammate's session survived")
	}
	if landed := newBrowser("192.0.2.10").providerSignIn(t, h, fake, "google"); landed != "/ui/#sign-in=unlinked" {
		t.Fatalf("a removed teammate landed on %q", landed)
	}
}

func TestTheSignInPageListsOnlyConfiguredProviders(t *testing.T) {
	h, _, _ := ssoHandler(t)
	b := newBrowser("192.0.2.1")
	w := b.request(h, http.MethodGet, "https://factory.example/ui/session", "", nil, false)
	if !strings.Contains(w.Body.String(), `"sign_in_providers":["google","github"]`) {
		t.Fatalf("session: %s", w.Body)
	}
	// A signed-in page keeps the list, so the sign-in page offers them again after sign-out.
	signedIn := newBrowser("192.0.2.2")
	signedIn.passwordSession(t, h, "owner", teammateOperatorPassword)
	if w := signedIn.request(h, http.MethodGet, "https://factory.example/ui/session", "", nil, false); !strings.Contains(w.Body.String(), `"authenticated":true`) || !strings.Contains(w.Body.String(), `"sign_in_providers":["google","github"]`) {
		t.Fatalf("signed-in session: %s", w.Body)
	}
	h.providers = h.providers[1:]
	w = b.request(h, http.MethodGet, "https://factory.example/ui/session", "", nil, false)
	if !strings.Contains(w.Body.String(), `"sign_in_providers":["github"]`) {
		t.Fatalf("session with GitHub only: %s", w.Body)
	}
	if w := b.postJSON(h, "/ui/sign-in/google/start", "", map[string]string{"purpose": "sign-in"}); w.Code != http.StatusNotFound {
		t.Fatalf("an unconfigured provider started: %d", w.Code)
	}
	h.providers = nil
	w = b.request(h, http.MethodGet, "https://factory.example/ui/session", "", nil, false)
	if !strings.Contains(w.Body.String(), `"sign_in_providers":[]`) {
		t.Fatalf("session without providers: %s", w.Body)
	}
}

func TestSignInTestOriginMustBeLoopback(t *testing.T) {
	for _, origin := range []string{"https://127.0.0.1:9000", "http://accounts.example.com", "http://127.0.0.1:9000/path", "http://user@127.0.0.1:9000", "http://10.0.0.1:9000"} {
		if err := UseSignInTestOrigin(origin, GoogleSignIn("x", "y")); err == nil {
			t.Errorf("%s was accepted", origin)
		}
	}
	for _, origin := range []string{"http://127.0.0.1:9000", "http://localhost:9000", "http://[::1]:9000"} {
		if err := UseSignInTestOrigin(origin, GoogleSignIn("x", "y")); err != nil {
			t.Errorf("%s was refused: %v", origin, err)
		}
	}
}
