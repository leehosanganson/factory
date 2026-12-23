package restweb

import (
	"net/http"
	"time"
)

// startingPasswordTTL is how long after a sign-in with a starting password the
// person may choose their own without typing it again.
const startingPasswordTTL = 10 * time.Minute

// passwordChange says how the signed-in person can change their password:
// "here", "password_file" when it is set in the server's password file, which
// Factory never writes, or "" when they did not sign in to an account with a password.
func (h *Handler) passwordChange(current session) string {
	switch {
	case current.username == "":
		return ""
	case h.accounts == nil:
		return "password_file"
	case h.accounts.HasPassword(current.username):
		return "here"
	}
	return ""
}

// rememberStartingPassword notes that this session began a moment ago with the
// account's starting password. It keeps only when that ends, never the password,
// and it stays in process memory: after a restart the password is asked for again.
func (h *Handler) rememberStartingPassword(current session) {
	if !h.mustChangePassword(current) {
		return
	}
	expires := h.now().Add(startingPasswordTTL)
	h.mu.Lock()
	h.startingPasswords[current.hash] = expires
	h.mu.Unlock()
	time.AfterFunc(startingPasswordTTL, func() {
		h.mu.Lock()
		delete(h.startingPasswords, current.hash)
		h.mu.Unlock()
	})
}

// knowsStartingPassword reports whether the session may choose a password without typing the starting one again.
func (h *Handler) knowsStartingPassword(current session) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	expires, known := h.startingPasswords[current.hash]
	return known && h.now().Before(expires)
}

// takeStartingPassword uses up what rememberStartingPassword noted, so two requests cannot both use it.
func (h *Handler) takeStartingPassword(current session) (time.Time, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	expires, known := h.startingPasswords[current.hash]
	delete(h.startingPasswords, current.hash)
	return expires, known && h.now().Before(expires)
}

// changePassword replaces the password of the account in the session. A wrong
// current password counts like a failed sign-in, so a signed-in browser cannot
// guess it faster. Right after signing in with a starting password, the current
// password may be left out.
func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		CurrentPassword *string `json:"current_password"`
		NewPassword     string  `json:"new_password"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	var credential string
	var err error
	if input.CurrentPassword == nil {
		release, allowed := h.passwordCheckSlot(w)
		if !allowed {
			return
		}
		defer release()
		expires, known := h.takeStartingPassword(current)
		if !known {
			writeAccountError(w, http.StatusForbidden, "current_password_needed", "Enter your current password.")
			return
		}
		credential, err = h.accounts.ReplaceStartingPassword(current.username, current.credential, input.NewPassword)
		retry := isAccountError(err, "invalid_password") || isAccountError(err, "same_password") || isAccountError(err, "unavailable")
		if retry && h.now().Before(expires) {
			h.mu.Lock()
			h.startingPasswords[current.hash] = expires
			h.mu.Unlock()
		}
	} else {
		client, user, allowed := h.signInLock(w, r, current.username)
		if !allowed {
			return
		}
		release, allowed := h.passwordCheckSlot(w)
		if !allowed {
			return
		}
		defer release()
		credential, err = h.accounts.ChangePassword(current.username, *input.CurrentPassword, input.NewPassword)
		h.countWrongSecret(client, user, err)
	}
	if err != nil {
		writeAccountFailure(w, err)
		return
	}
	h.moveSessionToCredential(r, current, credential)
	h.logf("password changed: account %s", h.accountDigest(current.username))
	writeJSON(w, http.StatusOK, map[string]any{"must_change_password": h.mustChangePassword(current)})
}
