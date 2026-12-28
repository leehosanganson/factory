package restweb

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

const policyPath = "/ui/api/v1/teammates/sign-in"

func savePolicy(h *Handler, join, group string) error {
	p, err := h.accounts.SignInPolicy()
	if err != nil {
		return err
	}
	_, err = h.accounts.SetSignInPolicy(join, group, p.Revision)
	return err
}

func policyBody(t *testing.T, h *Handler, owner webSession, group string) string {
	t.Helper()
	var p struct{ Revision string }
	if json.Unmarshal(owner.send(t, h, "GET", policyPath, "").Body.Bytes(), &p) != nil || p.Revision == "" {
		t.Fatal("missing policy revision")
	}
	return `{"join":"everyone","group":"` + group + `","revision":"` + p.Revision + `"}`
}

func TestPreviousIssuerUnlink(t *testing.T) {
	h, _, owner := teamHandler(t)
	a, _ := h.accounts.Authenticate("owner", teammateOperatorPassword)
	if err := h.accounts.LinkIdentity("owner", a.Credential(), restserver.Identity{Provider: "oidc", Issuer: "https://previous.example", Subject: "1"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(owner.send(t, h, "GET", accountSignInPath, "").Body.String(), `"inactive":true`) {
		t.Fatal("old identity appears current")
	}
	if w := owner.send(t, h, "POST", accountUnlinkPath, `{"provider":"oidc","password":"`+teammateOperatorPassword+`"}`); w.Code >= 300 || len(h.accounts.LinkedIdentities("owner")) != 0 {
		t.Fatal("cannot unlink old identity")
	}
}

func teamHandler(t *testing.T) (*Handler, *fakeProviders, webSession) {
	t.Helper()
	h, f, _ := ssoHandler(t)
	file := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(file, []byte(googleClientSecret), 0600); err != nil {
		t.Fatal(err)
	}
	config := restserver.OIDCConfig{Name: "Team", Issuer: f.server.URL + "/google", SignInProviderConfig: restserver.SignInProviderConfig{ClientID: googleClientID, ClientSecretFile: file}}
	h = NewWithSetup(h.api, "admin", h.accounts, nil, TeamSignIn(config, t.TempDir()))
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	return h, f, owner
}

func TestOIDCSessionServiceChange(t *testing.T) {
	h, f, _ := teamHandler(t)
	store := sqliteSessionDatabase(t).open()
	config := h.providers[0].team.config
	restart := func(c restserver.OIDCConfig) {
		h = NewWithSetup(h.api, "admin", h.accounts, nil, TeamSignIn(c, t.TempDir()))
		if err := h.KeepSessions(store); err != nil {
			t.Fatal(err)
		}
	}
	restart(config)
	if err := savePolicy(h, "everyone", ""); err != nil {
		t.Fatal(err)
	}
	owner := newBrowser("192.0.2.4")
	owner.passwordSession(t, h, "owner", teammateOperatorPassword)
	for _, field := range []string{"issuer", "client"} {
		b := newBrowser("192.0.2.5")
		if b.providerSignIn(t, h, f, "oidc") != "/ui/" {
			t.Fatal("sign in")
		}
		changed := config
		changed.Name = "Renamed"
		restart(changed)
		if role, _ := b.signedInAs(h); role == "" {
			t.Fatal("rename ended session")
		}
		if field == "issuer" {
			changed.Issuer += "/other"
		} else {
			changed.ClientID += "-other"
		}
		restart(changed)
		if p, err := h.accounts.SignInPolicy(); err != nil || p.Join != "invited" {
			t.Errorf("join stayed open after %s change", field)
		}
		if role, _ := b.signedInAs(h); role != "" {
			t.Errorf("session survived %s change", field)
		}
		if role, _ := owner.signedInAs(h); role == "" {
			t.Fatal("password session ended")
		}
		restart(config)
	}
}

func TestOIDCSettingsAndRecovery(t *testing.T) {
	h, f, owner := teamHandler(t)
	session := newBrowser("192.0.2.3").request(h, "GET", "https://factory.example/ui/session", "", nil, false).Body.String()
	if !strings.Contains(session, `"sign_in_names":{"oidc":"Team"}`) || !strings.Contains(session, `"sign_in_providers":["oidc"]`) {
		t.Fatal("missing service")
	}
	f.discoveryStatus = 503
	check := func(method, path, state string) {
		t.Helper()
		w := owner.send(t, h, method, path, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"`+state+`"`) || strings.Contains(w.Body.String(), googleClientSecret) || strings.Contains(w.Body.String(), "client_secret") {
			t.Fatalf("expected %s, status %d", state, w.Code)
		}
	}
	check("GET", policyPath, "unreachable")
	newBrowser("192.0.2.6").passwordSession(t, h, "owner", teammateOperatorPassword)
	f.discoveryStatus = 0
	f.discoveryIssuer = "https://wrong.example"
	check("POST", policyPath+"/test", "invalid")
	f.discoveryIssuer = ""
	check("POST", policyPath+"/test", "ok")
	if f.keyFetches == 0 {
		t.Fatal("keys not checked")
	}
	for _, body := range []string{`{"join":"everyone","issuer":"https://other.example"}`, `{"join":"admins","group":""}`} {
		if owner.send(t, h, "PUT", policyPath, body).Code != 400 {
			t.Fatal("accepted invalid policy")
		}
	}
	stale := policyBody(t, h, owner, "")
	if w := owner.send(t, h, "PUT", policyPath, policyBody(t, h, owner, "staff")); w.Code != 200 || !strings.Contains(w.Body.String(), `"group":"staff"`) {
		t.Fatal("policy not saved")
	}
	if w := owner.send(t, h, "PUT", policyPath, stale); w.Code != 409 || !strings.Contains(w.Body.String(), "policy_changed") {
		t.Fatal("stale update accepted")
	}
	if p, err := h.accounts.SignInPolicy(); err != nil || p.Group != "staff" {
		t.Fatal("lost first update")
	}
}

type oidcTransport func(*http.Request) (*http.Response, error)

func (f oidcTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOIDCSigningKeys(t *testing.T) {
	h, _, _ := teamHandler(t)
	s := h.providers[0].team
	for _, tc := range []struct {
		change func(string) string
		want   string
	}{
		{func(string) string { return `{"keys":[{"kty":"RSA"}]}` }, "invalid"},
		{func(body string) string { return strings.Replace(body, `"use":"sig"`, `"use":"enc"`, 1) }, "invalid"},
		{func(body string) string { return strings.Replace(body, `"alg":"RS256"`, `"alg":"HS256"`, 1) }, "invalid"},
		{func(body string) string { return strings.Replace(body, "[", `[{"kty":"unknown"},`, 1) }, "ok"},
	} {
		s.client.Transport = oidcTransport(func(r *http.Request) (*http.Response, error) {
			resp, err := teamTransport{}.RoundTrip(r)
			if err == nil && strings.HasSuffix(r.URL.Path, "/keys") {
				body, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				if err != nil {
					return nil, err
				}
				resp.Body = io.NopCloser(strings.NewReader(tc.change(string(body))))
			}
			return resp, err
		})
		if _, state, _ := s.discover(t.Context(), true); state != tc.want {
			t.Errorf("got %s, want %s", state, tc.want)
		}
	}
}

func TestOIDCDiscoveryPanic(t *testing.T) {
	h, _, _ := teamHandler(t)
	service := h.providers[0].team
	service.client.Transport = oidcTransport(func(*http.Request) (*http.Response, error) { panic("test discovery failure") })
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	provider, state, checked := service.discover(ctx, false)
	if provider != nil || state != "invalid" || checked.IsZero() {
		t.Fatal("discovery did not finish as invalid")
	}
	if _, state, again := service.discover(ctx, false); state != "invalid" || !again.Equal(checked) {
		t.Fatal("failure was not shared")
	}
}

func TestOIDCDiscoveryCancellation(t *testing.T) {
	h, _, _ := teamHandler(t)
	s := h.providers[0].team
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	s.client.Transport = oidcTransport(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, ".well-known") && calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return teamTransport{}.RoundTrip(r)
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan string, 2)
	wait := func() { _, state, _ := s.discover(ctx, true); done <- state }
	go wait()
	<-started
	go wait()
	cancel()
	for range 2 {
		select {
		case state := <-done:
			if state != "unreachable" {
				t.Errorf("cancelled: %s", state)
			}
		case <-time.After(time.Second):
			close(release)
			t.Fatal("cancelled caller blocked by discovery")
		}
	}
	close(release)
	if _, state, _ := s.discover(t.Context(), false); state != "ok" || calls.Load() != 1 {
		t.Fatalf("after cancellation: %s, fetches %d", state, calls.Load())
	}
}

func TestOIDCLinkReleasesPasswordSlot(t *testing.T) {
	h, _, owner := teamHandler(t)
	h.loginSlots = make(chan struct{}, 1)
	h.providers[0].team.client.Transport = oidcTransport(func(r *http.Request) (*http.Response, error) {
		if len(h.loginSlots) != 0 {
			t.Error("password slot still in use during discovery")
		}
		return teamTransport{}.RoundTrip(r)
	})
	w := owner.send(t, h, "POST", accountLinkPath, `{"provider":"oidc","password":"`+teammateOperatorPassword+`"}`)
	if w.Code != 200 {
		t.Fatalf("link status %d", w.Code)
	}
}

func TestOIDCServiceUnavailable(t *testing.T) {
	h, f, owner := teamHandler(t)
	c := h.providers[0].team.config
	if err := os.Remove(c.ClientSecretFile); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(owner.send(t, h, "GET", policyPath, "").Body.String(), `"state":"invalid"`) {
		t.Fatal("missing secret reported healthy")
	}
	newBrowser("192.0.2.7").passwordSession(t, h, "owner", teammateOperatorPassword)
	if err := os.WriteFile(c.ClientSecretFile, []byte(googleClientSecret), 0600); err != nil {
		t.Fatal(err)
	}
	for _, issuer := range []string{"http://team.example", "https://foo@example.invalid", f.server.URL + "/google?query=1"} {
		c.Issuer = issuer
		h.providers = []*SignInProvider{TeamSignIn(c, t.TempDir())}
		if !strings.Contains(owner.send(t, h, "GET", policyPath, "").Body.String(), `"state":"invalid"`) {
			t.Fatal("invalid issuer reported healthy")
		}
	}
	h.providers = nil
	if !strings.Contains(owner.send(t, h, "GET", policyPath, "").Body.String(), `"state":"off"`) {
		t.Fatal("missing provider not off")
	}
}

func TestOIDCMultipleAudiences(t *testing.T) {
	h, f, _ := teamHandler(t)
	if err := savePolicy(h, "everyone", ""); err != nil {
		t.Fatal(err)
	}
	for _, azp := range []string{"", "other", googleClientID} {
		f.claims = func(c map[string]any) {
			c["aud"] = []string{googleClientID, "other"}
			if azp == "" {
				delete(c, "azp")
			} else {
				c["azp"] = azp
			}
		}
		want := "/ui/#sign-in=failed"
		if azp == googleClientID {
			want = "/ui/"
		}
		if got := newBrowser("192.0.2.5").providerSignIn(t, h, f, "oidc"); got != want {
			t.Errorf("azp %q: got %s", azp, got)
		}
	}
}

func TestOIDCExactClaimNames(t *testing.T) {
	for _, field := range []string{"iss", "sub", "aud", "exp", "iat", "nbf", "nonce", "email", "name", "groups", "azp"} {
		t.Run(field, func(t *testing.T) {
			h, f, _ := teamHandler(t)
			if err := savePolicy(h, "everyone", "staff"); err != nil {
				t.Fatal(err)
			}
			f.claims = func(c map[string]any) {
				c["name"], c["groups"] = "Dana", []string{"staff"}
				c["nbf"] = time.Now().Add(-time.Minute).Unix()
				c["aud"] = []string{googleClientID, "other"}
				c[strings.ToUpper(field)] = c[field]
				delete(c, field)
			}
			if newBrowser("192.0.2.5").providerSignIn(t, h, f, "oidc") == "/ui/" {
				t.Fatal("accepted noncanonical claim")
			}
		})
	}
}

func TestOIDCChecks(t *testing.T) {
	h, f, owner := teamHandler(t)
	if owner.send(t, h, "PUT", policyPath, policyBody(t, h, owner, "staff")).Code != 200 {
		t.Fatal("policy")
	}
	for field, value := range map[string]any{"iss": f.server.URL, "aud": "other", "nonce": "wrong", "exp": time.Now().Add(-time.Hour).Unix(), "sub": ""} {
		f.claims = func(c map[string]any) { c["groups"] = []string{"staff"}; c[field] = value }
		if got := newBrowser("192.0.2.5").providerSignIn(t, h, f, "oidc"); got != "/ui/#sign-in=failed" {
			t.Fatalf("%s: %s", field, got)
		}
	}
	f.claims = nil
	login := func(want string) {
		t.Helper()
		if got := newBrowser("192.0.2.7").providerSignIn(t, h, f, "oidc"); got != want {
			t.Fatalf("landed on %s, want %s", got, want)
		}
	}
	login("/ui/#sign-in=refused")
	f.claims = func(c map[string]any) { c["groups"] = []string{"staff"} }
	login("/ui/")
	f.claims = func(c map[string]any) { c["groups"] = []string{"former"} }
	login("/ui/#sign-in=refused")
	f.claims = func(c map[string]any) {
		c["groups"] = []string{"staff"}
		c["email"] = "renamed@example.com"
		c["name"] = "New Name"
	}
	f.header = func(header map[string]string) { header["kid"] = "key-2" }
	f.signWith = f.keys[1]
	login("/ui/#sign-in=failed")
	f.kid = "key-2"
	login("/ui/")
	if len(h.accounts.Teammates()) != 1 {
		t.Fatal("renamed person received another account")
	}
}

func TestOIDCJoinOnce(t *testing.T) {
	h, f, owner := teamHandler(t)
	login := func() string { return newBrowser("192.0.2.8").providerSignIn(t, h, f, "oidc") }
	if login() != "/ui/#sign-in=refused" {
		t.Fatal("joined without invite")
	}
	if owner.send(t, h, "PUT", policyPath, policyBody(t, h, owner, "")).Code != 200 {
		t.Fatal("policy")
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if got := login(); got != "/ui/" {
				t.Errorf("join: %s", got)
			}
		})
	}
	wg.Wait()
	members := h.accounts.Teammates()
	if len(members) != 1 || members[0].HasPassword {
		t.Fatal("expected one passwordless member")
	}
	if _, err := h.accounts.SetTeammateEnabled(members[0].Username, false); err != nil || login() != "/ui/#sign-in=refused" {
		t.Fatal("disabled person signed in")
	}
	if _, _, err := h.accounts.RemoveTeammate(members[0].Username); err != nil || login() != "/ui/#sign-in=refused" {
		t.Fatal("removed person signed in")
	}
	if _, _, err := h.accounts.AddTeammateByEmail("Existing", "other@example.com"); err != nil {
		t.Fatal(err)
	}
	f.googleUser = "other"
	if login() != "/ui/#sign-in=refused" || len(h.accounts.Teammates()) != 2 {
		t.Fatal("joined with an existing email")
	}
}

func TestOIDCInviteAndFlowBinding(t *testing.T) {
	h, f, owner := teamHandler(t)
	token, _ := createInviteAs(t, h, owner, `{"name":"Member"}`)
	b := newBrowser("192.0.2.9")
	begin := func() string {
		start := b.postJSON(h, "/ui/sign-in/oidc/start", "", map[string]string{"purpose": "invite", "token": token, "username": "member"})
		return f.authorize(t, providerURL(t, start))
	}
	if !strings.HasSuffix(b.returnFrom(t, h, strings.Replace(begin(), "state=", "state=x", 1)), "sign-in=failed") || f.tokenRequests != 0 {
		t.Fatal("wrong state")
	}
	restarted, _, _ := teamHandler(t)
	if b.returnFrom(t, restarted, begin()) != "/ui/#sign-in=failed" || f.tokenRequests != 0 {
		t.Fatal("flow survived restart")
	}
	if err := savePolicy(h, "invited", "staff"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(b.returnFrom(t, h, begin()), "&sign-in=refused") {
		t.Fatal("expected neutral refusal outside group")
	}
	f.claims = func(c map[string]any) {
		c["groups"] = []string{"staff"}
		c["email"] = strings.Repeat("a", 321)
	}
	if landed := b.returnFrom(t, h, begin()); !strings.HasSuffix(landed, "&sign-in=refused") {
		t.Fatalf("an identity Factory cannot store landed on %q", landed)
	}
	f.claims = func(c map[string]any) { c["groups"] = []string{"staff"} }
	if b.returnFrom(t, h, begin()) != "/ui/" {
		t.Fatal("could not accept invite")
	}
	if role, _ := b.signedInAs(h); role != "submitter" {
		t.Fatal("not a member")
	}
	if w := b.request(h, "GET", "https://factory.example"+policyPath, "", nil, false); w.Code != 404 {
		t.Fatal("member could read team sign-in settings")
	}
	if newBrowser("192.0.2.10").providerSignIn(t, h, f, "oidc") != "/ui/" {
		t.Fatal("could not sign in with invite link established")
	}
}
