package restweb

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestSQLiteChangedRoleOrPrincipalEndsSessions(t *testing.T) {
	onDurableStores(t, "SQLite", testChangedAccountIdentity)
}
func TestPostgresChangedRoleOrPrincipalEndsSessions(t *testing.T) {
	onDurableStores(t, "Postgres", testChangedAccountIdentity)
}

// testChangedAccountIdentity edits the account file or the server's operator while the password stays the
// same: a person must not keep the role or identity they signed in with.
func testChangedAccountIdentity(t *testing.T, database sessionDatabase) {
	salt := make([]byte, 16)
	hash, err := pbkdf2.Key(sha256.New, teammateOperatorPassword, salt, restserver.PasswordIterations, 32)
	if err != nil {
		t.Fatal(err)
	}
	// account writes a file whose one account, casey, has this principal. A version 1 file has no role of its own.
	account := func(version int, principal, role string) []byte {
		entry := map[string]any{"username": "casey", "principal_id": principal, "salt": hex.EncodeToString(salt), "password_hash": hex.EncodeToString(hash)}
		if version == 2 {
			entry["role"], entry["enabled"] = role, true
		}
		data, err := json.Marshal(map[string]any{"version": version, "accounts": []any{entry}})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	principals := []restserver.PrincipalConfig{{ID: "admin", Role: "submitter", Enabled: true}, {ID: "alice", Role: "submitter", Enabled: true}, {ID: "bob", Role: "submitter", Enabled: true}}
	for _, tc := range []struct {
		name          string
		before, after []byte
		// operator is the server's operator afterwards; it is admin before, and changes only with a restart.
		operator string
	}{
		{"version 1 role", account(1, "admin", ""), account(1, "admin", ""), "boss"},
		{"version 1 principal", account(1, "alice", ""), account(1, "bob", ""), "admin"},
		{"version 1 role and principal", account(1, "admin", ""), account(1, "alice", ""), "admin"},
		{"version 2 role", account(2, "admin", "operator"), account(2, "admin", "submitter"), "admin"},
		{"version 2 principal", account(2, "alice", "submitter"), account(2, "bob", "submitter"), "admin"},
	} {
		start := func(t *testing.T) (*controller, string, *string, webSession) {
			t.Helper()
			path, operator := filepath.Join(t.TempDir(), "web-passwords.json"), "admin"
			writeAccounts(t, path, tc.before)
			c := startController(t, database, func() *Handler {
				h := testWebHandler(t).(*Handler)
				h.accounts = restserver.OpenAccountStore(path, operator, principals)
				return h
			})
			return c, path, &operator, mustSignIn(t, c, "casey", teammateOperatorPassword)
		}
		t.Run(tc.name+" while down", func(t *testing.T) {
			c, path, operator, casey := start(t)
			c.restart(t)
			wantSignedIn(t, c, casey, true, "nothing changed")
			if err := c.store.CloseStore(); err != nil {
				t.Fatal(err)
			}
			writeAccounts(t, path, tc.after)
			*operator = tc.operator
			c.start()
			wantSignedIn(t, c, casey, false, "after the change")
			mustSignIn(t, c, "casey", teammateOperatorPassword)
		})
		if tc.operator != "admin" {
			continue
		}
		t.Run(tc.name+" while running", func(t *testing.T) {
			c, path, _, casey := start(t)
			reloadAccounts(t, c.accounts, path, tc.before)
			wantSignedIn(t, c, casey, true, "nothing changed")
			server := httptest.NewServer(c)
			defer server.Close()
			stream := openEvents(t, server, casey)
			reloadAccounts(t, c.accounts, path, tc.after)
			wantStreamEnd(t, "the change", stream)
			wantSignedIn(t, c, casey, false, "after the change")
		})
	}
}

func writeAccounts(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// reloadAccounts makes a running store read data. It reads the file again only after a change it could not save.
func reloadAccounts(t *testing.T, accounts *restserver.AccountStore, path string, data []byte) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := accounts.AddTeammate("Nobody", "nobody"); err == nil {
		t.Fatal("a change was saved over a directory")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writeAccounts(t, path, data)
}

// A password file and an API token carry the principal and role in what the session is checked against too.
func TestSQLiteChangedRoleOrPrincipalEndsPasswordFileAndTokenSessions(t *testing.T) {
	onDurableStores(t, "SQLite", testChangedOtherIdentity)
}
func TestPostgresChangedRoleOrPrincipalEndsPasswordFileAndTokenSessions(t *testing.T) {
	onDurableStores(t, "Postgres", testChangedOtherIdentity)
}

func testChangedOtherIdentity(t *testing.T, database sessionDatabase) {
	path := filepath.Join(t.TempDir(), "passwords.json")
	hash, err := pbkdf2.Key(sha256.New, teammateOperatorPassword, make([]byte, 16), restserver.PasswordIterations, 32)
	if err != nil {
		t.Fatal(err)
	}
	passwords := func(principal, role, operator string) *restserver.PasswordAccounts {
		data, _ := json.Marshal(map[string]any{"version": 1, "accounts": []any{map[string]string{"username": "casey", "principal_id": principal, "salt": hex.EncodeToString(make([]byte, 16)), "password_hash": hex.EncodeToString(hash)}}})
		writeAccounts(t, path, data)
		accounts, err := restserver.LoadPasswordAccounts(path, []restserver.PrincipalConfig{{ID: principal, Role: role, Enabled: true}}, operator)
		if err != nil {
			t.Fatal(err)
		}
		return accounts
	}
	for name, after := range map[string]func() *restserver.PasswordAccounts{
		"role":      func() *restserver.PasswordAccounts { return passwords("admin", "submitter", "boss") },
		"principal": func() *restserver.PasswordAccounts { return passwords("bob", "operator", "bob") },
	} {
		current := passwords("admin", "operator", "admin")
		c := startController(t, database, func() *Handler {
			h := testWebHandler(t).(*Handler)
			h.passwords = current
			return h
		})
		casey := mustSignIn(t, c, "casey", teammateOperatorPassword)
		current = after()
		c.restart(t)
		wantSignedIn(t, c, casey, false, "password file "+name+" changed")
	}

	const token = "the same token"
	operator := "admin"
	c := startController(t, database, func() *Handler { return tokenHandlerFor(t, map[string]string{"admin": token}, operator) })
	form := httptest.NewRequest(http.MethodPost, "https://factory.example/ui/login", strings.NewReader(url.Values{"token": {token}}.Encode()))
	form.Header.Set("Origin", "https://factory.example")
	form.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	c.ServeHTTP(w, form)
	if w.Code != http.StatusOK {
		t.Fatalf("token sign-in: %d %s", w.Code, w.Body)
	}
	admin := webSession{cookie: w.Result().Cookies()[0]}
	c.restart(t)
	wantSignedIn(t, c, admin, true, "token principal unchanged")
	operator = "boss"
	c.restart(t)
	wantSignedIn(t, c, admin, false, "token principal demoted")
}
