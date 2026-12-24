package restweb

import (
	"errors"
	"net/http"
	"strings"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	loginCodePath            = "/ui/login/code"
	twoStepPath              = "/ui/api/v1/account/two-step"
	twoStepStartPath         = "/ui/api/v1/account/two-step/start"
	twoStepEnablePath        = "/ui/api/v1/account/two-step/enable"
	twoStepDisablePath       = "/ui/api/v1/account/two-step/disable"
	twoStepRecoveryPath      = "/ui/api/v1/account/two-step/recovery-codes"
	teammateTwoStepResetPath = "/ui/api/v1/teammates/two-step/reset"
	// secondStepCookieName holds the ticket a right password earns; it is sent only to the sign-in endpoints.
	secondStepCookieName = "factory_sign_in_step"
	secondStepTTL        = 5 * time.Minute
	// maxSecondStepTries is how many wrong codes one ticket takes before the password is needed again.
	maxSecondStepTries   = 5
	maxSecondStepTickets = 1000
	// enrollmentTTL is how long a new secret waits for its first code.
	enrollmentTTL = 10 * time.Minute
)

// secondStepTicket is what a right password earns when the account has
// two-step sign-in on: a short wait for a code, not a session.
type secondStepTicket struct {
	account restserver.Account
	expires time.Time
	tries   int
}

// enrollment is a new two-step secret a session holds until the account confirms a code from it.
// The secret is not sealed yet, so it stays in process memory: a restart means starting the setup again.
type enrollment struct {
	secret  []byte
	expires time.Time
}

func isTwoStepPath(path string) bool {
	switch path {
	case twoStepPath, twoStepStartPath, twoStepEnablePath, twoStepDisablePath, twoStepRecoveryPath:
		return true
	}
	return false
}

// startSecondStep answers a right password for an account with two-step
// sign-in on. It neither signs in nor clears the failure counts: only a right
// code does, so a known password cannot be used to reset them.
func (h *Handler) startSecondStep(w http.ResponseWriter, r *http.Request, account restserver.Account) {
	if status, err := h.issueSecondStepTicket(w, r, account); err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "second_step": true})
}

// issueSecondStepTicket records a sign-in that waits for a code and sets its
// cookie. A provider sign-in with two-step sign-in on uses it too.
func (h *Handler) issueSecondStepTicket(w http.ResponseWriter, r *http.Request, account restserver.Account) (int, error) {
	id, err := randomValue()
	if err != nil {
		return http.StatusServiceUnavailable, errors.New("session unavailable")
	}
	now := h.now()
	h.mu.Lock()
	for key, ticket := range h.tickets {
		if !now.Before(ticket.expires) {
			delete(h.tickets, key)
		}
	}
	if previous, err := r.Cookie(secondStepCookieName); err == nil {
		delete(h.tickets, previous.Value)
	}
	if len(h.tickets) >= maxSecondStepTickets {
		h.mu.Unlock()
		return http.StatusTooManyRequests, errors.New("try again later")
	}
	h.tickets[id] = &secondStepTicket{account: account, expires: now.Add(secondStepTTL)}
	h.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: secondStepCookieName, Value: id, Path: loginCodePath, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, Expires: now.Add(secondStepTTL), MaxAge: int(secondStepTTL.Seconds())})
	return http.StatusOK, nil
}

func clearSecondStepCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: secondStepCookieName, Value: "", Path: loginCodePath, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
}

// loginCode is the second step of a sign-in: a code from the authenticator
// app, or a recovery code, for the ticket a right password earned. The ticket
// is taken out while its code is checked, so it cannot start two sessions.
// Wrong codes count like wrong passwords against the client and the username.
func (h *Handler) loginCode(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		writeAccountError(w, http.StatusBadRequest, "invalid_request", "The request is not valid for this action.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if r.ParseForm() != nil || len(r.Form) != 1 || len(r.Form["code"]) != 1 {
		writeAccountError(w, http.StatusBadRequest, "invalid_request", "The request is not valid for this action.")
		return
	}
	cookie, err := r.Cookie(secondStepCookieName)
	now := h.now()
	var ticket *secondStepTicket
	if err == nil {
		h.mu.Lock()
		ticket = h.tickets[cookie.Value]
		delete(h.tickets, cookie.Value)
		h.mu.Unlock()
	}
	if ticket == nil || !now.Before(ticket.expires) {
		clearSecondStepCookie(w)
		writeAccountError(w, http.StatusUnauthorized, "sign_in_expired", "Your sign-in has expired. Enter your password again.")
		return
	}
	// putBack returns the ticket for another try; a locked or busy reply keeps it too.
	putBack := func() {
		h.mu.Lock()
		h.tickets[cookie.Value] = ticket
		h.mu.Unlock()
	}
	client, user, allowed := h.signInLock(w, r, ticket.account.Username)
	if !allowed {
		putBack()
		return
	}
	release, allowed := h.passwordCheckSlot(w)
	if !allowed {
		putBack()
		return
	}
	defer release()
	signedIn, recovery, err := h.accounts.CompleteSignIn(ticket.account, r.Form.Get("code"))
	var accountErr *restserver.AccountError
	switch {
	case err == nil:
	case errors.As(err, &accountErr) && accountErr.Code == "wrong_code":
		h.signInFailed(client, user)
		ticket.tries++
		if ticket.tries >= maxSecondStepTries {
			clearSecondStepCookie(w)
			writeAccountError(w, http.StatusUnauthorized, "sign_in_expired", "Too many wrong codes. Enter your password again.")
			return
		}
		putBack()
		writeAccountError(w, http.StatusUnauthorized, "wrong_code", "That code didn't work. Check the code and try again.")
		return
	case errors.As(err, &accountErr) && accountErr.Code == "sign_in_expired":
		clearSecondStepCookie(w)
		writeAccountError(w, http.StatusUnauthorized, "sign_in_expired", "Your sign-in has expired. Enter your password again.")
		return
	default:
		putBack()
		writeAccountError(w, http.StatusServiceUnavailable, "unavailable", "Factory could not finish signing you in. Try again.")
		return
	}
	clearSecondStepCookie(w)
	h.signInSucceeded(client, user)
	if recovery {
		h.logf("sign-in used a recovery code: account %s, %d left", strings.TrimPrefix(user, "user:"), h.accounts.TwoStep(signedIn.Username).RecoveryCodesLeft)
	}
	h.rememberDevice(w, signedIn.Username)
	current, err := h.startSession(w, r, accountSignIn(signedIn), func() bool { return h.accounts.Current(signedIn) })
	if errors.Is(err, errSignInRefused) {
		writeAccountError(w, http.StatusUnauthorized, "sign_in_expired", "Your sign-in has expired. Enter your password again.")
		return
	}
	if err != nil {
		writeAccountError(w, http.StatusServiceUnavailable, "unavailable", err.Error())
		return
	}
	if signedIn.Provider == "" {
		h.rememberStartingPassword(current)
	}
	reply, err := h.sessionReply(current)
	if err != nil {
		writeAccountError(w, http.StatusServiceUnavailable, "unavailable", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, reply)
}

// serveTwoStep handles an account's own two-step sign-in settings. Only a
// password account's session may use them, and not before it has chosen its
// own password.
func (h *Handler) serveTwoStep(w http.ResponseWriter, r *http.Request, current session) {
	if current.username == "" {
		http.NotFound(w, r)
		return
	}
	if h.mustChangePassword(current) {
		writeAccountError(w, http.StatusForbidden, "password_change_required", "Choose a new password before using Factory.")
		return
	}
	switch {
	case r.URL.Path == twoStepPath && r.Method == http.MethodGet:
		state := h.accounts.TwoStep(current.username)
		writeJSON(w, http.StatusOK, map[string]any{"available": state.Available, "enabled": state.Enabled, "recovery_codes_left": state.RecoveryCodesLeft})
	case r.URL.Path == twoStepStartPath && r.Method == http.MethodPost:
		h.startTwoStep(w, r, current)
	case r.URL.Path == twoStepEnablePath && r.Method == http.MethodPost:
		h.enableTwoStep(w, r, current)
	case r.URL.Path == twoStepDisablePath && r.Method == http.MethodPost:
		h.disableTwoStep(w, r, current)
	case r.URL.Path == twoStepRecoveryPath && r.Method == http.MethodPost:
		h.replaceRecoveryCodes(w, r, current)
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) startTwoStep(w http.ResponseWriter, r *http.Request, current session) {
	if !decodeAccountBody(w, r, &struct{}{}) {
		return
	}
	started, err := h.accounts.StartTwoStep(current.username)
	if err != nil {
		writeAccountFailure(w, err)
		return
	}
	h.keepEnrollment(current.hash, enrollment{secret: started.Secret, expires: h.now().Add(enrollmentTTL)})
	writeJSON(w, http.StatusOK, map[string]any{"secret": started.Text, "uri": started.URI})
}

// keepEnrollment holds a session's new secret, and drops it once it expires even if nobody asks again.
func (h *Handler) keepEnrollment(hash string, waiting enrollment) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.enrollments[hash] = waiting
	time.AfterFunc(enrollmentTTL, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		// The session may have started again since; that setup has its own timer.
		if h.enrollments[hash].expires.Equal(waiting.expires) {
			delete(h.enrollments, hash)
		}
	})
}

func (h *Handler) enableTwoStep(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	h.mu.Lock()
	pending, waiting := h.enrollments[current.hash]
	h.mu.Unlock()
	if !waiting || !h.now().Before(pending.expires) {
		writeAccountError(w, http.StatusConflict, "enrollment_expired", "This setup has expired. Start again to get a new code.")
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
	credential, codes, err := h.accounts.EnableTwoStep(current.username, input.Password, pending.secret, input.Code)
	if err != nil {
		// A mistyped code from the new secret guesses nothing, so only a wrong password counts.
		if isAccountError(err, "wrong_password") {
			h.signInFailed(client, user)
		}
		writeAccountFailure(w, err)
		return
	}
	h.mu.Lock()
	delete(h.enrollments, current.hash)
	h.mu.Unlock()
	h.moveSessionToCredential(r, current, credential)
	h.logf("two-step sign-in turned on: account %s", h.accountDigest(current.username))
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}

func (h *Handler) disableTwoStep(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		Password string `json:"password"`
		Code     string `json:"code"`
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
	credential, err := h.accounts.DisableTwoStep(current.username, input.Password, input.Code)
	if err != nil {
		h.countWrongSecret(client, user, err)
		writeAccountFailure(w, err)
		return
	}
	h.moveSessionToCredential(r, current, credential)
	h.logf("two-step sign-in turned off: account %s", h.accountDigest(current.username))
	writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
}

func (h *Handler) replaceRecoveryCodes(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		Code string `json:"code"`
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
	codes, err := h.accounts.ReplaceRecoveryCodes(current.username, input.Code)
	if err != nil {
		h.countWrongSecret(client, user, err)
		writeAccountFailure(w, err)
		return
	}
	h.logf("two-step recovery codes replaced: account %s", h.accountDigest(current.username))
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}

func (h *Handler) resetTeammateTwoStep(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		Username string `json:"username"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	// As for a password reset: whoever could sign in may have connected an agent.
	if err := h.removeAgentKeys(r.Context(), input.Username); err != nil {
		writeAccountError(w, http.StatusServiceUnavailable, "agents_unavailable", "Factory cannot disconnect this person's agents right now, so nothing was reset. Try again.")
		return
	}
	teammate, err := h.accounts.ResetTeammateTwoStep(input.Username)
	if err != nil {
		writeAccountFailure(w, err)
		return
	}
	h.endSessions(r, input.Username)
	h.tidyAgentKeys(r.Context(), input.Username)
	h.logf("two-step sign-in reset by the admin: account %s, by %s", h.accountDigest(input.Username), h.accountDigest(current.username))
	writeJSON(w, http.StatusOK, map[string]any{"teammate": viewTeammate(teammate)})
}

// countWrongSecret counts a wrong password or code in the account settings
// like a failed sign-in, so a signed-in browser cannot guess codes faster.
func (h *Handler) countWrongSecret(client, user string, err error) {
	if isAccountError(err, "wrong_code") || isAccountError(err, "wrong_password") {
		h.signInFailed(client, user)
	}
}

func isAccountError(err error, code string) bool {
	var accountErr *restserver.AccountError
	return errors.As(err, &accountErr) && accountErr.Code == code
}

// accountDigest names an account in the log by the same keyed digest the sign-in limits use.
func (h *Handler) accountDigest(username string) string {
	return strings.TrimPrefix(h.limits.usernameKey(username), "user:")
}
