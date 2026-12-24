package restweb

import (
	"bytes"
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	restapi "github.com/leehosanganson/factory/internal/api"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type durableSessionStore interface {
	restjobs.DashboardSessionStore
	CloseStore() error
}

// sessionDatabase is one database a Controller can be started on again and again.
type sessionDatabase struct {
	// open starts a store on the database, as a Controller start does.
	open func() durableSessionStore
	db   *sql.DB
}

// dump returns every stored session value, as someone with a copy of the database sees them.
func (d sessionDatabase) dump(t *testing.T) (rows int, text string) {
	t.Helper()
	result, err := d.db.Query(`SELECT token_hash,kind,principal_id,role,username,credential,expires_at_ms FROM factory_dashboard_sessions`)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	for result.Next() {
		var values [7]string
		if err := result.Scan(&values[0], &values[1], &values[2], &values[3], &values[4], &values[5], &values[6]); err != nil {
			t.Fatal(err)
		}
		rows++
		text += strings.Join(values[:], "|") + "\n"
	}
	if err := result.Err(); err != nil {
		t.Fatal(err)
	}
	return rows, text
}

func sessionStoreConfig() restjobs.Config {
	return restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 8, MaxEventsPerJob: 8}
}

func sqliteSessionDatabase(t *testing.T) sessionDatabase {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "factory.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return sessionDatabase{db: db, open: func() durableSessionStore {
		store, err := restjobs.OpenSQLiteStore(path, sessionStoreConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		return store
	}}
}

func postgresSessionDatabase(t *testing.T) sessionDatabase {
	t.Helper()
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run the PostgreSQL sign-in tests")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = admin.Close() })
	var suffix [12]byte
	_, _ = rand.Read(suffix[:])
	schema := "factory_web_test_" + hex.EncodeToString(suffix[:])
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	})
	scoped := config.Copy()
	scoped.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*scoped)
	t.Cleanup(func() { _ = db.Close() })
	return sessionDatabase{db: db, open: func() durableSessionStore {
		store, err := restjobs.NewPostgresStore(stdlib.OpenDB(*scoped), sessionStoreConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		return store
	}}
}

// controller is a running Handler on a sessionDatabase. restart replaces both, keeping only what is on disk.
type controller struct {
	*Handler
	database sessionDatabase
	store    durableSessionStore
	build    func() *Handler
}

func startController(t *testing.T, database sessionDatabase, build func() *Handler) *controller {
	t.Helper()
	c := &controller{database: database, build: build}
	c.start()
	return c
}

func (c *controller) start() {
	c.store, c.Handler = c.database.open(), c.build()
	c.KeepSessions(c.store)
}

func (c *controller) restart(t *testing.T) {
	t.Helper()
	if err := c.store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	c.start()
}

// accountController signs people in with setup-directory accounts and two-step sign-in available.
func accountController(t *testing.T, database sessionDatabase) (*controller, string) {
	t.Helper()
	dir := t.TempDir()
	if err := createSetupAccount(dir, "admin", "owner", teammateOperatorPassword); err != nil {
		t.Fatal(err)
	}
	return startController(t, database, func() *Handler {
		h := testWebHandler(t).(*Handler)
		h.accounts = restserver.OpenAccountStore(filepath.Join(dir, "web-passwords.json"), "admin", nil)
		if err := h.accounts.UseTwoStepKey([32]byte{7}); err != nil {
			t.Fatal(err)
		}
		return h
	}), dir
}

func mustSignIn(t *testing.T, h http.Handler, username, password string) webSession {
	t.Helper()
	signedIn, status, reply := signInAs(t, h, username, password)
	if status != http.StatusOK || signedIn.cookie == nil {
		t.Fatalf("sign in %s: %d %v", username, status, reply)
	}
	return signedIn
}

func sessionState(t *testing.T, h http.Handler, s webSession) (authenticated bool, csrf string) {
	t.Helper()
	w := webSession{cookie: s.cookie}.send(t, h, http.MethodGet, "/ui/session", "")
	var reply sessionReply
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
		t.Fatalf("session: %d %s", w.Code, w.Body)
	}
	return reply.Authenticated, reply.CSRF
}

func wantSignedIn(t *testing.T, h http.Handler, s webSession, want bool, when string) {
	t.Helper()
	if got, _ := sessionState(t, h, s); got != want {
		t.Fatalf("%s: signed in = %v, want %v", when, got, want)
	}
}

func onDurableStores(t *testing.T, prefix string, run func(*testing.T, sessionDatabase)) {
	t.Helper()
	if prefix == "Postgres" {
		run(t, postgresSessionDatabase(t))
		return
	}
	run(t, sqliteSessionDatabase(t))
}

func TestSQLiteSignInSurvivesRestart(t *testing.T) {
	onDurableStores(t, "SQLite", testSignInSurvivesRestart)
}
func TestPostgresSignInSurvivesRestart(t *testing.T) {
	onDurableStores(t, "Postgres", testSignInSurvivesRestart)
}

func testSignInSurvivesRestart(t *testing.T, database sessionDatabase) {
	c, _ := accountController(t, database)
	owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
	rows, stored := database.dump(t)
	if rows != 1 {
		t.Fatalf("stored sessions=%d, want 1", rows)
	}
	for name, secret := range map[string]string{"session token": owner.cookie.Value, "CSRF value": owner.csrf} {
		if strings.Contains(stored, secret) {
			t.Fatalf("the database holds the %s", name)
		}
	}
	c.restart(t)
	authenticated, csrf := sessionState(t, c, owner)
	if !authenticated || csrf != owner.csrf {
		t.Fatalf("after a restart: signed in=%v, CSRF kept=%v, want both", authenticated, csrf == owner.csrf)
	}
	// An open tab can go on changing things with the CSRF value it already has.
	addTeammate(t, c, owner, "dana")
	forged := webSession{cookie: owner.cookie, csrf: "forged"}
	if w := forged.send(t, c, http.MethodPost, "/ui/api/v1/teammates", `{"name":"Eve","username":"eve"}`); w.Code != http.StatusForbidden {
		t.Fatalf("a wrong CSRF value after a restart: %d, want 403", w.Code)
	}
	// What the database holds is not enough to sign in.
	hash, _, _ := strings.Cut(stored, "|")
	wantSignedIn(t, c, webSession{cookie: &http.Cookie{Name: cookieName, Value: hash}}, false, "the stored hash used as a cookie")
}

func TestSQLiteEndedSessionsStayEndedAfterRestart(t *testing.T) {
	onDurableStores(t, "SQLite", testEndedSessionsStayEnded)
}
func TestPostgresEndedSessionsStayEndedAfterRestart(t *testing.T) {
	onDurableStores(t, "Postgres", testEndedSessionsStayEnded)
}

func testEndedSessionsStayEnded(t *testing.T, database sessionDatabase) {
	c, dir := accountController(t, database)
	owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
	other := mustSignIn(t, c, "owner", teammateOperatorPassword)

	c.restart(t)
	if w := other.send(t, c, http.MethodPost, "/ui/logout", ""); w.Code != http.StatusOK {
		t.Fatalf("sign out: %d %s", w.Code, w.Body)
	}
	wantSignedIn(t, c, other, false, "after sign-out")
	c.restart(t)
	wantSignedIn(t, c, other, false, "after sign-out and a restart")
	wantSignedIn(t, c, owner, true, "another browser of the same person")

	starting := addTeammate(t, c, owner, "dana")
	laptop, phone := mustSignIn(t, c, "dana", starting), mustSignIn(t, c, "dana", starting)
	const chosen = "a new password for dana"
	if w := laptop.send(t, c, http.MethodPost, changePasswordPath, `{"current_password":"`+starting+`","new_password":"`+chosen+`"}`); w.Code != http.StatusOK {
		t.Fatalf("change password: %d %s", w.Code, w.Body)
	}
	// Restart before the other browser makes a request, so only stored state can end it.
	c.restart(t)
	wantSignedIn(t, c, laptop, true, "the browser that changed the password")
	wantSignedIn(t, c, phone, false, "the other browser after a password change")

	if w := owner.send(t, c, http.MethodPost, teammateResetPath, `{"username":"dana"}`); w.Code != http.StatusOK {
		t.Fatalf("reset: %d %s", w.Code, w.Body)
	}
	if _, stored := database.dump(t); strings.Contains(stored, "|dana|") {
		t.Fatal("a reset left the teammate's session in the database")
	}
	c.restart(t)
	wantSignedIn(t, c, laptop, false, "after a reset and a restart")

	// The admin changes their own password: this browser stays, the other one ends.
	tablet := mustSignIn(t, c, "owner", teammateOperatorPassword)
	if w := owner.send(t, c, http.MethodPost, changePasswordPath, passwordBody(teammateOperatorPassword, otherLongPassword)); w.Code != http.StatusOK {
		t.Fatalf("the admin's password change: %d %s", w.Code, w.Body)
	}
	c.restart(t)
	wantSignedIn(t, c, owner, true, "the browser that changed the admin's password")
	wantSignedIn(t, c, tablet, false, "the admin's other browser after a password change")

	starting = addTeammate(t, c, owner, "sam")
	sam := mustSignIn(t, c, "sam", starting)
	if w := owner.send(t, c, http.MethodPost, teammateRemovePath, `{"username":"sam"}`); w.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	c.restart(t)
	wantSignedIn(t, c, sam, false, "after removal and a restart")

	// An account disabled while the Controller is down is caught on the next request.
	starting = addTeammate(t, c, owner, "kit")
	kit := mustSignIn(t, c, "kit", starting)
	if err := c.store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := restserver.OpenAccountStore(filepath.Join(dir, "web-passwords.json"), "admin", nil).RemoveTeammate("kit"); err != nil {
		t.Fatal(err)
	}
	c.start()
	wantSignedIn(t, c, kit, false, "after being disabled during downtime")

	// Emptying the table is how an operator ends every sign-in at once.
	rest := mustSignIn(t, c, "owner", otherLongPassword)
	if _, err := database.db.Exec(`DELETE FROM factory_dashboard_sessions`); err != nil {
		t.Fatal(err)
	}
	wantSignedIn(t, c, owner, false, "after the table was emptied")
	wantSignedIn(t, c, rest, false, "after the table was emptied")

	// Expiry counts from the sign-in, not from the restart.
	owner = mustSignIn(t, c, "owner", otherLongPassword)
	c.now = func() time.Time { return time.Now().Add(sessionTTL + time.Minute) }
	wantSignedIn(t, c, owner, false, "after eight hours")
	c.now = time.Now
	c.restart(t)
	c.now = func() time.Time { return time.Now().Add(sessionTTL + time.Minute) }
	mustSignIn(t, c, "owner", otherLongPassword)
	if rows, stored := database.dump(t); rows != 1 {
		t.Fatalf("expired sessions were kept in the database: %s", stored)
	}
}

func TestSQLiteChangedPasswordFileOrTokenEndsSessionsAfterRestart(t *testing.T) {
	onDurableStores(t, "SQLite", testChangedCredentialsEndSessions)
}
func TestPostgresChangedPasswordFileOrTokenEndsSessionsAfterRestart(t *testing.T) {
	onDurableStores(t, "Postgres", testChangedCredentialsEndSessions)
}

// alicePasswordFile reads a password file with one account, alice.
func alicePasswordFile(t *testing.T, password string) *restserver.PasswordAccounts {
	t.Helper()
	salt := make([]byte, 16)
	hash, err := pbkdf2.Key(sha256.New, password, salt, restserver.PasswordIterations, 32)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{"version": 1, "accounts": []map[string]string{{"username": "alice", "principal_id": "alice", "salt": hex.EncodeToString(salt), "password_hash": hex.EncodeToString(hash)}}})
	path := filepath.Join(t.TempDir(), "passwords.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	accounts, err := restserver.LoadPasswordAccounts(path, []restserver.PrincipalConfig{{ID: "alice", Role: "submitter", Enabled: true}}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	return accounts
}

func testChangedCredentialsEndSessions(t *testing.T, database sessionDatabase) {
	passwords := alicePasswordFile(t, "the first password")
	c := startController(t, database, func() *Handler {
		h := testWebHandler(t).(*Handler)
		h.passwords = passwords
		return h
	})
	alice := mustSignIn(t, c, "alice", "the first password")
	c.restart(t)
	wantSignedIn(t, c, alice, true, "password file unchanged")
	passwords = alicePasswordFile(t, "the second password")
	c.restart(t)
	wantSignedIn(t, c, alice, false, "password file changed")

	principals := map[string]string{"admin": "first-admin-token", "alice": "first-alice-token"}
	tokens := startController(t, database, func() *Handler { return tokenHandler(t, principals) })
	signInWithToken := func(token string) webSession {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "https://factory.example/ui/login", strings.NewReader(url.Values{"token": {token}}.Encode()))
		r.Header.Set("Origin", "https://factory.example")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		tokens.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("token sign-in: %d %s", w.Code, w.Body)
		}
		return webSession{cookie: w.Result().Cookies()[0]}
	}
	admin, submitter := signInWithToken("first-admin-token"), signInWithToken("first-alice-token")
	tokens.restart(t)
	wantSignedIn(t, tokens, admin, true, "operator token unchanged")
	wantSignedIn(t, tokens, submitter, true, "submitter token unchanged")
	principals = map[string]string{"admin": "second-admin-token"}
	tokens.restart(t)
	wantSignedIn(t, tokens, admin, false, "operator token rotated")
	wantSignedIn(t, tokens, submitter, false, "submitter removed")
}

// tokenHandler accepts the API token of each principal; admin is the operator.
func tokenHandler(t *testing.T, tokens map[string]string) *Handler {
	t.Helper()
	return tokenHandlerFor(t, tokens, "admin")
}

func tokenHandlerFor(t *testing.T, tokens map[string]string, operator string) *Handler {
	t.Helper()
	var records []any
	var principals []restserver.PrincipalConfig
	path := filepath.Join(t.TempDir(), "principals.json")
	for id, token := range tokens {
		digest := sha256.Sum256([]byte(token))
		records = append(records, map[string]string{"id": id, "token_sha256": hex.EncodeToString(digest[:])})
		role := "submitter"
		if id == operator {
			role = "operator"
		}
		principals = append(principals, restserver.PrincipalConfig{ID: id, Role: role, TokenFile: path, Enabled: true})
	}
	data, _ := json.Marshal(map[string]any{"version": 1, "principals": records})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	resolver, err := restserver.LoadPrincipalResolver(restserver.Config{Principals: principals})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := restjobs.NewManager(sessionStoreConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Close)
	api, err := restapi.New(manager, resolver.APIKey(), restapi.Config{MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, DashboardOperatorID: operator})
	if err != nil {
		t.Fatal(err)
	}
	return New(api, operator)
}

func TestSQLiteUnavailableSessionStoreFailsClosed(t *testing.T) {
	onDurableStores(t, "SQLite", testUnavailableSessionStore)
}
func TestPostgresUnavailableSessionStoreFailsClosed(t *testing.T) {
	onDurableStores(t, "Postgres", testUnavailableSessionStore)
}

func testUnavailableSessionStore(t *testing.T, database sessionDatabase) {
	c, _ := accountController(t, database)
	owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
	var logs bytes.Buffer
	c.logf = func(format string, args ...any) { fmt.Fprintf(&logs, format+"\n", args...) }
	if err := c.store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	for _, call := range []struct{ method, path, body string }{
		{http.MethodGet, "/ui/session", ""},
		{http.MethodGet, "/ui/api/v1/threads?limit=50", ""},
		{http.MethodGet, "/ui/api/v1/teammates", ""},
		{http.MethodPost, "/ui/logout", ""},
	} {
		w := owner.send(t, c, call.method, call.path, call.body)
		if w.Code != http.StatusServiceUnavailable || len(w.Result().Cookies()) != 0 {
			t.Fatalf("%s %s: %d, cookies %v; want 503 and the cookie left alone", call.method, call.path, w.Code, w.Result().Cookies())
		}
	}
	if signedIn, status, _ := signInAs(t, c, "owner", teammateOperatorPassword); status != http.StatusServiceUnavailable || signedIn.cookie != nil {
		t.Fatalf("sign-in without a database: %d, cookie %v; want 503 and no cookie", status, signedIn.cookie)
	}
	if strings.Contains(logs.String(), owner.cookie.Value) {
		t.Fatal("the log holds the session token")
	}
	c.start()
	wantSignedIn(t, c, owner, true, "once the database is back")
}

func TestSQLiteSignInOffSessionAndPendingTwoStepAreNotStored(t *testing.T) {
	onDurableStores(t, "SQLite", testUnstoredSessionState)
}
func TestPostgresSignInOffSessionAndPendingTwoStepAreNotStored(t *testing.T) {
	onDurableStores(t, "Postgres", testUnstoredSessionState)
}

func testUnstoredSessionState(t *testing.T, database sessionDatabase) {
	local := startController(t, database, func() *Handler { return signInOffHandler(t, openFront()) })
	reply, cookie := getLocalSession(t, local, "localhost:8080", proxyAddress)
	if !reply.Authenticated || !reply.SignInOff || cookie == nil {
		t.Fatalf("session without sign-in: %+v", reply)
	}
	if rows, stored := database.dump(t); rows != 0 {
		t.Fatalf("a session without sign-in was stored: %s", stored)
	}
	local.restart(t)
	wantSignedIn(t, local, webSession{cookie: cookie}, false, "a session without sign-in after a restart, from another address")

	c, _ := accountController(t, database)
	// The server never stores such a session, so one in the database is a forgery.
	const planted = "planted-session-token"
	if err := c.store.CreateDashboardSession(context.Background(), restjobs.DashboardSession{TokenHash: sessionHash(planted), Kind: string(signInOff), PrincipalID: "admin", Role: "operator", ExpiresAt: time.Now().Add(time.Hour)}, time.Now(), maxLiveSessions); err != nil {
		t.Fatal(err)
	}
	forged := webSession{cookie: &http.Cookie{Name: cookieName, Value: planted}, csrf: sessionCSRF(planted)}
	if w := forged.send(t, c, http.MethodGet, "/ui/api/v1/threads?limit=50", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("a stored session without sign-in: %d, want 401", w.Code)
	}
	if rows, _ := database.dump(t); rows != 0 {
		t.Fatal("the refused session was left in the database")
	}

	owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
	start := owner.send(t, c, http.MethodPost, twoStepStartPath, `{}`)
	var started struct{ Secret string }
	if start.Code != http.StatusOK || json.Unmarshal(start.Body.Bytes(), &started) != nil || started.Secret == "" {
		t.Fatalf("start two-step: %d %s", start.Code, start.Body)
	}
	if _, stored := database.dump(t); strings.Contains(stored, started.Secret) {
		t.Fatal("the database holds an unsealed two-step secret")
	}
	c.restart(t)
	code := authenticatorCode(t, started.Secret, uint64(time.Now().Unix())/30)
	enable := owner.send(t, c, http.MethodPost, twoStepEnablePath, `{"password":"`+teammateOperatorPassword+`","code":"`+code+`"}`)
	if enable.Code != http.StatusConflict || errorCode(t, enable) != "enrollment_expired" {
		t.Fatalf("a setup begun before a restart: %d %s", enable.Code, enable.Body)
	}
	other := mustSignIn(t, c, "owner", teammateOperatorPassword)
	turnOnTwoStep(t, c, owner, teammateOperatorPassword)
	c.restart(t)
	wantSignedIn(t, c, owner, true, "the browser that turned two-step sign-in on")
	wantSignedIn(t, c, other, false, "the other browser after two-step sign-in was turned on")
}

func TestSQLiteSessionLimitCountsOnlyLiveSessions(t *testing.T) {
	onDurableStores(t, "SQLite", testSessionLimit)
}
func TestPostgresSessionLimitCountsOnlyLiveSessions(t *testing.T) {
	onDurableStores(t, "Postgres", testSessionLimit)
}

func testSessionLimit(t *testing.T, database sessionDatabase) {
	store, ctx, now := database.open(), context.Background(), time.Now()
	add := func(hash string, at time.Time) error {
		return store.CreateDashboardSession(ctx, restjobs.DashboardSession{TokenHash: hash, Kind: "account", PrincipalID: "admin", Role: "operator", Username: "owner", Credential: "c", ExpiresAt: at.Add(time.Hour)}, at, 2)
	}
	for _, hash := range []string{"one", "two"} {
		if err := add(hash, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := add("three", now); !errors.Is(err, restjobs.ErrDashboardSessionsFull) {
		t.Fatalf("a third live session: %v, want ErrDashboardSessionsFull", err)
	}
	if err := store.EndDashboardSession(ctx, "one", "older credential"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DashboardSession(ctx, "one", now); err != nil {
		t.Fatalf("a session that moved to a newer credential was ended: %v", err)
	}
	if err := add("three", now.Add(2*time.Hour)); err != nil {
		t.Fatalf("expired sessions still count: %v", err)
	}
	if _, err := store.DashboardSession(ctx, "one", now); !errors.Is(err, restjobs.ErrNotFound) {
		t.Fatalf("expired session: %v, want ErrNotFound", err)
	}
}
