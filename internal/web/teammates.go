package restweb

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	teammatesPath       = "/ui/api/v1/teammates"
	signInSettingsPath  = teammatesPath + "/sign-in"
	testSignInPath      = signInSettingsPath + "/test"
	teammateEmailPath   = teammatesPath + "/email"
	teammateEnabledPath = teammatesPath + "/enabled"
	teammateResetPath   = "/ui/api/v1/teammates/reset"
	teammateRemovePath  = "/ui/api/v1/teammates/remove"
	teamNamePath        = "/ui/api/v1/teammates/team-name"
	memberInvitesPath   = "/ui/api/v1/teammates/member-invites"
	accountNamePath     = "/ui/api/v1/account/name"
	changePasswordPath  = "/ui/api/v1/account/password"
)

func isAccountPath(path string) bool {
	switch path {
	case accountNamePath, signInSettingsPath, testSignInPath, teammatesPath, teammateEmailPath, teammateEnabledPath, teamNamePath, memberInvitesPath, teammateResetPath, teammateRemovePath, teammateTwoStepResetPath, changePasswordPath, invitesPath, inviteRevokePath:
		return true
	}
	return isTwoStepPath(path) || isAccountSignInPath(path)
}

// serveAccounts handles the operator's teammate and invite calls, and the
// signed-in person's own password and name. Teammate calls are hidden from
// everyone else, invite calls refuse them with 403 unless the admin lets members
// invite, and a password change is the only call a session that must change its
// password may make.
func (h *Handler) serveAccounts(w http.ResponseWriter, r *http.Request) {
	current, err := h.getSession(r)
	if errors.Is(err, errSessionsUnavailable) {
		writeAccountError(w, http.StatusServiceUnavailable, "session_unavailable", "Factory cannot check your sign-in right now. Try again.")
		return
	}
	if err != nil {
		writeAccountError(w, http.StatusUnauthorized, "unauthorized", "Sign in to continue.")
		return
	}
	if r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && (!validCSRF(r, current) || !sameOrigin(r)) {
		writeAccountError(w, http.StatusForbidden, "request_rejected", "Request rejected.")
		return
	}
	operator := current.principal.Role == "operator"
	isInvitePath := r.URL.Path == invitesPath || r.URL.Path == inviteRevokePath
	switch {
	case r.URL.Path == accountNamePath && r.Method == http.MethodPost && h.ownName(current) != "":
		h.saveOwnName(w, r, current)
	case r.URL.Path == teammatesPath && r.Method == http.MethodGet && operator:
		h.listTeammates(w)
	case r.URL.Path == teammatesPath && r.Method == http.MethodPost && operator:
		h.addTeammate(w, r)
	case operator && h.accounts != nil && (r.URL.Path == signInSettingsPath && (r.Method == http.MethodGet || r.Method == http.MethodPut) || r.URL.Path == testSignInPath && r.Method == http.MethodPost):
		h.teamSignInSettings(w, r)
	case r.URL.Path == teammateEmailPath && r.Method == http.MethodPost && operator:
		h.saveEmail(w, r)
	case r.URL.Path == teammateEnabledPath && r.Method == http.MethodPost && operator:
		h.saveEnabled(w, r)
	case r.URL.Path == teamNamePath && r.Method == http.MethodPost && operator:
		h.saveTeamName(w, r)
	case r.URL.Path == memberInvitesPath && r.Method == http.MethodPost && operator:
		h.saveMemberInvites(w, r, current)
	case r.URL.Path == teammateResetPath && r.Method == http.MethodPost && operator:
		h.resetTeammate(w, r)
	case r.URL.Path == teammateRemovePath && r.Method == http.MethodPost && operator:
		h.removeTeammate(w, r, current)
	case r.URL.Path == teammateTwoStepResetPath && r.Method == http.MethodPost && operator:
		h.resetTeammateTwoStep(w, r, current)
	case isTwoStepPath(r.URL.Path):
		h.serveTwoStep(w, r, current)
	case isAccountSignInPath(r.URL.Path):
		h.serveAccountSignIn(w, r, current)
	case isInvitePath && !operator && !h.accounts.CanInvite(current.username):
		writeAccountError(w, http.StatusForbidden, "forbidden", "Only the admin can invite people here.")
	case isInvitePath && h.mustChangePassword(current):
		writeAccountError(w, http.StatusForbidden, "password_change_required", "Choose a new password before using Factory.")
	case r.URL.Path == invitesPath && r.Method == http.MethodGet:
		h.listInvites(w, current)
	case r.URL.Path == invitesPath && r.Method == http.MethodPost:
		h.createInvite(w, r, current)
	case r.URL.Path == inviteRevokePath && r.Method == http.MethodPost:
		h.revokeInvite(w, r, current)
	case r.URL.Path == changePasswordPath && r.Method == http.MethodPost && current.username != "":
		h.changePassword(w, r, current)
	default:
		http.NotFound(w, r)
	}
}

// ownName is the shown name the signed-in person can change, or "" when Factory
// does not store it: an access token, sign-in off, or a teammate in a password file.
func (h *Handler) ownName(current session) string {
	if current.username == "" || h.accounts == nil && h.passwordAccounts() == nil {
		return ""
	}
	if current.principal.Role == "operator" {
		return h.api.PersonName(current.principal.ID)
	}
	if h.accounts != nil {
		for _, teammate := range h.accounts.Teammates() {
			if teammate.Username == current.username && teammate.Enabled {
				return teammate.Name
			}
		}
	}
	return ""
}

// saveOwnName changes the name of the account in the session, never one the request names.
func (h *Handler) saveOwnName(w http.ResponseWriter, r *http.Request, current session) {
	if h.mustChangePassword(current) {
		writeAccountError(w, http.StatusForbidden, "password_change_required", "Choose a new password before using Factory.")
		return
	}
	var input struct {
		Name string `json:"name"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	name := strings.TrimSpace(input.Name)
	if !restserver.ValidTeammateName(name) {
		writeAccountError(w, http.StatusBadRequest, "invalid_name", "Enter your name, up to 80 characters.")
		return
	}
	var err error
	switch {
	case h.accounts == nil:
		err = h.passwordAccounts().SetAdminName(name)
	case current.principal.Role == "operator":
		err = h.accounts.SetAdminName(name)
	default:
		err = h.accounts.SetTeammateName(current.username, name)
	}
	if err != nil {
		writeAccountFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": name})
}

type teammateView struct {
	Email              string `json:"email"`
	HasPassword        bool   `json:"has_password"`
	Removed            bool   `json:"removed"`
	Username           string `json:"username"`
	Name               string `json:"name"`
	PrincipalID        string `json:"principal_id"`
	Enabled            bool   `json:"enabled"`
	MustChangePassword bool   `json:"must_change_password"`
	CreatedAt          string `json:"created_at,omitempty"`
	// InvitedBy is the shown name of the person whose invite made the account, when it is known.
	InvitedBy string `json:"invited_by,omitempty"`
	TwoStep   bool   `json:"two_step"`
	// SignInProviders names the linked providers only; the operator never sees the identities.
	SignInProviders []string `json:"sign_in_providers"`
}

func viewTeammate(teammate restserver.Teammate) teammateView {
	return teammateView{Removed: teammate.Removed, Email: teammate.Email, HasPassword: teammate.HasPassword, Username: teammate.Username, Name: teammate.Name, PrincipalID: teammate.PrincipalID, Enabled: teammate.Enabled, MustChangePassword: teammate.MustChangePassword, CreatedAt: teammate.CreatedAt, TwoStep: teammate.TwoStep, SignInProviders: teammate.SignInProviders}
}

func (h *Handler) listTeammates(w http.ResponseWriter) {
	teammates := h.accounts.Teammates()
	views := make([]teammateView, 0, len(teammates))
	for _, teammate := range teammates {
		view := viewTeammate(teammate)
		view.InvitedBy = h.accounts.ShownName(teammate.InvitedBy)
		views = append(views, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{"teammates": views, "team_name": h.accounts.TeamName(), "members_can_invite": h.accounts.MembersCanInvite()})
}

// saveTeamName sets the name invite links show for this server's team; an empty name removes it.
func (h *Handler) saveTeamName(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name *string `json:"name"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	if input.Name == nil {
		writeAccountError(w, http.StatusBadRequest, "invalid_request", "The request is not valid for this action.")
		return
	}
	name, err := h.accounts.SetTeamName(*input.Name)
	if err != nil {
		writeAccountFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": name})
}

// saveMemberInvites turns invites made by members on or off. The reply says how
// many of their open invites turning it off cancelled.
func (h *Handler) saveMemberInvites(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	if input.Enabled == nil {
		writeAccountError(w, http.StatusBadRequest, "invalid_request", "The request is not valid for this action.")
		return
	}
	cancelled, err := h.accounts.SetMembersCanInvite(*input.Enabled)
	if err != nil {
		writeAccountFailure(w, err)
		return
	}
	state := "off"
	if *input.Enabled {
		state = "on"
	}
	h.logf("member invites turned %s: %d open invites cancelled, by account %s", state, cancelled, h.accountDigest(current.username))
	writeJSON(w, http.StatusOK, map[string]any{"members_can_invite": *input.Enabled, "cancelled": cancelled})
}

func (h *Handler) addTeammate(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name     string  `json:"name"`
		Email    *string `json:"email"`
		Username string  `json:"username"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	var teammate restserver.Teammate
	var password string
	var err error
	switch {
	case input.Email == nil:
		teammate, password, err = h.accounts.AddTeammate(input.Name, input.Username)
	case input.Username == "":
		teammate, password, err = h.accounts.AddTeammateByEmail(input.Name, *input.Email)
	default:
		writeAccountError(w, http.StatusBadRequest, "invalid_request", "Use an email address or a username.")
		return
	}
	if err != nil {
		writeAccountFailure(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"teammate": viewTeammate(teammate), "starting_password": password})
}

func (h *Handler) saveEmail(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username string  `json:"username"`
		Email    *string `json:"email"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	if input.Username == "" || input.Email == nil {
		writeAccountError(w, http.StatusBadRequest, "invalid_request", "The request is not valid for this action.")
		return
	}
	teammate, err := h.accounts.SetEmail(input.Username, *input.Email)
	if err != nil {
		writeAccountFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"teammate": viewTeammate(teammate)})
}

func (h *Handler) saveEnabled(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username string `json:"username"`
		Enabled  *bool  `json:"enabled"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	if input.Username == "" || input.Enabled == nil {
		writeAccountError(w, http.StatusBadRequest, "invalid_request", "The request is not valid for this action.")
		return
	}
	teammate, err := h.accounts.SetTeammateEnabled(input.Username, *input.Enabled)
	if err != nil {
		writeAccountFailure(w, err)
		return
	}
	if !teammate.Enabled {
		h.endSessions(r, input.Username)
	}
	writeJSON(w, http.StatusOK, map[string]any{"teammate": viewTeammate(teammate)})
}

func (h *Handler) resetTeammate(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username string `json:"username"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	// Whoever knows the old password may have connected an agent, so the keys go first.
	if err := h.removeAgentKeys(r.Context(), input.Username); err != nil {
		writeAccountError(w, http.StatusServiceUnavailable, "agents_unavailable", "Factory cannot disconnect this person's agents right now, so nothing was reset. Try again.")
		return
	}
	teammate, password, err := h.accounts.ResetTeammate(input.Username)
	h.endSessions(r, input.Username)
	if err != nil {
		writeAccountFailure(w, err)
		return
	}
	// Again, for an agent connected between the first time and the reset.
	h.tidyAgentKeys(r.Context(), input.Username)
	writeJSON(w, http.StatusOK, map[string]any{"teammate": viewTeammate(teammate), "starting_password": password})
}

func (h *Handler) removeTeammate(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		Username string `json:"username"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	teammate, cancelled, err := h.accounts.RemoveTeammate(input.Username)
	if err != nil {
		writeAccountFailure(w, err)
		return
	}
	h.endSessions(r, input.Username)
	h.tidyAgentKeys(r.Context(), input.Username)
	if cancelled > 0 {
		h.logf("%d open invites cancelled with their maker's removal: account %s, by %s", cancelled, h.accountDigest(input.Username), h.accountDigest(current.username))
	}
	writeJSON(w, http.StatusOK, map[string]any{"teammate": viewTeammate(teammate)})
}

func decodeAccountBody(w http.ResponseWriter, r *http.Request, into any) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeAccountError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Send the request as JSON.")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil || dec.Decode(new(struct{})) != io.EOF {
		writeAccountError(w, http.StatusBadRequest, "invalid_request", "The request is not valid for this action.")
		return false
	}
	return true
}

// writeAccountFailure reports an account refusal with its status and plain-language message.
func writeAccountFailure(w http.ResponseWriter, err error) {
	var accountErr *restserver.AccountError
	if !errors.As(err, &accountErr) {
		writeAccountError(w, http.StatusServiceUnavailable, "unavailable", "Factory could not save the account change. Reload and try again.")
		return
	}
	status := http.StatusConflict
	switch accountErr.Code {
	case "invalid_policy", "email_invalid", "invalid_name", "invalid_username", "invalid_password", "same_password", "invalid_expiry", "invalid_team_name":
		status = http.StatusBadRequest
	case "wrong_password", "wrong_code", "forbidden":
		status = http.StatusForbidden
	case "not_found", "invite_invalid":
		status = http.StatusNotFound
	case "unavailable":
		status = http.StatusServiceUnavailable
	}
	writeAccountError(w, status, accountErr.Code, accountErr.Message)
}

// writeAccountError uses the error shape the REST API uses, so the UI reads one format.
func writeAccountError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]map[string]string{"error": {"code": code, "message": message}})
}
