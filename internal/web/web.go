// Package restweb serves the embedded, named-operator browser control plane.
package restweb

import (
	"crypto/rand"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/server"
)

//go:embed assets/*
var embedded embed.FS

const (
	cookieName      = "factory_operator_session"
	sessionTTL      = 8 * time.Hour
	maxLiveSessions = 1000
)

type session struct {
	principal restserver.Principal
	// username names the password account the session belongs to, if any.
	username string
	// credential fingerprints the account's password and state when the session began.
	credential string
	csrf       string
	expires    time.Time
	// enrollment is a two-step secret waiting for its first code.
	enrollment *enrollment
}

// errSignInRefused means the account changed while the sign-in was checked, so the sign-in must be repeated.
var errSignInRefused = errors.New("sign-in refused")

// Handler provides the UI and a narrow authenticated same-origin REST proxy.
type Handler struct {
	api           *restapi.Handler
	operatorID    string
	mu            sync.Mutex
	sessions      map[string]session
	now           func() time.Time
	passwords     *restserver.PasswordAccounts
	accounts      *restserver.AccountStore
	front         *LocalFront
	loginSlots    chan struct{}
	loginAttempts int
	loginWindow   time.Time
	limits        *signInLimits
	logf          func(format string, args ...any)
	// tickets are the sign-ins waiting for a two-step code, by cookie value.
	tickets map[string]*secondStepTicket
	// providers are the configured sign-in providers, in the order the sign-in page shows them.
	providers []*SignInProvider
	// flows are the provider round trips under way, by cookie value.
	flows map[string]*signInFlow
}

func New(api *restapi.Handler, operatorID string, passwords ...*restserver.PasswordAccounts) http.Handler {
	h := &Handler{api: api, operatorID: operatorID, sessions: make(map[string]session), tickets: make(map[string]*secondStepTicket), flows: make(map[string]*signInFlow), now: time.Now, loginSlots: make(chan struct{}, 2), limits: newSignInLimits(), logf: log.Printf}
	if len(passwords) > 0 {
		h.passwords = passwords[0]
	}
	return h
}

// NewWithSetup serves the UI for an installation that creates its account at
// first run. front, when not nil, is the trusted local web proxy. providers
// are the sign-in providers accounts may link.
func NewWithSetup(api *restapi.Handler, operatorID string, accounts *restserver.AccountStore, front *LocalFront, providers ...*SignInProvider) http.Handler {
	h := New(api, operatorID).(*Handler)
	h.accounts, h.front, h.providers = accounts, front, providers
	return h
}

// passwordLoginEnabled reports whether the sign-in form takes a username and password.
func (h *Handler) passwordLoginEnabled() bool {
	if h.accounts != nil {
		return h.accounts.Ready()
	}
	return h.passwordAccounts() != nil
}

// mustChangePassword reports whether the session must choose a new password before it can use anything else.
func (h *Handler) mustChangePassword(current session) bool {
	return h.accounts != nil && current.username != "" && h.accounts.MustChange(current.username)
}

// sessionReply is the status the UI reads after sign-in or on load. A session that must
// change its password gets only what it needs to do that.
// Both name the sign-in providers, so the sign-in page can offer them after sign-out.
func (h *Handler) sessionReply(current session) map[string]any {
	reply := map[string]any{"authenticated": true, "csrf": current.csrf, "role": current.principal.Role, "password_login": true, "must_change_password": true}
	if !h.mustChangePassword(current) {
		reply = map[string]any{"authenticated": true, "csrf": current.csrf, "role": current.principal.Role, "password_login": h.passwordLoginEnabled(), "must_change_password": false, "provider": h.api.ProviderBackend(), "execution_ready": h.api.CanExecute(), "repositories": h.api.Repositories(), "folder_projects": h.api.FolderProjectNames(), "agents": h.api.AgentChoices()}
	}
	if h.accounts != nil {
		reply["sign_in_providers"] = h.signInProviderNames()
	}
	return reply
}

func (h *Handler) passwordAccounts() *restserver.PasswordAccounts {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.passwords
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	open := h.front.opensWithoutSignIn(r)
	if open && r.URL.Path == "/ui/session" && r.Method == http.MethodGet && r.URL.RawQuery == "" {
		secureHeaders(w)
		current, ok := h.getSession(r)
		if !ok {
			var err error
			if current, err = h.startSession(w, restserver.Principal{ID: h.operatorID, Role: "operator"}, "", "", nil); err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "csrf": current.csrf, "role": current.principal.Role, "sign_in_off": true, "must_change_password": false, "provider": h.api.ProviderBackend(), "execution_ready": h.api.CanExecute(), "repositories": h.api.Repositories(), "folder_projects": h.api.FolderProjectNames(), "agents": h.api.AgentChoices()})
		return
	}
	if h.accounts != nil && !open {
		if !h.accounts.Ready() {
			secureHeaders(w)
			if r.URL.Path == "/ui/session" && r.Method == http.MethodGet {
				writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "password_login": true})
				return
			}
			if r.URL.Path == "/ui/login" || strings.HasPrefix(r.URL.Path, "/ui/api/") {
				http.Error(w, "complete first-run setup before signing in", http.StatusServiceUnavailable)
				return
			}
		}
	}
	secureHeaders(w)
	// A provider's callback carries its code and state in the query.
	if h.accounts != nil && !open && strings.HasPrefix(r.URL.Path, signInFlowPrefix) {
		h.serveProviderSignIn(w, r)
		return
	}
	if r.URL.RawQuery != "" && !(strings.HasPrefix(r.URL.Path, "/ui/api/") && r.Method == http.MethodGet) {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if r.URL.Path == "/ui/login" && r.Method == http.MethodPost {
		h.login(w, r)
		return
	}
	if r.URL.Path == "/ui/logout" && r.Method == http.MethodPost {
		h.logout(w, r)
		return
	}
	if h.accounts != nil && !open && r.URL.Path == loginCodePath && r.Method == http.MethodPost {
		h.loginCode(w, r)
		return
	}
	if h.accounts != nil && !open && (r.URL.Path == inviteCheckPath || r.URL.Path == inviteAcceptPath) {
		h.serveInviteRedeem(w, r)
		return
	}
	if h.accounts != nil && !open && isAccountPath(r.URL.Path) {
		h.serveAccounts(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/ui/api/") {
		h.proxy(w, r)
		return
	}
	if r.URL.Path == "/ui/login" || r.URL.Path == "/ui/logout" || r.URL.Path == loginCodePath {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if r.URL.Path == "/" || r.URL.Path == "/ui" || r.URL.Path == "/ui/" || r.URL.Path == invitePagePath {
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		// The app lives at /ui/, the manifest's scope, so browsers offer to install
		// it from there; the server's bare address sends people to it.
		if r.URL.Path != "/ui/" && r.URL.Path != invitePagePath {
			http.Redirect(w, r, "/ui/", http.StatusFound)
			return
		}
		h.asset(w, "assets/index.html")
		return
	}
	// The service worker lives at /ui/ so it can show notifications for the
	// whole dashboard, also when no Factory tab is open.
	if r.URL.Path == "/ui/sw.js" {
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		h.asset(w, "assets/sw.js")
		return
	}
	if strings.HasPrefix(r.URL.Path, "/ui/assets/") {
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		h.asset(w, "assets/"+strings.TrimPrefix(r.URL.Path, "/ui/assets/"))
		return
	}
	if r.URL.Path == "/ui/session" {
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		if current, ok := h.getSession(r); ok {
			writeJSON(w, http.StatusOK, h.sessionReply(current))
		} else {
			reply := map[string]any{"authenticated": false, "password_login": h.passwordLoginEnabled(), "execution_ready": h.api.CanExecute()}
			if h.accounts != nil {
				reply["sign_in_providers"] = h.signInProviderNames()
			}
			writeJSON(w, http.StatusOK, reply)
		}
		return
	}
	http.NotFound(w, r)
}

func secureHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	w.Header().Set("Cache-Control", "no-store")
}

func (h *Handler) asset(w http.ResponseWriter, name string) {
	file, err := fs.ReadFile(embedded, name)
	if err != nil {
		http.NotFound(w, nil)
		return
	}
	if strings.HasSuffix(name, ".css") {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	} else if strings.HasSuffix(name, ".js") {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	} else if strings.HasSuffix(name, ".png") {
		w.Header().Set("Content-Type", "image/png")
	} else if strings.HasSuffix(name, ".webmanifest") {
		w.Header().Set("Content-Type", "application/manifest+json")
	} else {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	}
	_, _ = w.Write(file)
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || !sameOrigin(r) || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}
	var principal restserver.Principal
	var username, credential string
	var stillValid func() bool
	var ok bool
	// Accounts apply to the sign-in form only when the dashboard is not open without sign-in.
	accountsActive := h.accounts != nil && !h.front.opensWithoutSignIn(r)
	if passwords := h.passwordAccounts(); accountsActive || passwords != nil {
		if len(r.Form) != 2 || len(r.Form["username"]) != 1 || len(r.Form["password"]) != 1 {
			http.Error(w, "invalid credentials", http.StatusUnauthorized)
			return
		}
		client, user, allowed := h.signInLock(w, r, r.Form.Get("username"))
		if !allowed {
			return
		}
		release, allowed := h.passwordCheckSlot(w)
		if !allowed {
			return
		}
		defer release()
		var account restserver.Account
		if accountsActive {
			account, ok = h.accounts.Authenticate(r.Form.Get("username"), r.Form.Get("password"))
			principal, username, credential = account.Principal, account.Username, account.Credential()
			stillValid = func() bool { return h.accounts.Current(account) }
		} else {
			principal, ok = passwords.Authenticate(r.Form.Get("username"), r.Form.Get("password"))
		}
		if !ok {
			h.signInFailed(client, user)
			http.Error(w, "invalid credentials", http.StatusUnauthorized)
			return
		}
		if account.NeedsSecondStep() {
			h.startSecondStep(w, r, account)
			return
		}
		defer h.signInSucceeded(client, user)
		h.rememberDevice(w, r.Form.Get("username"))
	} else {
		if len(r.Form) != 1 || len(r.Form["token"]) != 1 || r.Form.Get("token") == "" {
			http.Error(w, "invalid credentials", http.StatusUnauthorized)
			return
		}
		principal, ok = h.api.ResolveDashboardSubmitter(r.Form.Get("token"))
	}
	if !ok {
		if h.api.AuthenticateDashboardOperator(r.Form.Get("token")) && h.operatorID != "" {
			principal = restserver.Principal{ID: h.operatorID, Role: "operator"}
		} else {
			http.Error(w, "invalid credentials", http.StatusUnauthorized)
			return
		}
	}
	current, err := h.startSession(w, principal, username, credential, stillValid)
	if errors.Is(err, errSignInRefused) {
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, h.sessionReply(current))
}

// passwordCheckSlot applies the sign-in limits to any request that checks a password:
// 30 attempts a minute and 2 at once. When it refuses, it has already written the reply.
func (h *Handler) passwordCheckSlot(w http.ResponseWriter) (func(), bool) {
	h.mu.Lock()
	if h.now().Sub(h.loginWindow) >= time.Minute {
		h.loginWindow = h.now()
		h.loginAttempts = 0
	}
	allowed := h.loginAttempts < 30
	if allowed {
		h.loginAttempts++
	}
	h.mu.Unlock()
	if !allowed {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "try again later", http.StatusTooManyRequests)
		return nil, false
	}
	select {
	case h.loginSlots <- struct{}{}:
		return func() { <-h.loginSlots }, true
	default:
		http.Error(w, "try again later", http.StatusTooManyRequests)
		return nil, false
	}
}

// startSession records a new session for principal and sets its cookie. username and credential
// name the password account the session belongs to. stillValid, when set, is checked under the
// session lock, so a sign-in that raced with a change to its account is refused.
func (h *Handler) startSession(w http.ResponseWriter, principal restserver.Principal, username, credential string, stillValid func() bool) (session, error) {
	id, err := randomValue()
	if err != nil {
		return session{}, errors.New("session unavailable")
	}
	csrf, err := randomValue()
	if err != nil {
		return session{}, errors.New("session unavailable")
	}
	current := session{principal: principal, username: username, credential: credential, csrf: csrf, expires: h.now().Add(sessionTTL)}
	h.mu.Lock()
	h.purgeExpiredLocked()
	if len(h.sessions) >= maxLiveSessions {
		h.mu.Unlock()
		return session{}, errors.New("session capacity full")
	}
	if stillValid != nil && !stillValid() {
		h.mu.Unlock()
		return session{}, errSignInRefused
	}
	h.sessions[id] = current
	h.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: id, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, Expires: h.now().Add(sessionTTL), MaxAge: int(sessionTTL.Seconds())})
	return current, nil
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	current, ok := h.getSession(r)
	if !ok || !validCSRF(r, current) || !sameOrigin(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	cookie, _ := r.Cookie(cookieName)
	h.mu.Lock()
	delete(h.sessions, cookie.Value)
	h.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
}

func (h *Handler) proxy(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/ui/api/v1/operations" && (r.URL.RawQuery != "" || r.URL.ForceQuery) {
		http.NotFound(w, r)
		return
	}
	query, queryErr := url.ParseQuery(r.URL.RawQuery)
	queryAllowed := r.URL.RawQuery == "" || dashboardProxyQueryAllowed(r.URL.Path, r.Method)
	if r.URL.Path == "/ui/api/v1/threads" && r.URL.RawQuery != "" {
		queryAllowed = dashboardThreadListQueryAllowed(query)
	}
	if r.URL.Path == "/ui/api/v1/worker-sessions" && r.URL.RawQuery != "" {
		queryAllowed = dashboardWorkerSessionListQueryAllowed(query)
	}
	if r.URL.Path == "/ui/api/v1/notifications" && r.URL.RawQuery != "" {
		queryAllowed = notificationListQueryAllowed(query)
	}
	if r.URL.Path == "/ui/api/v1/templates" && r.URL.RawQuery != "" {
		queryAllowed = r.Method == http.MethodGet && templateListQueryAllowed(query)
	}
	if r.URL.Path == "/ui/api/v1/goals" && r.URL.RawQuery != "" {
		queryAllowed = r.Method == http.MethodGet && templateListQueryAllowed(query)
	}
	if r.URL.Path == "/ui/api/v1/digest" && r.URL.RawQuery != "" {
		queryAllowed = digestQueryAllowed(query)
	}
	if r.URL.EscapedPath() != r.URL.Path || queryErr != nil || !queryAllowed || strings.HasPrefix(r.URL.Path, "/ui/api/v1/threads/") && r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	current, ok := h.getSession(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if h.mustChangePassword(current) {
		writeAccountError(w, http.StatusForbidden, "password_change_required", "Choose a new password before using Factory.")
		return
	}
	path := "/" + strings.TrimPrefix(r.URL.Path, "/ui/api/")
	if current.principal.Role == "operator" {
		if r.URL.Path == "/ui/api/v1/threads" && r.URL.RawQuery != "" && !dashboardOperatorThreadListQueryAllowed(query) {
			http.NotFound(w, r)
			return
		}
		if !dashboardProxyAllowed(r.URL.Path, r.Method) {
			http.NotFound(w, r)
			return
		}
	} else if current.principal.Role == "submitter" {
		if r.URL.Path == "/ui/api/v1/threads" && r.URL.RawQuery != "" && !submitterThreadListQueryAllowed(query) {
			http.NotFound(w, r)
			return
		}
		if !submitterProxyAllowed(r.URL.Path, r.Method) {
			http.NotFound(w, r)
			return
		}
	} else {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		if !validCSRF(r, current) || !sameOrigin(r) {
			http.Error(w, "request rejected", http.StatusForbidden)
			return
		}
	}
	r.URL.Path = path
	r.URL.RawPath = ""
	if current.principal.Role == "operator" {
		h.api.ServeAsDashboardOperator(w, r)
	} else {
		h.api.ServeAsDashboardSubmitter(w, r, current.principal)
	}
}

// templateProxyAllowed lists the dashboard routes for request templates. The
// API enforces who may change a template; the proxy only shapes the routes.
func templateProxyAllowed(path, method string) bool {
	if path == "/ui/api/v1/templates" {
		return method == http.MethodGet || method == http.MethodPost
	}
	tail := strings.TrimPrefix(path, "/ui/api/v1/templates/")
	return tail != "" && !strings.Contains(tail, "/") && (method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete)
}

// goalProxyAllowed lists the dashboard routes for Goals. The API enforces who may
// read, edit or move a Goal; the proxy only shapes the routes.
func goalProxyAllowed(path, method string) bool {
	if path == "/ui/api/v1/goals" {
		return method == http.MethodGet || method == http.MethodPost
	}
	tail := strings.TrimPrefix(path, "/ui/api/v1/goals/")
	return tail != "" && !strings.Contains(tail, "/") && (method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete)
}

// templateListQueryAllowed accepts only one non-empty project filter.
func templateListQueryAllowed(query map[string][]string) bool {
	for key, values := range query {
		if key != "project" || len(values) != 1 || values[0] == "" {
			return false
		}
	}
	return true
}

// notebookProxyAllowed lists the dashboard routes for notebooks in the projects folder. The API
// checks each name and page; the proxy only shapes the routes.
func notebookProxyAllowed(path, method string) bool {
	if path == "/ui/api/v1/folder/notebooks" {
		return method == http.MethodGet || method == http.MethodPost
	}
	parts := strings.Split(strings.TrimPrefix(path, "/ui/api/v1/folder/notebooks/"), "/")
	switch {
	case len(parts) == 1 && parts[0] == "working":
		return method == http.MethodGet
	case len(parts) == 2 && parts[0] != "" && parts[1] == "pages":
		return method == http.MethodGet
	case len(parts) == 2 && parts[0] != "" && parts[1] == "download":
		return method == http.MethodGet
	case len(parts) == 3 && parts[0] != "" && parts[1] == "download" && strings.HasSuffix(parts[2], ".docx") && parts[2] != ".docx":
		return method == http.MethodGet
	case len(parts) == 2 && parts[0] != "" && parts[1] == "sources":
		return method == http.MethodGet || method == http.MethodPost
	case len(parts) == 3 && parts[0] != "" && parts[1] == "pages" && parts[2] != "":
		return method == http.MethodGet || method == http.MethodPut
	case len(parts) == 4 && parts[0] != "" && parts[1] == "pages" && parts[2] != "" && parts[3] == "history":
		return method == http.MethodGet
	case len(parts) == 5 && parts[0] != "" && parts[1] == "pages" && parts[2] != "" && parts[3] == "history" && parts[4] != "":
		return method == http.MethodGet
	case len(parts) == 6 && parts[0] != "" && parts[1] == "pages" && parts[2] != "" && parts[3] == "history" && parts[4] != "" && parts[5] == "restore":
		return method == http.MethodPost
	case len(parts) == 3 && parts[0] != "" && parts[1] == "results" && parts[2] != "":
		return method == http.MethodGet
	case len(parts) == 4 && parts[0] != "" && parts[1] == "results" && parts[2] != "" && (parts[3] == "keep" || parts[3] == "discard" || parts[3] == "restore-before" || parts[3] == "combine" || parts[3] == "choose"):
		return method == http.MethodPost
	}
	return false
}

// projectChecksProxyAllowed allows reading and saving one project's check preset.
func projectChecksProxyAllowed(path, method string) bool {
	rest, ok := strings.CutPrefix(path, "/ui/api/v1/projects/")
	if !ok {
		return false
	}
	alias, ok := strings.CutSuffix(rest, "/checks")
	return ok && alias != "" && !strings.Contains(alias, "/") && (method == http.MethodGet || method == http.MethodPut)
}

func dashboardProxyAllowed(path, method string) bool {
	if path == "/ui/api/v1/folder/notebooks" || strings.HasPrefix(path, "/ui/api/v1/folder/notebooks/") {
		return notebookProxyAllowed(path, method)
	}
	if strings.HasPrefix(path, "/ui/api/v1/projects/") {
		return projectChecksProxyAllowed(path, method)
	}
	if path == "/ui/api/v1/folder/projects" {
		return method == http.MethodGet
	}
	if path == "/ui/api/v1/folder/projects/refresh" || path == "/ui/api/v1/folder/projects/new" || strings.HasPrefix(path, "/ui/api/v1/folder/projects/") {
		return method == http.MethodPost
	}
	if strings.HasPrefix(path, "/ui/api/v1/folder/actions/") {
		return method == http.MethodGet
	}
	if path == "/ui/api/v1/templates" || strings.HasPrefix(path, "/ui/api/v1/templates/") {
		return templateProxyAllowed(path, method)
	}
	if path == "/ui/api/v1/github" || path == "/ui/api/v1/github/token" || path == "/ui/api/v1/github/projects" || strings.HasPrefix(path, "/ui/api/v1/github/projects/") {
		return githubDashboardProxyAllowed(path, method)
	}
	if path == "/ui/api/v1/goals" || strings.HasPrefix(path, "/ui/api/v1/goals/") {
		return goalProxyAllowed(path, method)
	}
	if path == "/ui/api/v1/harness" || path == "/ui/api/v1/phone-alerts" || path == "/ui/api/v1/browser-push" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if path == "/ui/api/v1/intake" {
		return method == http.MethodGet
	}
	if strings.HasPrefix(path, "/ui/api/v1/intake/") {
		return method == http.MethodPut && !strings.Contains(strings.TrimPrefix(path, "/ui/api/v1/intake/"), "/")
	}
	if path == "/ui/api/v1/threads" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if strings.HasPrefix(path, "/ui/api/v1/threads/") {
		parts := strings.Split(strings.TrimPrefix(path, "/ui/api/v1/threads/"), "/")
		return (len(parts) == 1 && parts[0] != "" && method == http.MethodGet) ||
			(len(parts) == 2 && parts[0] != "" && (parts[1] == "jobs" || parts[1] == "complete") && method == http.MethodPost) ||
			(len(parts) == 2 && parts[0] != "" && parts[1] == "goal" && method == http.MethodPut) ||
			(len(parts) == 2 && parts[0] != "" && (parts[1] == "owner" || parts[1] == "due-date") && method == http.MethodPut)
	}
	if path == "/ui/api/v1/jobs" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if path == "/ui/api/v1/worker-sessions" || path == "/ui/api/v1/operations" || path == "/ui/api/v1/digest" || path == "/ui/api/v1/people" {
		return method == http.MethodGet
	}
	if strings.HasPrefix(path, "/ui/api/v1/jobs/") {
		parts := strings.Split(strings.TrimPrefix(path, "/ui/api/v1/jobs/"), "/")
		if len(parts) == 1 && parts[0] != "" {
			return method == http.MethodGet
		}
		return len(parts) == 2 && parts[0] != "" && ((parts[1] == "history" || parts[1] == "events" || parts[1] == "download") && method == http.MethodGet || parts[1] == "cancel" && method == http.MethodPost)
	}
	if path == "/ui/api/v1/schedules" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if strings.HasPrefix(path, "/ui/api/v1/schedules/") {
		parts := strings.Split(strings.TrimPrefix(path, "/ui/api/v1/schedules/"), "/")
		if len(parts) == 1 && parts[0] != "" {
			return method == http.MethodGet || method == http.MethodPatch || method == http.MethodDelete
		}
		return len(parts) == 2 && parts[0] != "" && (parts[1] == "runs" && method == http.MethodGet || parts[1] == "run" && method == http.MethodPost)
	}
	return false
}

// digestQueryAllowed accepts one week_start and one tz value, each at most once.
func digestQueryAllowed(query map[string][]string) bool {
	for key, values := range query {
		if (key != "week_start" && key != "tz") || len(values) != 1 || values[0] == "" {
			return false
		}
	}
	return true
}

func notificationListQueryAllowed(query map[string][]string) bool {
	for key, values := range query {
		if (key != "limit" && key != "before") || len(values) != 1 || values[0] == "" {
			return false
		}
	}
	return true
}

func submitterProxyAllowed(path, method string) bool {
	if path == "/ui/api/v1/folder/notebooks" || strings.HasPrefix(path, "/ui/api/v1/folder/notebooks/") {
		return notebookProxyAllowed(path, method)
	}
	if path == "/ui/api/v1/templates" || strings.HasPrefix(path, "/ui/api/v1/templates/") {
		return templateProxyAllowed(path, method)
	}
	if path == "/ui/api/v1/threads" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if path == "/ui/api/v1/notifications" || path == "/ui/api/v1/digest" || path == "/ui/api/v1/people" {
		return method == http.MethodGet
	}
	if path == "/ui/api/v1/goals" || strings.HasPrefix(path, "/ui/api/v1/goals/") {
		return goalProxyAllowed(path, method)
	}
	if path == "/ui/api/v1/browser-push" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if strings.HasPrefix(path, "/ui/api/v1/threads/") {
		parts := strings.Split(strings.TrimPrefix(path, "/ui/api/v1/threads/"), "/")
		return len(parts) == 1 && parts[0] != "" && method == http.MethodGet ||
			len(parts) == 2 && parts[0] != "" && parts[1] == "jobs" && method == http.MethodPost ||
			len(parts) == 2 && parts[0] != "" && parts[1] == "goal" && method == http.MethodPut ||
			len(parts) == 2 && parts[0] != "" && (parts[1] == "owner" || parts[1] == "due-date") && method == http.MethodPut
	}
	if strings.HasPrefix(path, "/ui/api/v1/jobs/") {
		parts := strings.Split(strings.TrimPrefix(path, "/ui/api/v1/jobs/"), "/")
		if method == http.MethodPost {
			return len(parts) == 2 && parts[0] != "" && parts[1] == "cancel"
		}
		return method == http.MethodGet && (len(parts) == 1 && parts[0] != "" || len(parts) == 2 && parts[0] != "" && parts[1] == "download")
	}
	return false
}

func dashboardProxyQueryAllowed(path, method string) bool {
	if method != http.MethodGet {
		return false
	}
	if path == "/ui/api/v1/jobs" || path == "/ui/api/v1/threads" {
		return true
	}
	if path == "/ui/api/v1/notifications" {
		return true
	}
	if path == "/ui/api/v1/worker-sessions" {
		return true
	}
	if strings.HasPrefix(path, "/ui/api/v1/schedules/") {
		parts := strings.Split(strings.TrimPrefix(path, "/ui/api/v1/schedules/"), "/")
		return len(parts) == 2 && parts[0] != "" && parts[1] == "runs"
	}
	return false
}

func dashboardWorkerSessionListQueryAllowed(query map[string][]string) bool {
	for key, values := range query {
		if (key != "limit" && key != "before_created_at" && key != "before_id") || len(values) != 1 || values[0] == "" {
			return false
		}
	}
	_, hasCreatedAt := query["before_created_at"]
	_, hasID := query["before_id"]
	return hasCreatedAt == hasID
}

func dashboardThreadListQueryAllowed(query map[string][]string) bool {
	for key, values := range query {
		if (key != "limit" && key != "before_sequence" && key != "snapshot_sequence" && key != "cursor") || len(values) != 1 {
			return false
		}
	}
	return true
}

func submitterThreadListQueryAllowed(query map[string][]string) bool {
	for key, values := range query {
		if (key != "limit" && key != "cursor") || len(values) != 1 || values[0] == "" {
			return false
		}
	}
	return true
}

func dashboardOperatorThreadListQueryAllowed(query map[string][]string) bool {
	for key, values := range query {
		if (key != "limit" && key != "before_sequence" && key != "snapshot_sequence") || len(values) != 1 {
			return false
		}
	}
	return true
}

func (h *Handler) getSession(r *http.Request) (session, bool) {
	cookie, err := r.Cookie(cookieName)
	if err != nil || cookie.Value == "" {
		return session{}, false
	}
	h.mu.Lock()
	h.purgeExpiredLocked()
	current, ok := h.sessions[cookie.Value]
	h.mu.Unlock()
	if ok && current.username != "" && h.accounts != nil && !h.accounts.CredentialCurrent(current.username, current.credential) {
		h.endStaleSession(cookie.Value, current.credential)
		return session{}, false
	}
	return current, ok
}

// endStaleSession removes a session whose account was reset, removed or re-signed,
// unless it already moved to a newer credential.
func (h *Handler) endStaleSession(id, credential string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if current, ok := h.sessions[id]; ok && current.credential == credential {
		delete(h.sessions, id)
	}
}

func (h *Handler) purgeExpiredLocked() {
	now := h.now()
	for id, current := range h.sessions {
		if !now.Before(current.expires) {
			delete(h.sessions, id)
		}
	}
}

func validCSRF(r *http.Request, current session) bool {
	return r.Header.Get("X-CSRF-Token") != "" && r.Header.Get("X-CSRF-Token") == current.csrf
}

func sameOrigin(r *http.Request) bool {
	return r.Header.Get("Origin") == "https://"+r.Host
}

func randomValue() (string, error) {
	var value [32]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value[:]), nil
}

func methodNotAllowed(w http.ResponseWriter, method string) {
	w.Header().Set("Allow", method)
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// githubDashboardProxyAllowed lists the operator's GitHub connection calls.
func githubDashboardProxyAllowed(path, method string) bool {
	switch {
	case path == "/ui/api/v1/github":
		return method == http.MethodGet || method == http.MethodDelete
	case path == "/ui/api/v1/github/token" || path == "/ui/api/v1/github/projects":
		return method == http.MethodPost
	case strings.HasPrefix(path, "/ui/api/v1/github/projects/"):
		return method == http.MethodDelete
	}
	return false
}
