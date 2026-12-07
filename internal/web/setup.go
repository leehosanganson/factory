package restweb

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	restserver "github.com/leehosanganson/factory/internal/server"
)

type setupHandler struct {
	directory string
	principal string
	mu        sync.Mutex
}

// NewSetup handles one-time account creation using an operator-held setup token.
func NewSetup(directory, principal string) http.Handler {
	return &setupHandler{directory: directory, principal: principal}
}

func (h *setupHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	secureHeaders(w)
	if r.URL.RawQuery != "" {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	accountPath := filepath.Join(h.directory, "web-passwords.json")
	_, err := os.Lstat(accountPath)
	complete := err == nil
	if complete {
		principals := []restserver.PrincipalConfig{{ID: h.principal, Role: "operator", Enabled: true}}
		if _, err := restserver.LoadPasswordAccounts(accountPath, principals, h.principal); err != nil {
			http.Error(w, "existing account configuration is invalid; operator recovery is required", http.StatusServiceUnavailable)
			return
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		http.Error(w, "setup unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"required": !complete})
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if complete {
		http.Error(w, "setup already complete", http.StatusConflict)
		return
	}
	if r.URL.RawQuery != "" || !sameOrigin(r) || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if r.ParseForm() != nil || len(r.PostForm) != 3 || len(r.PostForm["token"]) != 1 || len(r.PostForm["username"]) != 1 || len(r.PostForm["password"]) != 1 {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	token, err := os.ReadFile(filepath.Join(h.directory, "setup-token"))
	if err != nil || len(strings.TrimSpace(string(token))) < 32 || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(string(token))), []byte(r.PostForm.Get("token"))) != 1 {
		http.Error(w, "invalid setup token", http.StatusUnauthorized)
		return
	}
	username, password := r.PostForm.Get("username"), r.PostForm.Get("password")
	if !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`).MatchString(username) || len(password) < 16 || len(password) > 1024 {
		http.Error(w, "use a valid username and a password of at least 16 characters", http.StatusBadRequest)
		return
	}
	if err := createSetupAccount(h.directory, h.principal, username, password); err != nil {
		http.Error(w, "setup unavailable; reload to inspect", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"required": false})
}

// SetupAccountFromEnvironment is an explicit local-test shortcut, never an account reset.
func SetupAccountFromEnvironment(directory, principal string) error {
	username, password := os.Getenv("ADMIN_USERNAME"), os.Getenv("ADMIN_PASSWORD")
	if username == "" && password == "" {
		return nil
	}
	if directory == "" || !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`).MatchString(username) || password == "" || len(password) > 1024 {
		return errors.New("test login requires a setup directory, valid username, and nonempty password of at most 1024 bytes")
	}
	return createSetupAccount(directory, principal, username, password)
}

func createSetupAccount(directory, principal, username, password string) error {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return errors.New("setup unavailable")
	}
	hash, err := pbkdf2.Key(sha256.New, password, salt, restserver.PasswordIterations, 32)
	if err != nil {
		return errors.New("setup unavailable")
	}
	data, err := json.Marshal(map[string]any{"version": 1, "accounts": []map[string]string{{"username": username, "principal_id": principal, "salt": hex.EncodeToString(salt), "password_hash": hex.EncodeToString(hash)}}})
	if err != nil {
		return errors.New("setup unavailable")
	}
	file, err := os.CreateTemp(directory, ".passwords-*")
	if err != nil {
		return errors.New("setup unavailable")
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return errors.New("setup unavailable")
	}
	if err = os.Link(file.Name(), filepath.Join(directory, "web-passwords.json")); err != nil {
		return errors.New("setup unavailable")
	}
	dir, err := os.Open(directory)
	if err != nil {
		return errors.New("setup publication uncertain; reload to inspect")
	}
	err = dir.Sync()
	_ = dir.Close()
	if err != nil {
		return errors.New("setup publication uncertain; reload to inspect")
	}
	return nil
}
