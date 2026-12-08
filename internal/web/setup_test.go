package restweb

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupReportsInvalidExistingAccountAsRecoveryRequired(t *testing.T) {
	for _, invalid := range []string{"", "{}", "not-json"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "web-passwords.json"), []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		NewSetup(dir, "local-operator", nil).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://localhost/ui/setup", nil))
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("invalid account claimed complete: %d", w.Code)
		}
		data, err := os.ReadFile(filepath.Join(dir, "web-passwords.json"))
		if err != nil || string(data) != invalid {
			t.Fatal("invalid existing account was modified")
		}
	}
}

func TestSetupRejectsQueryAndCrossOrigin(t *testing.T) {
	handler := NewSetup(t.TempDir(), "local-operator", nil)
	for _, target := range []string{"https://localhost/ui/setup?token=private", "https://localhost/ui/setup"} {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		if !strings.Contains(target, "?") {
			r.Method = http.MethodPost
			r.Header.Set("Origin", "https://attacker.invalid")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("unsafe request accepted: %d", w.Code)
		}
	}
}

func TestSetupRequiresPrivateTokenAndCannotRepeat(t *testing.T) {
	directory := t.TempDir()
	token := strings.Repeat("a", 43)
	if err := os.WriteFile(filepath.Join(directory, "setup-token"), []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	handler := NewSetup(directory, "local-operator", nil)
	submit := func(secret string) int {
		body := "token=" + secret + "&username=operator&password=correct-horse-battery-staple"
		request := httptest.NewRequest(http.MethodPost, "https://localhost/ui/setup", strings.NewReader(body))
		request.Header.Set("Origin", "https://localhost")
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response.Code
	}
	if got := submit("wrong"); got != http.StatusUnauthorized {
		t.Fatalf("invalid token: %d", got)
	}
	if got := submit(token); got != http.StatusCreated {
		t.Fatalf("setup: %d", got)
	}
	if got := submit(token); got != http.StatusConflict {
		t.Fatalf("repeat setup: %d", got)
	}
}
