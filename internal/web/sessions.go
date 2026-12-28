package restweb

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/server"
)

const (
	cookieName      = "factory_operator_session"
	sessionTTL      = 8 * time.Hour
	maxLiveSessions = 1000
	// streamSessionRead is how often an open stream reads its session from the store.
	streamSessionRead = 2 * time.Second
)

// signInKind says what a person signed in with, and so what ends the session when it changes.
type signInKind string

const (
	signInAccount  signInKind = "account"  // an account in the setup directory
	signInPassword signInKind = "password" // an account in the server's password file
	signInToken    signInKind = "token"    // an API token
	signInOff      signInKind = "off"      // no sign-in, on the same computer only
)

// completedSignIn is a completed sign-in that earns a session.
type completedSignIn struct {
	kind      signInKind
	principal restserver.Principal
	// username names the password account, if any.
	username string
	// credential fingerprints the account's password and state, or the token.
	credential     string
	provider, link string
}

func accountSignIn(account restserver.Account) completedSignIn {
	return completedSignIn{kind: signInAccount, provider: account.Provider, link: account.Link, principal: account.Principal, username: account.Username, credential: account.Credential()}
}

// session is a completedSignIn that a request's cookie proved.
type session struct {
	completedSignIn
	// local means this process holds the session, not the durable store.
	service string
	local   bool
	hash    string
	csrf    string
}

var (
	// errSignInRefused means the account changed while the sign-in was checked, so the sign-in must be repeated.
	errSignInRefused = errors.New("sign-in refused")
	errNoSession     = errors.New("not signed in")
	// errSessionsUnavailable means nobody can tell whether the request is signed in, so it is refused.
	errSessionsUnavailable = errors.New("sign-in state is unavailable, try again")
)

func (h *Handler) teamFingerprint() string {
	p := h.signInProvider(teamProvider)
	if p == nil || p.team == nil {
		return ""
	}
	return sessionHash(p.team.config.Issuer + "\x00" + p.team.config.ClientID)
}

// KeepSessions stores sign-ins in store, so they survive a restart. Without it they live in process memory.
func (h *Handler) KeepSessions(store restjobs.DashboardSessionStore) error {
	for _, name := range []string{"google", "github", teamProvider} {
		allowed := ""
		if name == teamProvider {
			allowed = h.teamFingerprint()
		} else if h.signInProvider(name) != nil {
			allowed = "enabled"
		}
		if err := store.SetDashboardLink(context.Background(), name, "", allowed); err != nil {
			return errSessionsUnavailable
		}
	}
	h.sessions = store
	h.bindIdentityChanges()
	return nil
}

func (h *Handler) bindIdentityChanges() {
	if h.accounts != nil {
		h.accounts.OnIdentityChange(func(provider, username, link string) error {
			return h.sessions.SetDashboardLink(context.Background(), provider, username, link)
		})
	}
}

// sessionHash is what a store keeps of a session token. The token is 256 random
// bits, so a plain hash cannot be reversed by guessing.
func sessionHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// sessionMAC derives a value only the holder of the session token can produce.
func sessionMAC(token, label, value string) []byte {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(label + "\x00" + value))
	return mac.Sum(nil)
}

// sessionCSRF is derived, not stored: an open tab keeps working after a restart,
// and a copy of the database does not reveal it.
func sessionCSRF(token string) string {
	return base64.RawURLEncoding.EncodeToString(sessionMAC(token, "csrf", ""))
}

// tokenCredential keys an API token's fingerprint with the session token, so a
// copy of the database cannot be used to guess a weak API token.
func tokenCredential(token, fingerprint string) string {
	return hex.EncodeToString(sessionMAC(token, "credential", fingerprint))
}

// startSession records a new session and sets its cookie. stillValid, when set, is checked
// just before the session is recorded, so a sign-in that raced with a change to its account is
// refused. A change after that check ends the session on its next request.
func (h *Handler) startSession(w http.ResponseWriter, r *http.Request, signedIn completedSignIn, stillValid func() bool) (session, error) {
	token, err := randomValue()
	if err != nil {
		return session{}, errors.New("session unavailable")
	}
	if signedIn.kind == signInToken {
		signedIn.credential = tokenCredential(token, signedIn.credential)
	}
	if stillValid != nil && !stillValid() {
		return session{}, errSignInRefused
	}
	current := session{completedSignIn: signedIn, hash: sessionHash(token), csrf: sessionCSRF(token)}
	// Store the service binding with the sign-in kind, independent of
	// password and two-step changes that rotate the account credential.
	kind := string(signedIn.kind)
	if signedIn.provider == teamProvider {
		current.service = h.teamFingerprint()
		if current.service == "" {
			return session{}, errSignInRefused
		}
		kind += ":" + current.service
	}
	store := h.sessions
	if signedIn.kind == signInOff {
		store = h.localSessions
	}
	now := h.now()
	err = store.CreateDashboardSession(r.Context(), restjobs.DashboardSession{TokenHash: current.hash, Provider: signedIn.provider, Link: signedIn.link, Kind: kind, PrincipalID: signedIn.principal.ID, Role: signedIn.principal.Role, Username: signedIn.username, Credential: signedIn.credential, ExpiresAt: now.Add(sessionTTL)}, now, maxLiveSessions)
	if errors.Is(err, restjobs.ErrDashboardSessionsFull) {
		return session{}, errors.New("session capacity full")
	}
	if err != nil {
		return session{}, errors.New("session unavailable")
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, Expires: now.Add(sessionTTL), MaxAge: int(sessionTTL.Seconds())})
	return current, nil
}

// getSession returns the request's session, errNoSession, or errSessionsUnavailable.
func (h *Handler) getSession(r *http.Request) (session, error) {
	cookie, err := r.Cookie(cookieName)
	if err != nil || cookie.Value == "" {
		return session{}, errNoSession
	}
	return h.sessionFor(r.Context(), cookie.Value)
}

func (h *Handler) sessionFor(ctx context.Context, token string) (session, error) {
	hash, now := sessionHash(token), h.now()
	stored, err := h.localSessions.DashboardSession(ctx, hash, now)
	local := err == nil
	if !local {
		stored, err = h.sessions.DashboardSession(ctx, hash, now)
	}
	if errors.Is(err, restjobs.ErrNotFound) {
		return session{}, errNoSession
	}
	if err != nil {
		return session{}, errSessionsUnavailable
	}
	kind, service, _ := strings.Cut(stored.Kind, ":")
	current := session{
		service:         service,
		completedSignIn: completedSignIn{kind: signInKind(kind), provider: stored.Provider, principal: restserver.Principal{ID: stored.PrincipalID, Role: stored.Role}, username: stored.Username, credential: stored.Credential},
		local:           local,
		hash:            hash,
		csrf:            sessionCSRF(token),
	}
	if !h.stillSignedIn(token, current) {
		// Unless it already moved to a newer credential, the session is over.
		h.endSession(ctx, hash, current.credential)
		return session{}, errNoSession
	}
	return current, nil
}

// stillSignedIn checks the account, password file or token behind a session on every request, so a
// reset, a removal or a changed file ends it, also when that happened while the Controller was down.
func (h *Handler) stillSignedIn(token string, signedIn session) bool {
	switch signedIn.kind {
	case signInOff:
		// Never stored, so one from the database was not issued here.
		return signedIn.local
	case signInAccount:
		if h.accounts == nil || !h.accounts.CredentialCurrent(signedIn.username, signedIn.credential) {
			return false
		}
		if signedIn.provider == teamProvider {
			return signedIn.service != "" && signedIn.service == h.teamFingerprint()
		}
		return signedIn.provider == "" || h.signInProvider(signedIn.provider) != nil
	case signInPassword:
		return h.passwordAccounts().CredentialCurrent(signedIn.username, signedIn.credential)
	case signInToken:
		fingerprint, ok := h.api.DashboardTokenFingerprint(signedIn.principal)
		return ok && hmac.Equal([]byte(tokenCredential(token, fingerprint)), []byte(signedIn.credential))
	}
	return false
}

// streamCheck tells a long stream whether the session that opened it, current, may still use Factory.
// The stream asks about once a second. A change to the account or token is seen at once; the store is
// read only every streamSessionRead, which is how soon a sign-out ends the stream.
func (h *Handler) streamCheck(ctx context.Context, token string, current session) func() bool {
	read := h.now()
	return func() bool {
		if h.now().Sub(read) >= streamSessionRead || !h.stillSignedIn(token, current) {
			stored, err := h.sessionFor(ctx, token)
			if err != nil {
				return false
			}
			current, read = stored, h.now()
		}
		return !h.mustChangePassword(current)
	}
}

// endSession ends one session. A non-empty credential ends it only while it still has that credential.
func (h *Handler) endSession(ctx context.Context, hash, credential string) error {
	h.mu.Lock()
	delete(h.enrollments, hash)
	delete(h.startingPasswords, hash)
	h.mu.Unlock()
	// The browser going away must not keep a session alive.
	ctx = context.WithoutCancel(ctx)
	err := h.localSessions.EndDashboardSession(ctx, hash, credential)
	if h.sessions != h.localSessions {
		err = errors.Join(err, h.sessions.EndDashboardSession(ctx, hash, credential))
	}
	if err != nil {
		h.logf("a dashboard session could not be ended: %v", err)
	}
	return err
}

// endSessions ends every session of the account username. If the store cannot be
// changed, the account's new credential still ends them on their next request.
func (h *Handler) endSessions(r *http.Request, username string) {
	if err := h.sessions.EndDashboardSessions(context.WithoutCancel(r.Context()), username); err != nil {
		h.logf("dashboard sessions of account %s could not be ended now and end on their next request: %v", h.accountDigest(username), err)
	}
}

// moveSessionToCredential gives this session the account's new credential after a change to its
// password or two-step sign-in. The account's other sessions keep the old one and end on their next request.
func (h *Handler) moveSessionToCredential(r *http.Request, current session, credential string) {
	if err := h.sessions.MoveDashboardSession(context.WithoutCancel(r.Context()), current.hash, current.username, credential); err != nil {
		h.logf("a dashboard session could not be kept after an account change and ends: %v", err)
	}
}

// writeSessionError answers a request without a usable session.
func writeSessionError(w http.ResponseWriter, err error) {
	if errors.Is(err, errSessionsUnavailable) {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

func validCSRF(r *http.Request, current session) bool {
	return hmac.Equal([]byte(r.Header.Get("X-CSRF-Token")), []byte(current.csrf))
}

// memorySessions keeps sessions in process memory: all of them when the job store
// is not durable, and always the ones opened without sign-in.
type memorySessions struct {
	mu    sync.Mutex
	live  map[string]restjobs.DashboardSession
	links map[[2]string]string
	next  int64
}

func newMemorySessions() *memorySessions {
	return &memorySessions{links: make(map[[2]string]string), live: make(map[string]restjobs.DashboardSession)}
}

func (m *memorySessions) purgeLocked(now time.Time) {
	for hash, current := range m.live {
		if !now.Before(current.ExpiresAt) {
			delete(m.live, hash)
		}
	}
}

func (m *memorySessions) SetDashboardLink(_ context.Context, provider, username, link string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	previous := m.links[[2]string{provider, username}]
	m.links[[2]string{provider, username}] = link
	for hash, s := range m.live {
		if s.Provider == provider && (username == s.Username || username == "" && (link == "" || previous != link)) {
			delete(m.live, hash)
		}
	}
	return nil
}

func (m *memorySessions) CreateDashboardSession(_ context.Context, session restjobs.DashboardSession, now time.Time, limit int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.purgeLocked(now)
	if session.Provider != "" {
		provider, configured := m.links[[2]string{session.Provider, ""}]
		link, changed := m.links[[2]string{session.Provider, session.Username}]
		if session.Link == "" || configured && provider == "" || !session.MatchesProvider(provider) || changed && link != session.Link {
			return errSignInRefused
		}
	}
	var oldest restjobs.DashboardSession
	count := 0
	for _, s := range m.live {
		if s.PrincipalID == session.PrincipalID {
			count++
			if count == 1 || s.CreatedOrder < oldest.CreatedOrder {
				oldest = s
			}
		}
	}
	if count >= restjobs.MaxSessionsPerPrincipal {
		delete(m.live, oldest.TokenHash)
	}
	if len(m.live) >= limit {
		return restjobs.ErrDashboardSessionsFull
	}
	m.next++
	session.CreatedOrder = m.next
	m.live[session.TokenHash] = session
	return nil
}

func (m *memorySessions) DashboardSession(_ context.Context, hash string, now time.Time) (restjobs.DashboardSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.purgeLocked(now)
	current, ok := m.live[hash]
	if !ok || !current.MatchesProvider(m.links[[2]string{current.Provider, ""}]) {
		return restjobs.DashboardSession{}, restjobs.ErrNotFound
	}
	return current, nil
}

func (m *memorySessions) MoveDashboardSession(_ context.Context, hash, username, credential string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if current, ok := m.live[hash]; ok && current.Username == username {
		current.Credential = credential
		m.live[hash] = current
	}
	return nil
}

func (m *memorySessions) EndDashboardSession(_ context.Context, hash, credential string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if current, ok := m.live[hash]; ok && (credential == "" || current.Credential == credential) {
		delete(m.live, hash)
	}
	return nil
}

func (m *memorySessions) EndDashboardSessions(_ context.Context, username string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for hash, current := range m.live {
		if current.Username == username {
			delete(m.live, hash)
		}
	}
	return nil
}
