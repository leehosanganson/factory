// Package restweb serves the embedded, named-operator browser control plane.
package restweb

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/server"
)

// Handler provides the UI and a narrow authenticated same-origin REST proxy.
type Handler struct {
	// dashboard holds the built dashboard under assets/.
	dashboard  fs.FS
	api        *restapi.Handler
	operatorID string
	mu         sync.Mutex
	// sessions holds the sign-ins; localSessions holds the ones opened without sign-in, which are never stored.
	sessions      restjobs.DashboardSessionStore
	localSessions *memorySessions
	// enrollments are new two-step secrets waiting for their first code, by session.
	enrollments map[string]enrollment
	// startingPasswords says until when a session that began with a starting password need not type it again.
	startingPasswords map[string]time.Time
	now               func() time.Time
	passwords         *restserver.PasswordAccounts
	accounts          *restserver.AccountStore
	front             *LocalFront
	loginSlots        chan struct{}
	loginAttempts     int
	loginWindow       time.Time
	limits            *signInLimits
	logf              func(format string, args ...any)
	// tickets are the sign-ins waiting for a two-step code, by cookie value.
	tickets map[string]*secondStepTicket
	// providers are the configured sign-in providers, in the order the sign-in page shows them.
	providers []*SignInProvider
	// flows are the provider round trips under way, by cookie value.
	flows map[string]*signInFlow
	// agentKeys are the keys of people's connected agents. It is nil when the store cannot keep them.
	agentKeys restjobs.AgentKeyStore
	// agentCalls counts the calls of each connected agent in the current minute, by key id.
	agentCalls  map[string]int
	agentMinute time.Time
}

func New(api *restapi.Handler, operatorID string, passwords ...*restserver.PasswordAccounts) *Handler {
	memory := newMemorySessions()
	h := &Handler{dashboard: embedded, api: api, operatorID: operatorID, sessions: memory, localSessions: memory, enrollments: make(map[string]enrollment), startingPasswords: make(map[string]time.Time), tickets: make(map[string]*secondStepTicket), flows: make(map[string]*signInFlow), now: time.Now, loginSlots: make(chan struct{}, 2), limits: newSignInLimits(), logf: log.Printf}
	if len(passwords) > 0 {
		h.passwords = passwords[0]
		if h.passwords != nil {
			h.passwords.OnAgentNames(h.agentLabels)
		}
	}
	return h
}

// NewWithSetup serves the UI for an installation that creates its account at
// first run. front, when not nil, is the trusted local web proxy. providers
// are the sign-in providers accounts may link.
func NewWithSetup(api *restapi.Handler, operatorID string, accounts *restserver.AccountStore, front *LocalFront, providers ...*SignInProvider) *Handler {
	h := New(api, operatorID)
	h.accounts, h.front, h.providers = accounts, front, providers
	h.localSessions.links[[2]string{teamProvider, ""}] = h.teamFingerprint()
	h.bindIdentityChanges()
	if accounts != nil {
		accounts.BindSignInService(h.teamFingerprint())
		accounts.OnAgentNames(h.agentLabels)
	}
	return h
}

// agentLabels are the agent names people see, which nobody may take as their own.
func (h *Handler) agentLabels() []string {
	labels := []string{}
	for _, agent := range h.api.AgentChoices() {
		labels = append(labels, agent.Label)
	}
	return labels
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
func (h *Handler) sessionReply(current session) (map[string]any, error) {
	reply := map[string]any{"authenticated": true, "csrf": current.csrf, "role": current.principal.Role, "password_login": true, "must_change_password": true}
	if !h.mustChangePassword(current) {
		projects, folder, limited, err := h.api.ProjectNames(current.principal)
		if err != nil {
			return nil, errSessionsUnavailable
		}
		reply = map[string]any{"authenticated": true, "csrf": current.csrf, "role": current.principal.Role, "password_login": h.passwordLoginEnabled(), "must_change_password": false, "provider": h.api.ProviderBackend(), "execution_ready": h.api.AcceptsWork(), "repositories": projects, "folder_projects": folder, "limited_projects": limited, "agents": h.api.AgentChoices()}
		if name := h.ownName(current); name != "" {
			reply["account_name"] = name
		}
		if h.accounts != nil && current.username != "" {
			reply["can_invite"] = h.accounts.CanInvite(current.username)
		}
		if change := h.passwordChange(current); change != "" {
			reply["password_change"] = change
		}
	} else if h.knowsStartingPassword(current) {
		reply["starting_password_known"] = true
	}
	// The page needs to know who this is before it shows anything: text left unsent in the browser may be another person's.
	reply["principal_id"] = current.principal.ID
	if h.accounts != nil {
		h.addSignInProviders(reply)
		if email := h.accounts.Email(current.username); email != "" {
			reply["email"] = email
		}
	}
	return reply, nil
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
		current, err := h.getSession(r)
		if errors.Is(err, errNoSession) {
			current, err = h.startSession(w, r, completedSignIn{kind: signInOff, principal: restserver.Principal{ID: h.operatorID, Role: "operator"}}, nil)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		projects, folder, limited, err := h.api.ProjectNames(current.principal)
		if err != nil {
			http.Error(w, errSessionsUnavailable.Error(), http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "csrf": current.csrf, "role": current.principal.Role, "sign_in_off": true, "principal_id": current.principal.ID, "must_change_password": false, "provider": h.api.ProviderBackend(), "execution_ready": h.api.AcceptsWork(), "repositories": projects, "folder_projects": folder, "limited_projects": limited, "agents": h.api.AgentChoices()})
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
	// Deleting an event is the one change that carries a query. The proxy checks the names in it.
	mayQuery := strings.HasPrefix(r.URL.Path, "/ui/api/") && r.Method == http.MethodGet ||
		strings.HasPrefix(r.URL.Path, "/ui/api/v1/events/") && r.Method == http.MethodDelete
	if r.URL.RawQuery != "" && !mayQuery {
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
	if r.URL.Path == agentsPath || r.URL.Path == agentRemovePath {
		h.serveAgents(w, r)
		return
	}
	if r.URL.Path == agentMCPPath {
		h.serveAgentMCP(w, r)
		return
	}
	if !open && (h.accounts != nil && isAccountPath(r.URL.Path) || r.URL.Path == accountNamePath && h.passwordAccounts() != nil) {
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
		current, err := h.getSession(r)
		var reply map[string]any
		if err == nil {
			reply, err = h.sessionReply(current)
		}
		if errors.Is(err, errSessionsUnavailable) {
			// Never "signed out": an open page would drop its unsent text.
			writeSessionError(w, err)
			return
		}
		if err == nil {
			writeJSON(w, http.StatusOK, reply)
		} else {
			reply = map[string]any{"authenticated": false, "password_login": h.passwordLoginEnabled(), "execution_ready": h.api.AcceptsWork()}
			if h.accounts != nil {
				h.addSignInProviders(reply)
			}
			writeJSON(w, http.StatusOK, reply)
		}
		return
	}
	http.NotFound(w, r)
}

func secureHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	w.Header().Set("Cache-Control", "no-store")
}

func (h *Handler) asset(w http.ResponseWriter, name string) {
	file, err := fs.ReadFile(h.dashboard, name)
	if errors.Is(err, fs.ErrNotExist) && name == "assets/index.html" {
		http.Error(w, "This Factory was built without its dashboard.\nIn Factory's source folder, run: make frontend-build\nThen build Factory again with: make build", http.StatusServiceUnavailable)
		return
	}
	// README.md only keeps the folder in Git.
	if err != nil || name == "assets/README.md" {
		http.NotFound(w, nil)
		return
	}
	if strings.HasSuffix(name, ".css") {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	} else if strings.HasSuffix(name, ".js") {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	} else if strings.HasSuffix(name, ".woff2") {
		w.Header().Set("Content-Type", "font/woff2")
	} else if strings.HasSuffix(name, ".txt") {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	} else if strings.HasSuffix(name, ".svg") {
		w.Header().Set("Content-Type", "image/svg+xml")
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
	signedIn := completedSignIn{kind: signInToken}
	var stillValid func() bool
	var ok bool
	// Accounts apply to the sign-in form only when the dashboard is not open without sign-in.
	accountsActive := h.accounts != nil && !h.front.opensWithoutSignIn(r)
	if passwords := h.passwordAccounts(); accountsActive || passwords != nil {
		if len(r.Form) != 2 || len(r.Form["username"]) != 1 || len(r.Form["password"]) != 1 {
			http.Error(w, "invalid credentials", http.StatusUnauthorized)
			return
		}
		username := r.Form.Get("username")
		if accountsActive {
			username = h.accounts.LoginName(username)
		}
		client, user, allowed := h.signInLock(w, r, username)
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
			signedIn = accountSignIn(account)
			stillValid = func() bool { return h.accounts.Current(account) }
		} else {
			signedIn.kind, signedIn.username = signInPassword, r.Form.Get("username")
			signedIn.principal, ok = passwords.Authenticate(signedIn.username, r.Form.Get("password"))
			signedIn.credential = passwords.Credential(signedIn.username)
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
		h.rememberDevice(w, signedIn.username)
	} else {
		if len(r.Form) != 1 || len(r.Form["token"]) != 1 || r.Form.Get("token") == "" {
			http.Error(w, "invalid credentials", http.StatusUnauthorized)
			return
		}
		signedIn.principal, ok = h.api.ResolveDashboardSubmitter(r.Form.Get("token"))
	}
	if !ok {
		if h.api.AuthenticateDashboardOperator(r.Form.Get("token")) && h.operatorID != "" {
			signedIn.principal = restserver.Principal{ID: h.operatorID, Role: "operator"}
		} else {
			http.Error(w, "invalid credentials", http.StatusUnauthorized)
			return
		}
	}
	if signedIn.kind == signInToken {
		signedIn.credential, _ = h.api.DashboardTokenFingerprint(signedIn.principal)
	}
	current, err := h.startSession(w, r, signedIn, stillValid)
	if errors.Is(err, errSignInRefused) {
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if signedIn.kind == signInAccount {
		h.rememberStartingPassword(current)
	}
	reply, err := h.sessionReply(current)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, reply)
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

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	current, err := h.getSession(r)
	if err == nil && (!validCSRF(r, current) || !sameOrigin(r)) {
		err = errNoSession
	}
	if err != nil {
		writeSessionError(w, err)
		return
	}
	// The cookie stays when the session could not be ended, so signing out can be tried again.
	if h.endSession(r.Context(), current.hash, "") != nil {
		writeSessionError(w, errSessionsUnavailable)
		return
	}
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
	picture := r.URL.Path == "/ui/api/picture"
	if picture {
		queryAllowed = r.Method == http.MethodGet && len(query) == 1 && len(query["url"]) == 1
	}
	if r.URL.Path == "/ui/api/v1/threads" && r.URL.RawQuery != "" {
		queryAllowed = dashboardThreadListQueryAllowed(query)
	}
	if r.URL.Path == "/ui/api/v1/worker-sessions" && r.URL.RawQuery != "" {
		queryAllowed = dashboardWorkerSessionListQueryAllowed(query)
	}
	if r.URL.Path == "/ui/api/v1/notifications" && r.URL.RawQuery != "" {
		queryAllowed = notificationListQueryAllowed(query)
	}
	if strings.HasPrefix(r.URL.Path, "/ui/api/v1/projects/") && strings.HasSuffix(r.URL.Path, "/github-issues") && r.URL.RawQuery != "" {
		queryAllowed = r.Method == http.MethodGet && len(query) == 1 && len(query["page"]) == 1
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
	if r.URL.Path == "/ui/api/v1/assets" && r.URL.RawQuery != "" {
		queryAllowed = r.Method == http.MethodGet && len(query) == 1 && (len(query["project"]) == 1 || len(query["ids"]) == 1 || len(query["links"]) == 1 || len(query["linked_from"]) == 1)
	}
	if isJobFilesPath(r.URL.Path) && r.URL.RawQuery != "" {
		queryAllowed = r.Method == http.MethodGet && jobFilesQueryAllowed(query)
	}
	if apiPath, ok := strings.CutPrefix(r.URL.Path, "/ui/api"); ok && r.URL.RawQuery != "" && restapi.NotebookRouteAllowed(apiPath, r.Method) {
		queryAllowed = restapi.NotebookRouteQueryAllowed(apiPath, r.Method, query)
	}
	if r.URL.RawQuery != "" && calendarQueryAllowed(r.URL.Path, r.Method, query) {
		queryAllowed = true
	}
	if strings.HasPrefix(r.URL.Path, "/ui/api/v1/threads/") && r.URL.RawQuery != "" {
		queryAllowed = r.Method == http.MethodGet && restapi.IsEntriesPath(strings.TrimPrefix(r.URL.Path, "/ui/api"))
	}
	if !restapi.PathEncodingAllowed(r.URL) || queryErr != nil || !queryAllowed {
		http.NotFound(w, r)
		return
	}
	current, err := h.getSession(r)
	if err != nil {
		writeSessionError(w, err)
		return
	}
	if h.mustChangePassword(current) {
		writeAccountError(w, http.StatusForbidden, "password_change_required", "Choose a new password before using Factory.")
		return
	}
	if picture {
		// No project check: this route sends no GitHub credentials and only fetches public pictures.
		serveRemotePicture(w, r, query.Get("url"))
		return
	}
	path := "/" + strings.TrimPrefix(r.URL.Path, "/ui/api/")
	threadListQueryAllowed := submitterThreadListQueryAllowed
	if current.principal.Role == "operator" {
		threadListQueryAllowed = dashboardOperatorThreadListQueryAllowed
	}
	if !restapi.DashboardRouteAllowed(current.principal.Role, path, r.Method) || path == "/v1/threads" && r.URL.RawQuery != "" && !threadListQueryAllowed(query) {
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
	// A long stream ends when its session is signed out, expires, loses its account or must choose a new password.
	token := "" // Without a cookie the check finds no session and ends the stream.
	if cookie, err := r.Cookie(cookieName); err == nil {
		token = cookie.Value
	}
	r = r.WithContext(restapi.WithSessionCheck(r.Context(), h.streamCheck(r.Context(), token, current)))
	if current.principal.Role == "operator" {
		h.api.ServeAsDashboardOperator(w, r)
	} else {
		h.api.ServeAsDashboardSubmitter(w, r, current.principal)
	}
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

// isJobFilesPath reports whether path previews a file of a finished Job's change.
func isJobFilesPath(path string) bool {
	rest, ok := strings.CutPrefix(path, "/ui/api/v1/jobs/")
	id, isFiles := strings.CutSuffix(rest, "/files")
	return ok && isFiles && id != "" && !strings.Contains(id, "/")
}

// jobFilesQueryAllowed accepts the path of one file, and view=page to get it as
// a page for the preview frame.
func jobFilesQueryAllowed(query map[string][]string) bool {
	for key, values := range query {
		if (key != "path" && key != "view") || len(values) != 1 || (key == "view" && values[0] != "page") {
			return false
		}
	}
	return query["path"] != nil && query["path"][0] != ""
}

// digestQueryAllowed accepts one week_start, one tz and one notebooks value, each at most once.
func digestQueryAllowed(query map[string][]string) bool {
	for key, values := range query {
		if (key != "week_start" && key != "tz" && key != "notebooks") || len(values) != 1 || values[0] == "" {
			return false
		}
	}
	return true
}

// calendarQueryAllowed accepts the range of the calendar, and the revision of an event or a day of it that is deleted.
func calendarQueryAllowed(path, method string, query map[string][]string) bool {
	names := []string{"from", "to", "time_zone"}
	if strings.HasPrefix(path, "/ui/api/v1/events/") {
		if method != http.MethodDelete {
			return false
		}
		names = []string{"revision"}
	} else if path != "/ui/api/v1/calendar" || method != http.MethodGet {
		return false
	}
	for key, values := range query {
		if !slices.Contains(names, key) || len(values) != 1 || values[0] == "" {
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
		if (key != "limit" && key != "before_sequence" && key != "snapshot_sequence" && key != "cursor" && key != "scope") || len(values) != 1 {
			return false
		}
	}
	return true
}

func submitterThreadListQueryAllowed(query map[string][]string) bool {
	for key, values := range query {
		if (key != "limit" && key != "cursor" && key != "scope") || len(values) != 1 || values[0] == "" {
			return false
		}
		if key == "scope" && values[0] != "project" {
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
