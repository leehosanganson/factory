package restweb

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	invitesPath      = "/ui/api/v1/invites"
	inviteRevokePath = "/ui/api/v1/invites/revoke"
	inviteCheckPath  = "/ui/api/v1/invites/check"
	inviteAcceptPath = "/ui/api/v1/invites/accept"
	// invitePagePath serves the dashboard page that reads the token from the
	// URL fragment, which browsers never send to a server or in a Referer.
	invitePagePath = "/ui/invite"
)

type inviteView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedBy string `json:"created_by"`
	// CreatedByName is the shown name of the person who made the invite. Only the admin gets it.
	CreatedByName string `json:"created_by_name,omitempty"`
	// FromMember tells the admin which invites stop when member invites are turned off.
	FromMember bool   `json:"from_member,omitempty"`
	CreatedAt  string `json:"created_at"`
	ExpiresAt  string `json:"expires_at"`
}

func viewInvite(invite restserver.Invite) inviteView {
	return inviteView{ID: invite.ID, Name: invite.Name, CreatedBy: invite.CreatedBy, CreatedAt: invite.CreatedAt.UTC().Format(time.RFC3339), ExpiresAt: invite.ExpiresAt.UTC().Format(time.RFC3339)}
}

// listInvites answers the admin with every open invite and who made it, and
// anyone else with their own.
func (h *Handler) listInvites(w http.ResponseWriter, current session) {
	operator := current.principal.Role == "operator"
	invites := h.accounts.PendingInvites(current.username, operator)
	views := make([]inviteView, 0, len(invites))
	for _, invite := range invites {
		view := viewInvite(invite)
		if operator {
			view.CreatedByName, view.FromMember = h.accounts.ShownName(invite.CreatedBy), invite.FromMember
		}
		views = append(views, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": views})
}

func (h *Handler) createInvite(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		Name          string `json:"name"`
		ExpiresInDays *int   `json:"expires_in_days"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	days := restserver.DefaultInviteDays
	if input.ExpiresInDays != nil {
		days = *input.ExpiresInDays
	}
	invite, token, err := h.accounts.CreateInvite(input.Name, current.username, days)
	if err != nil {
		writeAccountFailure(w, err)
		return
	}
	h.logf("invite created: account %s", h.accountDigest(current.username))
	writeJSON(w, http.StatusCreated, map[string]any{"invite": viewInvite(invite), "token": token})
}

func (h *Handler) revokeInvite(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		ID string `json:"id"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	if err := h.accounts.RevokeInvite(input.ID, current.username, current.principal.Role == "operator"); err != nil {
		writeAccountFailure(w, err)
		return
	}
	h.logf("invite revoked: by account %s", h.accountDigest(current.username))
	writeJSON(w, http.StatusOK, map[string]any{"revoked": input.ID})
}

// serveInviteRedeem answers the invite page, which has no session: a check of
// the link and the accept that creates the account. Each refused link counts
// against the client like a failed sign-in, under its own key, so guessing
// links cannot lock anyone out of signing in. The token is never logged.
func (h *Handler) serveInviteRedeem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if !sameOrigin(r) {
		writeAccountError(w, http.StatusForbidden, "request_rejected", "Request rejected.")
		return
	}
	client := "invite:" + h.clientAddress(r)
	now := h.now()
	h.mu.Lock()
	until := h.limits.lockedUntil(client, now)
	h.mu.Unlock()
	if until.After(now) {
		h.logf("invite link refused while locked: client %s, %s left", strings.TrimPrefix(client, "invite:"), until.Sub(now).Round(time.Second))
		tooManyInviteAttempts(w, until.Sub(now))
		return
	}
	var input struct {
		Token string `json:"token"`
		// Name is nil when the page is older than the "Your name" field.
		Name     *string `json:"name"`
		Username string  `json:"username"`
		Password string  `json:"password"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	if r.URL.Path == inviteCheckPath {
		if input.Name != nil || input.Username != "" || input.Password != "" {
			writeAccountError(w, http.StatusBadRequest, "invalid_request", "The request is not valid for this action.")
			return
		}
		invite, err := h.accounts.CheckInvite(input.Token)
		if err != nil {
			h.inviteRefused(w, client, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"name": invite.Name, "inviter": invite.Inviter, "team": invite.Team, "expires_at": invite.ExpiresAt.UTC().Format(time.RFC3339), "sign_in_providers": h.signInProviderNames()})
		return
	}
	release, allowed := h.passwordCheckSlot(w)
	if !allowed {
		return
	}
	defer release()
	account, err := h.accounts.AcceptInvite(input.Token, input.Name, input.Username, input.Password)
	if err != nil {
		h.inviteRefused(w, client, err)
		return
	}
	h.mu.Lock()
	delete(h.limits.entries, client)
	h.mu.Unlock()
	current, err := h.startSession(w, r, accountSignIn(account), nil)
	if err != nil {
		writeAccountError(w, http.StatusServiceUnavailable, "session_unavailable", "Your account is ready, but Factory could not sign you in. Sign in with your new username and password.")
		return
	}
	// The new cookie replaces any session this browser had; end that one on the server too.
	if previous, err := r.Cookie(cookieName); err == nil {
		_ = h.endSession(r.Context(), sessionHash(previous.Value), "")
	}
	h.rememberDevice(w, account.Username)
	reply, err := h.sessionReply(current)
	if err != nil {
		writeAccountError(w, http.StatusServiceUnavailable, "session_unavailable", "Your account is ready, but Factory could not sign you in. Sign in with your new username and password.")
		return
	}
	writeJSON(w, http.StatusOK, reply)
}

// inviteRefused replies to a refused check or accept. A link that cannot be
// used counts as a failure for the client; a refused name, username or password,
// which needs a working link, does not.
func (h *Handler) inviteRefused(w http.ResponseWriter, client string, err error) {
	var accountErr *restserver.AccountError
	if errors.As(err, &accountErr) && accountErr.Code == "invite_invalid" {
		now := h.now()
		h.mu.Lock()
		record := *h.limits.fail(client, clientFailureLimit, now)
		h.mu.Unlock()
		state := ""
		if record.locked.After(now) {
			state = ", now locked"
		}
		h.logf("invite link refused: client %s failures %d%s", strings.TrimPrefix(client, "invite:"), record.count, state)
	}
	writeAccountFailure(w, err)
}

func tooManyInviteAttempts(w http.ResponseWriter, wait time.Duration) {
	seconds := int((wait + time.Second - 1) / time.Second)
	minutes := (seconds + 59) / 60
	unit := "minutes"
	if minutes == 1 {
		unit = "minute"
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeAccountError(w, http.StatusTooManyRequests, "too_many_attempts", fmt.Sprintf("Too many tries with invite links from this network. Try again in %d %s.", minutes, unit))
}
