package restweb

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// LocalFront is the web proxy that publishes the UI, as Docker Compose runs it.
// The Worker, which runs agent code, can reach the Controller directly, so a
// connection counts as coming from the proxy only when its source address is
// the proxy's own address. Compose keeps the Worker off the proxy's network,
// so the Worker cannot send requests through the proxy either.
type LocalFront struct {
	Host     string
	Loopback bool
	// SignInOff lets requests from this computer through the proxy use the
	// UI as the operator without an account or password.
	SignInOff bool
	// SignInNote says why FACTORY_SIGN_IN=off was not applied, for the log.
	SignInNote string
	lookup     func(context.Context, string) ([]string, error)
}

// LocalFrontFromEnvironment reads the Compose web proxy's service name
// (FACTORY_WEB_FRONT_HOST), the host address it is published on
// (FACTORY_UI_BIND), and FACTORY_SIGN_IN. Without a service name there is no
// trusted proxy.
func LocalFrontFromEnvironment() *LocalFront {
	return localFrontFromEnvironment(net.DefaultResolver.LookupHost)
}

func localFrontFromEnvironment(lookup func(context.Context, string) ([]string, error)) *LocalFront {
	host := os.Getenv("FACTORY_WEB_FRONT_HOST")
	if host == "" {
		return nil
	}
	bind := os.Getenv("FACTORY_UI_BIND")
	ip := net.ParseIP(bind)
	front := &LocalFront{Host: host, Loopback: bind == "localhost" || ip != nil && ip.IsLoopback()}
	switch mode := os.Getenv("FACTORY_SIGN_IN"); {
	case mode == "" || mode == "required":
	case mode != "off":
		front.SignInNote = "FACTORY_SIGN_IN must be off or required; sign-in stays required"
	case !front.Loopback:
		front.SignInNote = "FACTORY_SIGN_IN=off ignored: the UI is published beyond this computer (FACTORY_UI_BIND)"
	case sharedUIName() != "":
		front.SignInNote = "FACTORY_SIGN_IN=off ignored: teammates reach the UI by FACTORY_UI_HOSTNAME"
	default:
		// Docker Desktop lets containers, including the Worker that runs agent
		// code, reach this computer's loopback ports through
		// host.docker.internal, so the Worker could use the UI as the operator.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		// Only a definite "no such host" answer shows this is not Docker
		// Desktop; a timeout or other DNS failure keeps sign-in required.
		_, err := lookup(ctx, "host.docker.internal")
		var dnsErr *net.DNSError
		switch {
		case err == nil:
			front.SignInNote = "FACTORY_SIGN_IN=off ignored: on Docker Desktop, containers can reach this computer's loopback ports"
		case errors.As(err, &dnsErr) && dnsErr.IsNotFound:
			front.SignInOff = true
		default:
			front.SignInNote = "FACTORY_SIGN_IN=off ignored: could not check for Docker Desktop: " + err.Error()
		}
	}
	return front
}

// opensWithoutSignIn reports whether the request may use the UI as the
// operator without signing in.
func (f *LocalFront) opensWithoutSignIn(r *http.Request) bool {
	return f != nil && f.SignInOff && f.allowsBrowserSetup(r)
}

// allowsBrowserSetup reports whether the request came through the proxy from
// this computer, so the first person to open the page may create the account.
func (f *LocalFront) allowsBrowserSetup(r *http.Request) bool {
	if f == nil || !f.Loopback {
		return false
	}
	if host, _, err := net.SplitHostPort(r.Host); (err == nil && host != "localhost") || (err != nil && r.Host != "localhost") {
		return false
	}
	return f.fromProxy(r)
}

// fromProxy reports whether the connection's source address is the web proxy's own address.
func (f *LocalFront) fromProxy(r *http.Request) bool {
	if f == nil {
		return false
	}
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	lookup := f.lookup
	if lookup == nil {
		lookup = net.DefaultResolver.LookupHost
	}
	addresses, err := lookup(r.Context(), f.Host)
	if err != nil {
		return false
	}
	for _, address := range addresses {
		if address == peer {
			return true
		}
	}
	return false
}

type setupHandler struct {
	directory string
	principal string
	front     *LocalFront
	mu        sync.Mutex
}

// NewSetup handles one-time account creation. Through the local web proxy the
// first visitor creates the account; otherwise an operator-held setup token is
// required.
func NewSetup(directory, principal string, front *LocalFront) http.Handler {
	return &setupHandler{directory: directory, principal: principal, front: front}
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
		if err := restserver.OpenAccountStore(accountPath, h.principal, nil).Check(); err != nil {
			http.Error(w, "existing account configuration is invalid; operator recovery is required", http.StatusServiceUnavailable)
			return
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		http.Error(w, "setup unavailable", http.StatusServiceUnavailable)
		return
	}
	browser := h.front.allowsBrowserSetup(r)
	if r.Method == http.MethodGet && h.front.opensWithoutSignIn(r) {
		writeJSON(w, http.StatusOK, map[string]any{"required": false, "sign_in_off": true})
		return
	}
	if r.Method == http.MethodGet {
		_, tokenErr := os.Stat(filepath.Join(h.directory, "setup-token"))
		writeJSON(w, http.StatusOK, map[string]any{"required": !complete, "token_required": !browser, "token_available": !browser && tokenErr == nil})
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
	fields := 3
	if browser {
		fields = 2
	}
	if r.ParseForm() != nil || len(r.PostForm) != fields || (!browser && len(r.PostForm["token"]) != 1) || len(r.PostForm["username"]) != 1 || len(r.PostForm["password"]) != 1 {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if !browser {
		token, err := os.ReadFile(filepath.Join(h.directory, "setup-token"))
		if err != nil || len(strings.TrimSpace(string(token))) < 32 || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(string(token))), []byte(r.PostForm.Get("token"))) != 1 {
			http.Error(w, "invalid setup token", http.StatusUnauthorized)
			return
		}
	}
	username, password := r.PostForm.Get("username"), r.PostForm.Get("password")
	if !usernamePattern.MatchString(username) || len(password) < 16 || len(password) > 1024 {
		http.Error(w, "use a valid username and a password of at least 16 characters", http.StatusBadRequest)
		return
	}
	if err := createSetupAccount(h.directory, h.principal, username, password); err != nil {
		http.Error(w, "setup unavailable; reload to inspect", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"required": false})
}

// ValidateOwnerName checks an initial username before the installer writes any files.
func ValidateOwnerName(name string) error {
	if !usernamePattern.MatchString(name) {
		return errors.New("use a valid FACTORY_ADMIN_USERNAME (1 to 64 letters, numbers, underscores or dashes, starting with a letter or number)")
	}
	return nil
}

// SetupAccountFromEnvironment creates the first account from the environment.
// FACTORY_ADMIN_USERNAME with FACTORY_ADMIN_PASSWORD_FILE is the recommended
// form; FACTORY_ADMIN_PASSWORD holds the password in plain text instead, for
// local start-up. Once an account exists either form leaves it unchanged, so
// the variables may stay set across restarts. ADMIN_USERNAME with
// ADMIN_PASSWORD is a local-test shortcut that refuses to start when an
// account already exists. None ever resets a password.
func SetupAccountFromEnvironment(directory, principal string) error {
	username, passwordFile := os.Getenv("FACTORY_ADMIN_USERNAME"), os.Getenv("FACTORY_ADMIN_PASSWORD_FILE")
	plainPassword := os.Getenv("FACTORY_ADMIN_PASSWORD")
	hasPlainPassword := plainPassword != ""
	if username != "" || passwordFile != "" || hasPlainPassword {
		if os.Getenv("ADMIN_USERNAME") != "" || os.Getenv("ADMIN_PASSWORD") != "" {
			return errors.New("set FACTORY_ADMIN_USERNAME with FACTORY_ADMIN_PASSWORD_FILE or FACTORY_ADMIN_PASSWORD, or ADMIN_USERNAME and ADMIN_PASSWORD, not both")
		}
		if passwordFile != "" && hasPlainPassword {
			return errors.New("set FACTORY_ADMIN_PASSWORD_FILE or FACTORY_ADMIN_PASSWORD, not both")
		}
		if directory == "" || !usernamePattern.MatchString(username) || (!hasPlainPassword && !filepath.IsAbs(passwordFile)) {
			return errors.New("FACTORY_ADMIN_USERNAME needs a setup directory, a valid username, and FACTORY_ADMIN_PASSWORD_FILE as an absolute path or FACTORY_ADMIN_PASSWORD")
		}
		if _, err := os.Lstat(filepath.Join(directory, "web-passwords.json")); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return errors.New("setup unavailable")
		}
		password, source := plainPassword, "FACTORY_ADMIN_PASSWORD"
		if !hasPlainPassword {
			data, err := os.ReadFile(passwordFile)
			if err != nil {
				return errors.New("FACTORY_ADMIN_PASSWORD_FILE could not be read")
			}
			password, source = strings.TrimRight(string(data), "\r\n"), "FACTORY_ADMIN_PASSWORD_FILE"
		}
		if len(password) < 16 || len(password) > 1024 {
			return errors.New(source + " must hold a password of 16 to 1024 characters")
		}
		return createSetupAccount(directory, principal, username, password)
	}
	username, password := os.Getenv("ADMIN_USERNAME"), os.Getenv("ADMIN_PASSWORD")
	if username == "" && password == "" {
		return nil
	}
	if directory == "" || !usernamePattern.MatchString(username) || password == "" || len(password) > 1024 {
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
