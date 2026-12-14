package restweb

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestPasswordLoginAndTokenRejection(t *testing.T) {
	salt := []byte("0123456789abcdef")
	hash, _ := pbkdf2.Key(sha256.New, "a private test password", salt, restserver.PasswordIterations, 32)
	data, _ := json.Marshal(map[string]any{"version": 1, "accounts": []map[string]string{{"username": "alice", "principal_id": "alice", "salt": hex.EncodeToString(salt), "password_hash": hex.EncodeToString(hash)}}})
	path := filepath.Join(t.TempDir(), "passwords.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	passwords, err := restserver.LoadPasswordAccounts(path, []restserver.PrincipalConfig{{ID: "alice", Role: "submitter", Enabled: true}}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	h := testWebHandler(t).(*Handler)
	h.passwords = passwords
	for _, tc := range []struct {
		form   url.Values
		status int
	}{{url.Values{"username": {"alice"}, "password": {"a private test password"}}, 200}, {url.Values{"username": {"alice"}, "password": {"wrong"}}, 401}, {url.Values{"token": {"submitter-test-token"}}, 401}, {url.Values{"username": {"alice", "admin"}, "password": {"a private test password"}}, 401}} {
		req := httptest.NewRequest("POST", "https://factory.example/ui/login", strings.NewReader(tc.form.Encode()))
		req.Header.Set("Origin", "https://factory.example")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("status %d want %d", w.Code, tc.status)
		}
		if w.Code == 200 {
			c := w.Result().Cookies()[0]
			if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
				t.Fatal("unsafe session cookie")
			}
			if !strings.Contains(w.Body.String(), `"role":"submitter"`) {
				t.Fatal("wrong role")
			}
		}
	}
	now := time.Now().Add(2 * time.Minute)
	h.now = func() time.Time { return now }
	// Each attempt comes from its own client for its own username, so only the global limit applies.
	attempt := 0
	request := func() *httptest.ResponseRecorder {
		attempt++
		req := httptest.NewRequest("POST", "https://factory.example/ui/login", strings.NewReader(fmt.Sprintf("username=user%d&password=", attempt)))
		req.RemoteAddr = fmt.Sprintf("198.51.100.%d:40000", attempt)
		req.Header.Set("Origin", "https://factory.example")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	for i := 0; i < 30; i++ {
		if got := request().Code; got != 401 {
			t.Fatalf("attempt %d status %d", i, got)
		}
	}
	if w := request(); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal("attempt limit not enforced")
	}
	now = now.Add(time.Minute)
	if got := request().Code; got != 401 {
		t.Fatalf("window did not reset: %d", got)
	}
	// Occupied slots model two in-flight derivations without timing-dependent sleeps.
	h.loginSlots <- struct{}{}
	h.loginSlots <- struct{}{}
	if got := request().Code; got != 429 {
		t.Fatalf("concurrency limit status %d", got)
	}
	<-h.loginSlots
	if got := request().Code; got != 401 {
		t.Fatalf("released slot unavailable: %d", got)
	}
	<-h.loginSlots
}
