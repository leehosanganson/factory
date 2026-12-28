package restweb

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	restserver "github.com/leehosanganson/factory/internal/server"
	"golang.org/x/oauth2"
)

const (
	signInFlowPrefix = "/ui/sign-in/"
	// signInFlowCookieName keys the server-side record of a provider round trip.
	signInFlowCookieName = "factory_sign_in_flow"
	signInFlowTTL        = 10 * time.Minute
	// maxSignInFlows bounds the waiting flows. Plain sign-ins, which anyone can
	// start, may fill only maxPlainSignInFlows of it, so links and invite
	// accepts always have room.
	maxSignInFlows      = 1000
	maxPlainSignInFlows = 900
	// signInStartLimit is how many provider sign-ins one client may start before it must wait.
	signInStartLimit  = 20
	accountSignInPath = "/ui/api/v1/account/sign-in"
	accountLinkPath   = "/ui/api/v1/account/sign-in/link"
	accountUnlinkPath = "/ui/api/v1/account/sign-in/unlink"
)

type flowPurpose string

const (
	purposeSignIn flowPurpose = "sign-in"
	purposeLink   flowPurpose = "link"
	purposeInvite flowPurpose = "invite"
)

// signInFlow is one round trip to a sign-in provider. It lives on the server,
// keyed by an HttpOnly cookie, for signInFlowTTL, and is taken out on the first
// callback, so it works once. It is bound to what started it: a sign-in, a link
// for one signed-in session whose password was just checked, or one invite and
// the name and username chosen for it.
type signInFlow struct {
	provider        *SignInProvider
	oauth           oauth2.Config
	idTokenVerifier *oidc.IDTokenVerifier
	purpose         flowPurpose
	state           string
	verifier        string
	nonce           string
	redirectURI     string
	expires         time.Time
	// A link names the session and the credential its password check saw.
	username   string
	credential string
	sessionID  string
	// An invite names its token, the chosen name (nil when none was sent) and username.
	inviteToken    string
	inviteName     *string
	inviteUsername string
}

func isAccountSignInPath(path string) bool {
	return path == accountSignInPath || path == accountLinkPath || path == accountUnlinkPath
}

// signInProvider returns the configured provider called name.
func (h *Handler) signInProvider(name string) *SignInProvider {
	for _, provider := range h.providers {
		if provider.Name == name {
			return provider
		}
	}
	return nil
}

func (h *Handler) signInProviderNames() []string {
	names := []string{}
	for _, provider := range h.providers {
		names = append(names, provider.Name)
	}
	return names
}

func (h *Handler) addSignInProviders(reply map[string]any) {
	reply["sign_in_providers"] = h.signInProviderNames()
	if p := h.signInProvider(teamProvider); p != nil {
		reply["sign_in_names"] = map[string]string{teamProvider: p.team.config.Name}
	}
}

// serveProviderSignIn handles /ui/sign-in/<provider>/start, which begins a
// sign-in or an invite accept, and /ui/sign-in/<provider>/callback, where the
// provider sends the browser back.
func (h *Handler) serveProviderSignIn(w http.ResponseWriter, r *http.Request) {
	name, action, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, signInFlowPrefix), "/")
	provider := h.signInProvider(name)
	switch {
	case provider == nil || r.URL.EscapedPath() != r.URL.Path:
		http.NotFound(w, r)
	case action == "start" && r.Method == http.MethodPost && r.URL.RawQuery == "":
		h.startProviderSignIn(w, r, provider)
	case action == "callback" && r.Method == http.MethodGet:
		h.providerCallback(w, r, provider)
	case action == "start":
		methodNotAllowed(w, http.MethodPost)
	case action == "callback":
		methodNotAllowed(w, http.MethodGet)
	default:
		http.NotFound(w, r)
	}
}

// startProviderSignIn begins a sign-in, or an invite accept with the name and
// username already chosen, and replies with the provider address to go to. A link
// starts from the Account page instead, after a password check.
func (h *Handler) startProviderSignIn(w http.ResponseWriter, r *http.Request, provider *SignInProvider) {
	if !sameOrigin(r) {
		writeAccountError(w, http.StatusForbidden, "request_rejected", "Request rejected.")
		return
	}
	var input struct {
		Purpose  string  `json:"purpose"`
		Token    string  `json:"token"`
		Name     *string `json:"name"`
		Username string  `json:"username"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	flow := &signInFlow{provider: provider, purpose: flowPurpose(input.Purpose)}
	switch {
	case flow.purpose == purposeSignIn && input.Token == "" && input.Name == nil && input.Username == "":
		if !h.allowProviderStart(w, r) {
			return
		}
	case flow.purpose == purposeInvite && input.Token != "":
		client := "invite:" + h.clientAddress(r)
		now := h.now()
		h.mu.Lock()
		until := h.limits.lockedUntil(client, now)
		h.mu.Unlock()
		if until.After(now) {
			tooManyInviteAttempts(w, until.Sub(now))
			return
		}
		if !h.allowProviderStart(w, r) {
			return
		}
		if err := h.accounts.CheckInviteChoices(input.Token, input.Name, input.Username); err != nil {
			h.inviteRefused(w, client, err)
			return
		}
		flow.inviteToken, flow.inviteName, flow.inviteUsername = input.Token, input.Name, input.Username
	default:
		writeAccountError(w, http.StatusBadRequest, "invalid_request", "The request is not valid for this action.")
		return
	}
	h.replyWithFlow(w, r, flow)
}

// allowProviderStart refuses a start from a client locked for sign-in
// failures or past signInStartLimit recent starts, and otherwise counts it.
func (h *Handler) allowProviderStart(w http.ResponseWriter, r *http.Request) bool {
	client := h.clientAddress(r)
	now := h.now()
	h.mu.Lock()
	until := h.limits.lockedUntil("ip:"+client, now)
	if starts := h.limits.lockedUntil("start:"+client, now); starts.After(until) {
		until = starts
	}
	if !until.After(now) {
		h.limits.fail("start:"+client, signInStartLimit, now)
	}
	h.mu.Unlock()
	if until.After(now) {
		h.logf("provider sign-in start refused while locked: client %s, %s left", client, until.Sub(now).Round(time.Second))
		tooManySignIns(w, until.Sub(now))
		return false
	}
	return true
}

// replyWithFlow records flow with a new state, PKCE verifier and nonce, sets
// its cookie, and replies with the provider address. The redirect URI is this
// server's own address as the browser reached it; sameOrigin has already
// checked that, and the provider accepts only the URIs registered for the app.
func (h *Handler) replyWithFlow(w http.ResponseWriter, r *http.Request, flow *signInFlow) {
	id, idErr := randomValue()
	state, stateErr := randomValue()
	verifier, verifierErr := randomValue()
	nonce, nonceErr := randomValue()
	if idErr != nil || stateErr != nil || verifierErr != nil || nonceErr != nil {
		writeAccountError(w, http.StatusServiceUnavailable, "unavailable", "Factory could not start the sign-in. Try again.")
		return
	}
	now := h.now()
	flow.state, flow.verifier, flow.nonce = state, verifier, nonce
	flow.redirectURI = "https://" + r.Host + signInFlowPrefix + flow.provider.Name + "/callback"
	var address string
	if team := flow.provider.team; team != nil {
		policy, err := h.accounts.SignInPolicy()
		if err == nil {
			address = team.authorize(r.Context(), flow, policy.Group)
		}
		if address == "" {
			writeAccountError(w, http.StatusServiceUnavailable, "unavailable", "Team sign-in is unavailable.")
			return
		}
	} else {
		address = flow.provider.authorizeURL(flow)
	}
	flow.expires = now.Add(signInFlowTTL)
	h.mu.Lock()
	for key, waiting := range h.flows {
		if !now.Before(waiting.expires) {
			delete(h.flows, key)
		}
	}
	if previous, err := r.Cookie(signInFlowCookieName); err == nil {
		delete(h.flows, previous.Value)
	}
	h.makeRoomForFlowLocked(flow.purpose)
	h.flows[id] = flow
	h.mu.Unlock()
	// SameSite=Lax, not Strict: the provider sends the browser back with a
	// top-level GET from its own site, and a Strict cookie would not come with it.
	http.SetCookie(w, &http.Cookie{Name: signInFlowCookieName, Value: id, Path: signInFlowPrefix, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, Expires: flow.expires, MaxAge: int(signInFlowTTL.Seconds())})
	writeJSON(w, http.StatusOK, map[string]string{"url": address})
}

// makeRoomForFlowLocked keeps the flow table bounded without ever refusing a
// new flow: when it is full it drops the oldest waiting plain sign-in, whose
// person can start again, and drops a link or invite flow only when no plain
// sign-in is waiting. A flood of plain sign-ins therefore cannot hold the table
// full, and cannot push out links or invite accepts at all. The caller holds mu.
func (h *Handler) makeRoomForFlowLocked(purpose flowPurpose) {
	plain := 0
	for _, flow := range h.flows {
		if flow.purpose == purposeSignIn {
			plain++
		}
	}
	if (purpose != purposeSignIn || plain < maxPlainSignInFlows) && len(h.flows) < maxSignInFlows {
		return
	}
	oldest, oldestPlain := "", ""
	for id, flow := range h.flows {
		if oldest == "" || flow.expires.Before(h.flows[oldest].expires) {
			oldest = id
		}
		if flow.purpose == purposeSignIn && (oldestPlain == "" || flow.expires.Before(h.flows[oldestPlain].expires)) {
			oldestPlain = id
		}
	}
	if oldestPlain != "" {
		oldest = oldestPlain
	}
	delete(h.flows, oldest)
}

// providerCallback finishes a round trip: it takes the flow out, checks the
// state, exchanges the code, and then signs in, links or accepts the invite.
// It always answers with a redirect to a fixed page of this server; the
// fragment tells the page what happened. Only failures after the state
// matches count toward the client's sign-in limit: the callback is a GET that
// any site can make a browser send, so a callback without this browser's own
// flow and state must not be able to lock the client out.
func (h *Handler) providerCallback(w http.ResponseWriter, r *http.Request, provider *SignInProvider) {
	http.SetCookie(w, &http.Cookie{Name: signInFlowCookieName, Value: "", Path: signInFlowPrefix, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
	client := h.clientAddress(r)
	var flow *signInFlow
	if cookie, err := r.Cookie(signInFlowCookieName); err == nil {
		h.mu.Lock()
		flow = h.flows[cookie.Value]
		delete(h.flows, cookie.Value)
		h.mu.Unlock()
	}
	now := h.now()
	if flow == nil || !now.Before(flow.expires) || flow.provider != provider {
		h.logf("%s sign-in failed: no current sign-in for this browser: client %s", provider.Name, client)
		finishFlow(w, r, nil, "failed")
		return
	}
	h.mu.Lock()
	until := h.limits.lockedUntil("ip:"+client, now)
	h.mu.Unlock()
	if until.After(now) {
		h.logf("provider sign-in refused while locked: client %s, %s left", client, until.Sub(now).Round(time.Second))
		finishFlow(w, r, flow, "locked")
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query["state"]) != 1 || subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(flow.state)) != 1 {
		h.logf("%s sign-in failed: state does not match: client %s", provider.Name, client)
		finishFlow(w, r, flow, "failed")
		return
	}
	if len(query["code"]) != 1 || query.Get("code") == "" {
		h.providerFailed(client, provider, "the provider returned no code")
		finishFlow(w, r, flow, "failed")
		return
	}
	identity, err := provider.identity(r.Context(), flow, query.Get("code"), now)
	if err != nil {
		var reason providerError
		if !errors.As(err, &reason) {
			reason = "exchange failed"
		}
		h.providerFailed(client, provider, string(reason))
		finishFlow(w, r, flow, "failed")
		return
	}
	switch flow.purpose {
	case purposeLink:
		h.finishLink(w, r, flow, identity)
	case purposeInvite:
		h.finishInvite(w, r, flow, identity, client)
	default:
		h.finishSignIn(w, r, flow, identity, client)
	}
}

func (h *Handler) finishSignIn(w http.ResponseWriter, r *http.Request, flow *signInFlow, identity restserver.Identity, client string) {
	account, ok := h.accounts.SignInIdentity(identity)
	if !ok {
		h.providerFailed(client, flow.provider, "the identity is not linked to an enabled account")
		if identity.Provider == teamProvider {
			finishFlow(w, r, flow, "refused")
		} else {
			finishFlow(w, r, flow, "unlinked")
		}
		return
	}
	if account.NeedsSecondStep() {
		if _, err := h.issueSecondStepTicket(w, r, account); err != nil {
			finishFlow(w, r, flow, "failed")
			return
		}
		finishFlow(w, r, flow, "code")
		return
	}
	if _, err := h.startSession(w, r, accountSignIn(account), func() bool { return h.accounts.Current(account) }); err != nil {
		finishFlow(w, r, flow, "failed")
		return
	}
	h.signInSucceeded("ip:"+client, h.limits.usernameKey(account.Username))
	h.forgetProviderStarts(client)
	h.rememberDevice(w, account.Username)
	finishFlow(w, r, flow, "")
}

// finishLink links the identity to the account whose session started the
// flow, if that session is still signed in and the account unchanged since its
// password was checked.
func (h *Handler) finishLink(w http.ResponseWriter, r *http.Request, flow *signInFlow, identity restserver.Identity) {
	current, err := h.sessionFor(r.Context(), flow.sessionID)
	if err != nil || current.username != flow.username {
		finishFlow(w, r, flow, "failed")
		return
	}
	err = h.accounts.LinkIdentity(flow.username, flow.credential, identity)
	switch {
	case err == nil:
		h.logf("%s sign-in linked: account %s", flow.provider.Name, h.accountDigest(flow.username))
		finishFlow(w, r, flow, "linked")
	case isAccountError(err, "identity_taken"):
		finishFlow(w, r, flow, "taken")
	case isAccountError(err, "provider_linked"):
		finishFlow(w, r, flow, "exists")
	default:
		finishFlow(w, r, flow, "failed")
	}
}

// finishInvite creates the invited account linked to the identity, through the
// same single write that uses up the invite, and signs it in.
func (h *Handler) finishInvite(w http.ResponseWriter, r *http.Request, flow *signInFlow, identity restserver.Identity, client string) {
	account, err := h.accounts.AcceptInviteWithIdentity(flow.inviteToken, flow.inviteName, flow.inviteUsername, identity)
	switch {
	case err == nil:
	case isAccountError(err, "team_refused"):
		finishFlow(w, r, flow, "refused")
		return
	case isAccountError(err, "invite_invalid"):
		finishFlow(w, r, flow, "invalid")
		return
	case isAccountError(err, "identity_taken"):
		finishFlow(w, r, flow, "taken")
		return
	case isAccountError(err, "name_taken"):
		finishFlow(w, r, flow, "name")
		return
	case isAccountError(err, "username_taken") || isAccountError(err, "invalid_username"):
		finishFlow(w, r, flow, "username")
		return
	default:
		finishFlow(w, r, flow, "failed")
		return
	}
	h.logf("invite accepted with %s sign-in: account %s", flow.provider.Name, h.accountDigest(account.Username))
	h.mu.Lock()
	delete(h.limits.entries, "invite:"+client)
	h.mu.Unlock()
	h.forgetProviderStarts(client)
	// The invite is used up now, so the browser goes to the dashboard rather
	// than back to the invite page.
	if _, err := h.startSession(w, r, accountSignIn(account), nil); err != nil {
		finishFlow(w, r, nil, "failed")
		return
	}
	h.rememberDevice(w, account.Username)
	finishFlow(w, r, nil, "")
}

// providerFailed counts a failed provider round trip against the client, as a wrong password is.
func (h *Handler) providerFailed(client string, provider *SignInProvider, reason string) {
	now := h.now()
	h.mu.Lock()
	record := *h.limits.fail("ip:"+client, clientFailureLimit, now)
	h.mu.Unlock()
	state := ""
	if record.locked.After(now) {
		state = ", now locked"
	}
	h.logf("%s sign-in failed: %s: client %s failures %d%s", provider.Name, reason, client, record.count, state)
}

func (h *Handler) forgetProviderStarts(client string) {
	h.mu.Lock()
	delete(h.limits.entries, "start:"+client)
	h.mu.Unlock()
}

// finishFlow redirects to the page for the flow's purpose. Only these
// addresses are ever used, and outcome is one of a fixed set of words.
func finishFlow(w http.ResponseWriter, r *http.Request, flow *signInFlow, outcome string) {
	target := "/ui/"
	switch {
	case flow != nil && flow.purpose == purposeLink:
		target = "/ui/#account=" + outcome
	case flow != nil && flow.purpose == purposeInvite && outcome == "invalid":
		target = invitePagePath
	case flow != nil && flow.purpose == purposeInvite:
		target = invitePagePath + "#" + flow.inviteToken + "&sign-in=" + outcome
	case outcome != "":
		target = "/ui/#sign-in=" + outcome
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// serveAccountSignIn handles an account's own linked sign-ins: what is linked,
// linking a provider after a password check, and unlinking one.
func (h *Handler) serveAccountSignIn(w http.ResponseWriter, r *http.Request, current session) {
	if current.username == "" {
		http.NotFound(w, r)
		return
	}
	if h.mustChangePassword(current) {
		writeAccountError(w, http.StatusForbidden, "password_change_required", "Choose a new password before using Factory.")
		return
	}
	switch {
	case r.URL.Path == accountSignInPath && r.Method == http.MethodGet:
		linked := []map[string]any{}
		team := h.signInProvider(teamProvider)
		for _, identity := range h.accounts.LinkedIdentities(current.username) {
			item := map[string]any{"provider": identity.Provider, "label": identity.Label, "linked_at": identity.LinkedAt}
			if identity.Provider == teamProvider && (team == nil || identity.Issuer != team.team.config.Issuer) {
				item["inactive"] = true
			}
			linked = append(linked, item)
		}
		writeJSON(w, http.StatusOK, map[string]any{"providers": h.signInProviderNames(), "linked": linked, "password": h.accounts.HasPassword(current.username)})
	case r.URL.Path == accountLinkPath && r.Method == http.MethodPost:
		h.linkProvider(w, r, current)
	case r.URL.Path == accountUnlinkPath && r.Method == http.MethodPost:
		h.unlinkProvider(w, r, current)
	default:
		http.NotFound(w, r)
	}
}

// linkProvider checks the password, then starts a round trip whose identity
// will be linked to this account. The password stops a stolen session from
// linking its own Google or GitHub account and keeping a way in.
func (h *Handler) linkProvider(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		Provider string `json:"provider"`
		Password string `json:"password"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	provider := h.signInProvider(input.Provider)
	if provider == nil {
		writeAccountError(w, http.StatusBadRequest, "invalid_request", "That sign-in provider is not set up on this server.")
		return
	}
	client, user, allowed := h.signInLock(w, r, current.username)
	if !allowed {
		return
	}
	release, allowed := h.passwordCheckSlot(w)
	if !allowed {
		return
	}
	credential, err := h.accounts.ConfirmPassword(current.username, input.Password)
	release()
	if err != nil {
		if isAccountError(err, "wrong_password") {
			h.signInFailed(client, user)
		}
		writeAccountFailure(w, err)
		return
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		writeAccountError(w, http.StatusUnauthorized, "unauthorized", "Sign in to continue.")
		return
	}
	h.replyWithFlow(w, r, &signInFlow{provider: provider, purpose: purposeLink, username: current.username, credential: credential, sessionID: cookie.Value})
}

func (h *Handler) unlinkProvider(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		Provider string `json:"provider"`
		Password string `json:"password"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	client, user, allowed := h.signInLock(w, r, current.username)
	if !allowed {
		return
	}
	release, allowed := h.passwordCheckSlot(w)
	if !allowed {
		return
	}
	defer release()
	if err := h.accounts.UnlinkIdentity(current.username, input.Password, input.Provider); err != nil {
		if isAccountError(err, "wrong_password") {
			h.signInFailed(client, user)
		}
		writeAccountFailure(w, err)
		return
	}
	h.logf("%s sign-in unlinked: account %s", input.Provider, h.accountDigest(current.username))
	writeJSON(w, http.StatusOK, map[string]bool{"unlinked": true})
}
