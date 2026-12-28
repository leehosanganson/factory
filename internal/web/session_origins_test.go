package restweb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestMemorySessionOrigins(t *testing.T)   { testSessionOrigins(t, sessionDatabase{}) }
func TestSQLiteSessionOrigins(t *testing.T)   { testSessionOrigins(t, sqliteSessionDatabase(t)) }
func TestPostgresSessionOrigins(t *testing.T) { testSessionOrigins(t, postgresSessionDatabase(t)) }

// Interpose a removal after the last account check, just before admission.
type racingSessions struct {
	restjobs.DashboardSessionStore
	beforeCreate func()
}

func (s racingSessions) CreateDashboardSession(ctx context.Context, session restjobs.DashboardSession, now time.Time, limit int) error {
	s.beforeCreate()
	return s.DashboardSessionStore.CreateDashboardSession(ctx, session, now, limit)
}

type failedLinkChange struct{ restjobs.DashboardSessionStore }

func (failedLinkChange) SetDashboardLink(context.Context, string, string, string) error {
	return errors.New("unavailable")
}

func testSessionOrigins(t *testing.T, db sessionDatabase) {
	dir := t.TempDir()
	if err := createSetupAccount(dir, "admin", "owner", teammateOperatorPassword); err != nil {
		t.Fatal(err)
	}
	fake := newFakeProviders(t)
	start := func(store restjobs.DashboardSessionStore, providers ...*SignInProvider) *Handler {
		accounts := restserver.OpenAccountStore(filepath.Join(dir, "web-passwords.json"), "admin", nil)
		h := NewWithSetup(testWebHandler(t).(*Handler).api, "admin", accounts, nil, providers...)
		if store != nil {
			if err := h.KeepSessions(store); err != nil {
				t.Fatal(err)
			}
		}
		return h
	}
	var store durableSessionStore
	if db.open != nil {
		store = db.open()
	}
	h := start(store, fake.providers()...)
	owner, google, github := newBrowser("192.0.2.1"), newBrowser("192.0.2.2"), newBrowser("192.0.2.3")
	csrf := owner.passwordSession(t, h, "owner", teammateOperatorPassword)
	link := func(provider string) {
		if got := owner.linkProvider(t, h, fake, csrf, provider, teammateOperatorPassword); got != "/ui/#account=linked" {
			t.Fatalf("link %s: %s", provider, got)
		}
	}
	link("google")
	link("github")
	peer := h
	if store != nil {
		var shared restjobs.DashboardSessionStore = store
		if _, ok := store.(*restjobs.PostgresStore); ok {
			shared = db.open()
		}
		peer = start(shared, fake.providers()...)
	}
	if google.providerSignIn(t, peer, fake, "google") != "/ui/" || github.providerSignIn(t, peer, fake, "github") != "/ui/" {
		t.Fatal("provider sign-in failed")
	}
	check := func(server *Handler, wantGoogle, wantGitHub bool) {
		t.Helper()
		for b, want := range map[*browser]bool{owner: true, google: wantGoogle, github: wantGitHub} {
			if role, _ := b.signedInAs(server); (role == "operator") != want {
				t.Fatalf("browser %s got role %q, want signed in: %t", b.peer, role, want)
			}
		}
	}
	check(peer, true, true)
	unlink := func(want int) {
		w := owner.postJSON(h, accountUnlinkPath, csrf, map[string]string{"provider": "google", "password": teammateOperatorPassword})
		if w.Code != want {
			t.Fatalf("unlink: %d, want %d", w.Code, want)
		}
	}
	original := h.sessions
	h.sessions = failedLinkChange{original}
	unlink(http.StatusServiceUnavailable)
	h.sessions = original
	check(h, true, true)
	normal := peer.sessions
	peer.sessions = racingSessions{normal, func() { unlink(http.StatusOK) }}
	if got := newBrowser("192.0.2.4").providerSignIn(t, peer, fake, "google"); got != "/ui/#sign-in=failed" {
		t.Fatalf("racing sign-in: %s", got)
	}
	peer.sessions = normal
	check(peer, false, true)
	link("google")
	check(h, false, true)
	if google.providerSignIn(t, h, fake, "google") != "/ui/" {
		t.Fatal("new link could not sign in")
	}
	if store == nil {
		h.providers = h.providers[:1]
		check(h, true, false)
		return
	}
	check(start(store, fake.providers()[0]), true, false)
	check(peer, true, false)
	if got := newBrowser("192.0.2.5").providerSignIn(t, peer, fake, "github"); got == "/ui/" {
		t.Fatal("old Controller signed in through removed provider")
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	check(start(db.open(), fake.providers()...), true, false)
}

func TestMemorySessionTeamFingerprint(t *testing.T) { testSessionTeamFingerprint(t, sessionDatabase{}) }
func TestSQLiteSessionTeamFingerprint(t *testing.T) {
	testSessionTeamFingerprint(t, sqliteSessionDatabase(t))
}
func TestPostgresSessionTeamFingerprint(t *testing.T) {
	testSessionTeamFingerprint(t, postgresSessionDatabase(t))
}

func testSessionTeamFingerprint(t *testing.T, db sessionDatabase) {
	memory := newMemorySessions()
	var store restjobs.DashboardSessionStore = memory
	if db.open != nil {
		store = db.open()
	}
	ctx, now := t.Context(), time.Now()
	if err := store.SetDashboardLink(ctx, teamProvider, "", "first"); err != nil {
		t.Fatal(err)
	}
	s := restjobs.DashboardSession{Provider: teamProvider, Username: "dana", PrincipalID: "member", Link: "linked", TokenHash: "current", Kind: "account:first", ExpiresAt: now.Add(time.Hour)}
	if err := store.CreateDashboardSession(ctx, s, now, 10); err != nil {
		t.Fatal(err)
	}
	// Simulate a stale row left by an older Controller.
	if db.db != nil {
		if _, err := db.db.Exec("UPDATE factory_dashboard_links SET link='second' WHERE provider='oidc' AND username=''"); err != nil {
			t.Fatal(err)
		}
	} else {
		memory.links[[2]string{teamProvider, ""}] = "second"
	}
	if _, err := store.DashboardSession(ctx, s.TokenHash, now); !errors.Is(err, restjobs.ErrNotFound) {
		t.Error("read stale team session")
	}
	s.TokenHash = "new"
	if err := store.CreateDashboardSession(ctx, s, now, 10); err == nil {
		t.Error("created session with stale team configuration")
	}
	s.Kind = "account:second"
	s.TokenHash = "matching"
	if err := store.CreateDashboardSession(ctx, s, now, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DashboardSession(ctx, s.TokenHash, now); err != nil {
		t.Fatal(err)
	}
}

func TestMemorySessionCaps(t *testing.T)   { testSessionCaps(t, newMemorySessions()) }
func TestSQLiteSessionCaps(t *testing.T)   { testSessionCaps(t, sqliteSessionDatabase(t).open()) }
func TestPostgresSessionCaps(t *testing.T) { testSessionCaps(t, postgresSessionDatabase(t).open()) }

func testSessionCaps(t *testing.T, store restjobs.DashboardSessionStore) {
	ctx, now := context.Background(), time.Now()
	const limit = restjobs.MaxSessionsPerPrincipal + 1
	add := func(owner string, n int) error {
		return store.CreateDashboardSession(ctx, restjobs.DashboardSession{PrincipalID: owner, Username: owner, Kind: "account", TokenHash: sessionHash(fmt.Sprint(n)), ExpiresAt: now.Add(sessionTTL)}, now, limit)
	}
	if err := add("other", 0); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= limit; n++ {
		if err := add("busy", n); err != nil {
			t.Fatal(err)
		}
	}
	if err := add("third", limit+1); !errors.Is(err, restjobs.ErrDashboardSessionsFull) {
		t.Fatalf("global cap: %v", err)
	}
	for n := 0; n <= limit; n++ {
		_, err := store.DashboardSession(ctx, sessionHash(fmt.Sprint(n)), now)
		if n == 1 && !errors.Is(err, restjobs.ErrNotFound) || n != 1 && err != nil {
			t.Fatalf("session %d: %v, only the first busy session should be gone", n, err)
		}
	}
}
