package restserver

import (
	"bytes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// TeammatePrincipalPrefix starts the principal ID of every teammate account.
	TeammatePrincipalPrefix = "tm-"
	// MaxWebAccounts caps the setup-directory accounts, removed teammates included.
	MaxWebAccounts         = 100
	minPasswordBytes       = 16
	maxPasswordBytes       = 1024
	startingPasswordLength = 24
	// startingPasswordAlphabet leaves out characters that are easy to misread (0, O, 1, l, I, i, o).
	startingPasswordAlphabet = "23456789abcdefghjkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ"
	maxTeammateNameRunes     = 80
)

var teammateFieldNames = map[string]bool{"role": true, "display_name": true, "enabled": true, "must_change_password": true, "created_at": true, "invited_by": true, "email": true, "session_revision": true}

// accountFile is the setup-directory account file. Version 1 holds only the
// operator's fields; version 2 adds the optional teammate fields, invites, team name
// and sign-in settings. The store always writes version 2, and leaves out what is empty or off.
type accountFile struct {
	Version     int     `json:"version"`
	TeamName    *string `json:"team_name,omitempty"`
	OIDCJoin    string  `json:"oidc_join,omitempty"`
	OIDCGroup   string  `json:"oidc_group,omitempty"`
	OIDCService string  `json:"oidc_service,omitempty"`
	// Settings that are off are left out, so an older Factory can still read the file.
	MembersCanInvite bool          `json:"members_can_invite,omitempty"`
	Accounts         []accountJSON `json:"accounts"`
	Invites          []inviteJSON  `json:"invites,omitempty"`
}

type accountJSON struct {
	Email              string         `json:"email,omitempty"`
	SessionRevision    string         `json:"session_revision,omitempty"`
	Username           string         `json:"username"`
	PrincipalID        string         `json:"principal_id"`
	Salt               string         `json:"salt"`
	PasswordHash       string         `json:"password_hash"`
	Role               *string        `json:"role,omitempty"`
	DisplayName        *string        `json:"display_name,omitempty"`
	Enabled            *bool          `json:"enabled,omitempty"`
	MustChangePassword *bool          `json:"must_change_password,omitempty"`
	CreatedAt          *string        `json:"created_at,omitempty"`
	InvitedBy          *string        `json:"invited_by,omitempty"`
	TOTP               *totpJSON      `json:"totp,omitempty"`
	NoPassword         *bool          `json:"no_password,omitempty"`
	Identities         []identityJSON `json:"identities,omitempty"`
}

type storedAccount struct {
	Email string
	// SessionRevision changes on suspension. A disabled account without one was permanently removed.
	SessionRevision string
	Username        string
	PrincipalID     string
	Role            string
	Salt            []byte
	Hash            []byte
	DisplayName     string
	Enabled         bool
	MustChange      bool
	CreatedAt       string
	// InvitedBy is the username of the account whose invite made this one, or "" when it is not known.
	InvitedBy string
	// TwoStep is nil while two-step sign-in is off.
	TwoStep *twoStep
	// NoPassword marks a teammate who joined through a sign-in provider; no password signs in.
	NoPassword bool
	Identities []storedIdentity
	teammate   bool
}

// Teammate is a teammate account as the operator sees it. It carries no password material.
type Teammate struct {
	Email              string
	HasPassword        bool
	Removed            bool
	Username           string
	PrincipalID        string
	Name               string
	Enabled            bool
	MustChangePassword bool
	CreatedAt          string
	// InvitedBy is the username of the account whose invite made this one, or "" when it is not known.
	InvitedBy string
	TwoStep   bool
	// SignInProviders names the providers linked for sign-in, such as "google".
	SignInProviders []string
}

// Account is the identity a successful password sign-in resolves to. It is
// valid only while AccountStore.Current still reports it.
type Account struct {
	Username      string
	Principal     Principal
	generation    uint64
	credential    string
	secondStep    bool
	pendingGroups []string
	Provider      string
	Link          string
}

// Credential fingerprints the account state the sign-in used, role included. A
// session keeps it and ends once AccountStore.CredentialCurrent no longer matches.
func (a Account) Credential() string { return a.credential }

// AccountError is a refusal the operator or a teammate can act on. Code is
// machine-readable; Message is plain language and safe to show.
type AccountError struct {
	Code    string
	Message string
}

func (e *AccountError) Error() string { return e.Message }

var (
	errAccountsUnavailable = &AccountError{Code: "unavailable", Message: "Factory could not save the account change. Reload and try again."}
	errTeammateRemoved     = &AccountError{Code: "removed", Message: "This user was removed. Their username stays reserved, so add them again with a new username."}
	errInvalidNewPassword  = &AccountError{Code: "invalid_password", Message: "Use a new password of at least 16 characters."}
	errSamePassword        = &AccountError{Code: "same_password", Message: "Choose a password that is different from the current one."}
	errInvalidUsername     = &AccountError{Code: "invalid_username", Message: "Use a username of letters, numbers, dashes or underscores, starting with a letter or number, up to 64 characters."}
)

// AccountStore holds the setup-directory accounts: the operator and the
// teammates the operator adds. It loads the file on first use and keeps its
// state current, so changes apply without a restart. Writers are serialized,
// and each change is published as one atomic file replacement.
type AccountStore struct {
	path       string
	operatorID string
	configured []PrincipalConfig
	mu         sync.Mutex
	loaded     bool
	generation uint64
	accounts   []storedAccount
	invites    []storedInvite
	// teamName is the name the operator gave this server's team, or "".
	teamName                   string
	oidcJoin, oidcGroup        string
	oidcService, activeService string
	// membersCanInvite lets every account make invites, not only the operator's.
	membersCanInvite bool
	clock            func() time.Time
	changeLink       func(provider, username, link string) error
	agentNames       func() []string
	// sealer seals two-step secrets; without it two-step sign-in cannot be turned on.
	sealer cipher.AEAD
}

// OpenAccountStore prepares the store for the account file at path. It reads
// nothing until first use. principals are the server's configured principals,
// whose IDs a teammate may not take.
func OpenAccountStore(path, operatorID string, principals []PrincipalConfig) *AccountStore {
	return &AccountStore{path: path, operatorID: operatorID, configured: principals, clock: time.Now}
}

// Check reports whether the account file is present and valid. An absent file
// returns an error that wraps os.ErrNotExist.
func (s *AccountStore) Check() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ensureLoadedLocked()
}

// Ready reports whether accounts can be used for sign-in.
func (s *AccountStore) Ready() bool {
	return s.Check() == nil
}

func (s *AccountStore) ensureLoadedLocked() error {
	if s.loaded {
		return nil
	}
	if _, err := os.Lstat(s.path); err != nil {
		return err
	}
	data, err := readPasswordFile(s.path)
	if err != nil {
		return err
	}
	content, err := parseAccountFile(data, s.operatorID, s.configured)
	if err != nil {
		return err
	}
	s.oidcJoin, s.oidcGroup = content.oidcJoin, content.oidcGroup
	s.oidcService = content.oidcService
	s.accounts, s.invites, s.teamName, s.membersCanInvite, s.loaded = content.accounts, content.invites, content.teamName, content.membersCanInvite, true
	s.generation++
	return nil
}

// Authenticate checks a username or email address and a password. A removed teammate fails like an
// unknown account.
func (s *AccountStore) Authenticate(username, password string) (Account, bool) {
	if len(username) > maxEmailBytes || len(password) > 1024 || password == "" {
		return Account{}, false
	}
	s.mu.Lock()
	if s.ensureLoadedLocked() != nil {
		s.mu.Unlock()
		return Account{}, false
	}
	index := s.indexLocked(s.loginNameLocked(username))
	salt, want := make([]byte, 16), make([]byte, 32)
	var record storedAccount
	if index >= 0 {
		record = s.accounts[index]
		salt, want = record.Salt, record.Hash
	}
	generation := s.generation
	s.mu.Unlock()
	got, err := pbkdf2.Key(sha256.New, password, salt, PasswordIterations, 32)
	if err != nil || subtle.ConstantTimeCompare(got, want) != 1 || index < 0 || !record.Enabled || record.NoPassword {
		return Account{}, false
	}
	return Account{Username: record.Username, Principal: Principal{ID: record.PrincipalID, Role: record.Role}, generation: generation, credential: record.credential(), secondStep: record.TwoStep != nil}, true
}

// Current reports whether nothing has changed since account was checked, so a
// sign-in that raced with an add, reset or removal is refused.
func (s *AccountStore) Current(account Account) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation == account.generation
}

// CredentialCurrent reports whether username is still an enabled account whose
// identity, password and state match credential. Sessions check it on every request,
// so a reset or removal ends them even when the handler's session sweep did not run.
func (s *AccountStore) CredentialCurrent(username, credential string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return false
	}
	index := s.indexLocked(username)
	return index >= 0 && s.accounts[index].Enabled && s.accounts[index].credential() == credential
}

// Principal is who username is right now, for work done in their name while they are not signed in. It is false for an
// account that is unknown, removed, or has to choose a new password first.
func (s *AccountStore) Principal(username string) (Principal, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return Principal{}, false
	}
	index := s.indexLocked(username)
	if index < 0 || !s.accounts[index].Enabled || s.accounts[index].MustChange {
		return Principal{}, false
	}
	return Principal{ID: s.accounts[index].PrincipalID, Role: s.accounts[index].Role}, true
}

// MustChange reports whether username must choose a new password before it uses Factory.
func (s *AccountStore) MustChange(username string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(username)
	return index >= 0 && s.accounts[index].Enabled && s.accounts[index].MustChange
}

// Teammates lists every teammate account, removed ones included, in file order.
func (s *AccountStore) Teammates() []Teammate {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return nil
	}
	teammates := []Teammate{}
	for _, account := range s.accounts {
		if account.teammate {
			teammates = append(teammates, account.view())
		}
	}
	return teammates
}

// AddTeammate creates an enabled teammate who must change the starting password
// at first sign-in. The starting password is returned once and never stored in
// readable form.
func (s *AccountStore) AddTeammate(name, username string) (Teammate, string, error) {
	return s.addTeammate(name, username, "")
}

// AddTeammateByEmail assigns a username unrelated to the private address.
func (s *AccountStore) AddTeammateByEmail(name, email string) (Teammate, string, error) {
	if !validEmail(email) {
		return Teammate{}, "", errInvalidEmail
	}
	return s.addTeammate(name, "member-"+rand.Text()[:12], email)
}

func (s *AccountStore) addTeammate(name, username, email string) (Teammate, string, error) {
	name = strings.TrimSpace(name)
	if !ValidTeammateName(name) {
		return Teammate{}, "", &AccountError{Code: "invalid_name", Message: "Enter a name, up to 80 characters."}
	}
	if !webUsernamePattern.MatchString(username) {
		return Teammate{}, "", errInvalidUsername
	}
	password, err := startingPassword()
	if err != nil {
		return Teammate{}, "", errAccountsUnavailable
	}
	salt, hash, err := hashPassword(password)
	if err != nil {
		return Teammate{}, "", errAccountsUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureLoadedLocked(); err != nil {
		return Teammate{}, "", errAccountsUnavailable
	}
	if err := s.usernameFreeLocked(username); err != nil {
		return Teammate{}, "", err
	}
	if err := checkEmail(s.accounts, email, username); err != nil {
		return Teammate{}, "", err
	}
	record := storedAccount{Email: email, Username: username, PrincipalID: TeammatePrincipalPrefix + username, Role: "submitter", Salt: salt, Hash: hash, DisplayName: name, Enabled: true, MustChange: true, CreatedAt: time.Now().UTC().Format(time.RFC3339), teammate: true}
	next := append(slices.Clone(s.accounts), record)
	if err := s.commitLocked(next, s.invites); err != nil {
		return Teammate{}, "", err
	}
	return record.view(), password, nil
}

// ResetTeammate gives an enabled teammate a new starting password and requires
// a change at the next sign-in. The starting password is returned once.
func (s *AccountStore) ResetTeammate(username string) (Teammate, string, error) {
	password, err := startingPassword()
	if err != nil {
		return Teammate{}, "", errAccountsUnavailable
	}
	salt, hash, err := hashPassword(password)
	if err != nil {
		return Teammate{}, "", errAccountsUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.teammateLocked(username)
	if err != nil {
		return Teammate{}, "", err
	}
	if s.accounts[index].removed() {
		return Teammate{}, "", errTeammateRemoved
	}
	if !s.accounts[index].Enabled {
		return Teammate{}, "", &AccountError{Code: "turned_off", Message: "This user is turned off. Turn them on first."}
	}
	next := slices.Clone(s.accounts)
	next[index].Salt, next[index].Hash, next[index].MustChange, next[index].NoPassword = salt, hash, true, false
	if err := s.commitLocked(next, s.invites); err != nil {
		return Teammate{}, "", err
	}
	return next[index].view(), password, nil
}

// RemoveTeammate disables a teammate and cancels the invites they made, in one
// file write. It returns how many invites it cancelled. The record stays, so the
// principal ID and username are not reused and past requests still show the name.
// Removing a removed teammate changes nothing.
func (s *AccountStore) RemoveTeammate(username string) (Teammate, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.teammateLocked(username)
	if err != nil {
		return Teammate{}, 0, err
	}
	if s.accounts[index].removed() {
		return s.accounts[index].view(), 0, nil
	}
	next := slices.Clone(s.accounts)
	next[index].Enabled = false
	next[index].SessionRevision, next[index].Email = "", ""
	invites, cancelled := s.withoutUnusedLocked(func(invite storedInvite) bool { return invite.CreatedBy == username })
	if err := s.commitLocked(next, invites); err != nil {
		return Teammate{}, 0, err
	}
	return next[index].view(), cancelled, nil
}

// ChangePassword replaces the password of an account whose holder knows the
// current one, and clears the must-change flag. It returns the account's new
// credential, which the holder's own session adopts; every other session ends.
func (s *AccountStore) ChangePassword(username, currentPassword, newPassword string) (string, error) {
	if !validNewPassword(newPassword) {
		return "", errInvalidNewPassword
	}
	if newPassword == currentPassword {
		return "", errSamePassword
	}
	salt, hash, err := hashPassword(newPassword)
	if err != nil {
		return "", errAccountsUnavailable
	}
	index, unlock, err := s.lockAfterPassword(username, currentPassword, func(storedAccount) error { return nil })
	if err != nil {
		return "", err
	}
	defer unlock()
	return s.setPasswordLocked(index, salt, hash)
}

// ReplaceStartingPassword replaces a starting password without asking for it
// again. The caller has seen it proved a moment ago by the sign-in that gave
// credential; any change to the account since then refuses the replacement.
func (s *AccountStore) ReplaceStartingPassword(username, credential, newPassword string) (string, error) {
	if !validNewPassword(newPassword) {
		return "", errInvalidNewPassword
	}
	s.mu.Lock()
	index, err := s.startingPasswordLocked(username, credential)
	var record storedAccount
	if err == nil {
		record = s.accounts[index]
	}
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	got, err := pbkdf2.Key(sha256.New, newPassword, record.Salt, PasswordIterations, 32)
	if err != nil {
		return "", errAccountsUnavailable
	}
	if subtle.ConstantTimeCompare(got, record.Hash) == 1 {
		return "", errSamePassword
	}
	salt, hash, err := hashPassword(newPassword)
	if err != nil {
		return "", errAccountsUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err = s.startingPasswordLocked(username, credential)
	if err != nil {
		return "", err
	}
	return s.setPasswordLocked(index, salt, hash)
}

// startingPasswordLocked returns the index of an account that still has the
// starting password credential was made with. The caller holds mu.
func (s *AccountStore) startingPasswordLocked(username, credential string) (int, error) {
	index, err := s.enabledAccountLocked(username)
	if err != nil {
		return -1, err
	}
	if account := s.accounts[index]; !account.MustChange || account.NoPassword || account.credential() != credential {
		return -1, &AccountError{Code: "changed_elsewhere", Message: "Your password was changed elsewhere. Sign in again."}
	}
	return index, nil
}

// setPasswordLocked saves a chosen password and returns the account's new credential. The caller holds mu.
func (s *AccountStore) setPasswordLocked(index int, salt, hash []byte) (string, error) {
	next := slices.Clone(s.accounts)
	next[index].Salt, next[index].Hash, next[index].MustChange = salt, hash, false
	if err := s.commitLocked(next, s.invites); err != nil {
		return "", err
	}
	return next[index].credential(), nil
}

func validNewPassword(password string) bool {
	return len(password) >= minPasswordBytes && len(password) <= maxPasswordBytes
}

// teammateLocked returns the index of a teammate record. The caller holds mu.
func (s *AccountStore) teammateLocked(username string) (int, error) {
	if err := s.ensureLoadedLocked(); err != nil {
		return -1, errAccountsUnavailable
	}
	index := s.indexLocked(username)
	if index < 0 {
		return -1, &AccountError{Code: "not_found", Message: "No user has that username."}
	}
	if !s.accounts[index].teammate {
		return -1, &AccountError{Code: "not_teammate", Message: "The admin cannot be changed here."}
	}
	return index, nil
}

func (s *AccountStore) indexLocked(username string) int {
	for i, account := range s.accounts {
		if account.Username == username {
			return i
		}
	}
	return -1
}

// usernameFreeLocked refuses a new teammate username that an account or a
// configured principal already uses, or any new account past the limit.
func (s *AccountStore) usernameFreeLocked(username string) error {
	if s.indexLocked(username) >= 0 || s.principalConfiguredLocked(TeammatePrincipalPrefix+username) {
		return &AccountError{Code: "username_taken", Message: "That username is already used on this server. Choose another."}
	}
	if len(s.accounts) >= MaxWebAccounts {
		return &AccountError{Code: "account_limit", Message: "This server has reached its limit of 100 accounts, including removed users."}
	}
	return nil
}

func (s *AccountStore) principalConfiguredLocked(principalID string) bool {
	if principalID == s.operatorID {
		return true
	}
	for _, principal := range s.configured {
		if principal.ID == principalID {
			return true
		}
	}
	return false
}

// commitLocked publishes next, invites and the team settings as the
// account file and makes them current, leaving out invites past their expiry. A failed write drops the
// loaded state, so the next use reads what is on disk.
func (s *AccountStore) commitLocked(next []storedAccount, invites []storedInvite) error {
	doc := accountFile{Version: 2, OIDCJoin: s.oidcJoin, OIDCGroup: s.oidcGroup, OIDCService: s.oidcService, MembersCanInvite: s.membersCanInvite, Accounts: make([]accountJSON, 0, len(next))}
	for _, account := range next {
		doc.Accounts = append(doc.Accounts, account.json())
	}
	if s.teamName != "" {
		doc.TeamName = &s.teamName
	}
	now := s.clock()
	invites = slices.DeleteFunc(slices.Clone(invites), func(invite storedInvite) bool { return !now.Before(invite.ExpiresAt) })
	for _, invite := range invites {
		doc.Invites = append(doc.Invites, invite.json())
	}
	data, err := json.Marshal(doc)
	if len(data) > maxPasswordFileBytes {
		return &AccountError{Code: "accounts_too_large", Message: "The accounts file would exceed 1 MiB. No changes were saved."}
	}
	if err == nil {
		err = writeFileAtomic(s.path, data)
	}
	s.generation++
	if err != nil {
		s.loaded, s.accounts, s.invites, s.teamName, s.membersCanInvite = false, nil, nil, "", false
		return errAccountsUnavailable
	}
	s.accounts, s.invites, s.loaded = next, invites, true
	return nil
}

// writeFileAtomic replaces path with data through a synced temporary file in
// the same directory, so a reader sees either the old file or the new one.
// os.CreateTemp makes the file owner-only (0600).
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".web-passwords-*")
	if err != nil {
		return err
	}
	temp := file.Name()
	if err := writeSynced(file, data); err != nil {
		_ = os.Remove(temp)
		return err
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return err
	}
	dirFile, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = dirFile.Sync()
	_ = dirFile.Close()
	return err
}

func writeSynced(file *os.File, data []byte) error {
	_, err := file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}

// credential fingerprints the principal, role, password, enabled state and
// two-step secret of a stored account. Sessions keep the principal and role they
// began with, so a change to either must end them. Turning two-step sign-in on or
// off ends other sessions.
// Using a code or a recovery code does not change it.
func (a storedAccount) credential() string {
	state := []byte(a.PrincipalID + "\x00" + a.Role + "\x00")
	state = append(append(state, a.Salt...), a.Hash...)
	if a.Enabled {
		state = append(state, 1)
	} else {
		state = append(state, 0)
	}
	if a.TwoStep != nil {
		state = append(state, a.TwoStep.Sealed...)
	}
	state = append(state, a.SessionRevision...)
	sum := sha256.Sum256(state)
	return hex.EncodeToString(sum[:])
}

// removed tells an account that is gone for good from one that is only turned off.
func (a storedAccount) removed() bool { return !a.Enabled && a.SessionRevision == "" }

func (a storedAccount) view() Teammate {
	providers := []string{}
	for _, identity := range a.Identities {
		providers = append(providers, identity.Provider)
	}
	return Teammate{Removed: a.removed(), Email: a.Email, HasPassword: !a.NoPassword, Username: a.Username, PrincipalID: a.PrincipalID, Name: a.DisplayName, Enabled: a.Enabled, MustChangePassword: a.MustChange, CreatedAt: a.CreatedAt, InvitedBy: a.InvitedBy, TwoStep: a.TwoStep != nil, SignInProviders: providers}
}

func (a storedAccount) json() accountJSON {
	role, enabled, mustChange := a.Role, a.Enabled, a.MustChange
	out := accountJSON{Email: a.Email, SessionRevision: a.SessionRevision, Username: a.Username, PrincipalID: a.PrincipalID, Salt: hex.EncodeToString(a.Salt), PasswordHash: hex.EncodeToString(a.Hash), Role: &role, Enabled: &enabled, MustChangePassword: &mustChange, TOTP: a.TwoStep.json()}
	if a.DisplayName != "" {
		name := a.DisplayName
		out.DisplayName = &name
	}
	if a.CreatedAt != "" {
		created := a.CreatedAt
		out.CreatedAt = &created
	}
	if a.InvitedBy != "" {
		invitedBy := a.InvitedBy
		out.InvitedBy = &invitedBy
	}
	if a.NoPassword {
		noPassword := true
		out.NoPassword = &noPassword
	}
	for _, identity := range a.Identities {
		out.Identities = append(out.Identities, identity.json())
	}
	return out
}

// accountFileContent is what a valid account file holds.
type accountFileContent struct {
	accounts                         []storedAccount
	invites                          []storedInvite
	teamName                         string
	membersCanInvite                 bool
	oidcJoin, oidcGroup, oidcService string
}

// parseAccountFile validates the account file. Version 1 files hold only the
// operator and enabled configured submitters, as the strict loader does.
// Version 2 files may also hold teammates, whose principal IDs are derived from
// their usernames, invites, a team name and the member invites switch.
func parseAccountFile(data []byte, operatorID string, configured []PrincipalConfig) (accountFileContent, error) {
	invalid := errors.New("invalid web password file")
	if validatePasswordJSON(data, true) != nil {
		return accountFileContent{}, invalid
	}
	var doc accountFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&doc) != nil || dec.Decode(new(any)) != io.EOF || (doc.Version != 1 && doc.Version != 2) || len(doc.Accounts) == 0 || len(doc.Accounts) > MaxWebAccounts || doc.MembersCanInvite && doc.Version != 2 {
		return accountFileContent{}, invalid
	}
	invites, err := parseInvites(doc.Version, doc.Invites)
	if err != nil {
		return accountFileContent{}, invalid
	}
	teamName := ""
	if doc.TeamName != nil {
		if teamName = *doc.TeamName; doc.Version != 2 || !validTeamName(teamName) {
			return accountFileContent{}, invalid
		}
	}
	submitters, ids := map[string]bool{}, map[string]bool{}
	for _, principal := range configured {
		ids[principal.ID] = true
		if principal.Enabled && principal.Role == "submitter" {
			submitters[principal.ID] = true
		}
	}
	seen, identities := map[string]bool{}, map[string]bool{}
	accounts := make([]storedAccount, 0, len(doc.Accounts))
	for _, a := range doc.Accounts {
		account, err := a.stored(doc.Version, operatorID, submitters, ids, identities)
		if err != nil || seen[account.Username] || checkEmail(accounts, account.Email, account.Username) != nil {
			return accountFileContent{}, invalid
		}
		seen[account.Username] = true
		accounts = append(accounts, account)
	}
	if (doc.OIDCJoin != "" || doc.OIDCGroup != "" || doc.OIDCService != "") && (doc.Version != 2 || !validSignInPolicy(doc.OIDCJoin, doc.OIDCGroup)) {
		return accountFileContent{}, errors.New("invalid sign-in policy")
	}
	return accountFileContent{accounts, invites, teamName, doc.MembersCanInvite, doc.OIDCJoin, doc.OIDCGroup, doc.OIDCService}, nil
}

// stored validates one account. identities holds the identities of the
// accounts before it, so no identity is linked twice.
func (a accountJSON) stored(version int, operatorID string, submitters, configured, identities map[string]bool) (storedAccount, error) {
	invalid := errors.New("invalid web password account")
	salt, saltErr := hex.DecodeString(a.Salt)
	hash, hashErr := hex.DecodeString(a.PasswordHash)
	if !webUsernamePattern.MatchString(a.Username) || saltErr != nil || hashErr != nil || len(salt) != 16 || len(hash) != 32 {
		return storedAccount{}, invalid
	}
	account := storedAccount{Username: a.Username, PrincipalID: a.PrincipalID, Salt: salt, Hash: hash, Enabled: true}
	if version == 1 {
		if a.Email != "" || a.SessionRevision != "" || a.Role != nil || a.DisplayName != nil || a.Enabled != nil || a.MustChangePassword != nil || a.CreatedAt != nil || a.InvitedBy != nil || a.TOTP != nil || a.NoPassword != nil || a.Identities != nil {
			return storedAccount{}, invalid
		}
		switch {
		case a.PrincipalID == operatorID:
			account.Role = "operator"
		case submitters[a.PrincipalID]:
			account.Role = "submitter"
		default:
			return storedAccount{}, invalid
		}
		return account, nil
	}
	if a.Role == nil || a.Enabled == nil {
		return storedAccount{}, invalid
	}
	account.Role, account.Enabled = *a.Role, *a.Enabled
	account.Email, account.SessionRevision = a.Email, a.SessionRevision
	if a.MustChangePassword != nil {
		account.MustChange = *a.MustChangePassword
	}
	if a.DisplayName != nil {
		account.DisplayName = *a.DisplayName
	}
	if a.CreatedAt != nil {
		account.CreatedAt = *a.CreatedAt
	}
	if a.InvitedBy != nil {
		if account.InvitedBy = *a.InvitedBy; !webUsernamePattern.MatchString(account.InvitedBy) {
			return storedAccount{}, invalid
		}
	}
	if a.TOTP != nil {
		state, err := a.TOTP.stored()
		if err != nil {
			return storedAccount{}, invalid
		}
		account.TwoStep = state
	}
	if a.NoPassword != nil {
		account.NoPassword = *a.NoPassword
	}
	linked, err := parseIdentities(a.Identities, identities)
	if err != nil {
		return storedAccount{}, invalid
	}
	account.Identities = linked
	switch {
	case account.Role == "operator":
		if account.DisplayName != "" && !ValidTeammateName(account.DisplayName) || a.PrincipalID != operatorID || !account.Enabled || account.MustChange || account.NoPassword {
			return storedAccount{}, invalid
		}
	case account.Role == "submitter" && submitters[a.PrincipalID]:
	case account.Role == "submitter" && a.PrincipalID == TeammatePrincipalPrefix+a.Username && a.PrincipalID != operatorID && !configured[a.PrincipalID]:
		if !ValidTeammateName(account.DisplayName) {
			return storedAccount{}, invalid
		}
		account.teammate = true
	default:
		return storedAccount{}, invalid
	}
	return account, nil
}

func (s *AccountStore) AdminName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() == nil {
		for _, a := range s.accounts {
			if a.Role == "operator" {
				return a.DisplayName
			}
		}
	}
	return ""
}

// OnAgentNames installs the list of agent names people may not take. Set it before serving requests.
func (s *AccountStore) OnAgentNames(names func() []string) {
	s.agentNames = names
}

// agents reads the agent names. Call it before taking mu, so no other lock is taken under it.
func (s *AccountStore) agents() []string {
	if s.agentNames == nil {
		return nil
	}
	return s.agentNames()
}

// nameFreeLocked checks a name the person with principalID picks for themselves.
// Removed teammates keep their names, because their past work still shows them. The caller holds mu.
func (s *AccountStore) nameFreeLocked(name, present, principalID string, agents []string) error {
	used := configuredNames(s.configured)
	for _, account := range s.accounts {
		used = append(used, usedName{account.PrincipalID, account.DisplayName}, usedName{account.PrincipalID, account.Username})
	}
	return checkNameFree(name, present, principalID, principalID == s.operatorID, used, agents)
}

// SetAdminName changes the operator's shown name. The caller trims and validates name.
func (s *AccountStore) SetAdminName(name string) error {
	agents := s.agents()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureLoadedLocked(); err != nil {
		return err
	}
	next := slices.Clone(s.accounts)
	found := false
	for i, a := range next {
		if a.Role == "operator" {
			if err := s.nameFreeLocked(name, a.DisplayName, a.PrincipalID, agents); err != nil {
				return err
			}
			next[i].DisplayName = name
			found = true
		}
	}
	if !found {
		return errAccountsUnavailable
	}
	return s.commitLocked(next, s.invites)
}

// SetTeammateName changes the shown name of an enabled teammate. The caller trims
// and validates name.
func (s *AccountStore) SetTeammateName(username, name string) error {
	agents := s.agents()
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.teammateLocked(username)
	if err != nil {
		return err
	}
	if !s.accounts[index].Enabled {
		return errTeammateRemoved
	}
	if err := s.nameFreeLocked(name, s.accounts[index].DisplayName, s.accounts[index].PrincipalID, agents); err != nil {
		return err
	}
	next := slices.Clone(s.accounts)
	next[index].DisplayName = name
	return s.commitLocked(next, s.invites)
}

func ValidTeammateName(name string) bool {
	return validName(name, maxTeammateNameRunes)
}

func validName(name string, maxRunes int) bool {
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxRunes {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func startingPassword() (string, error) {
	limit := big.NewInt(int64(len(startingPasswordAlphabet)))
	out := make([]byte, startingPasswordLength)
	for i := range out {
		n, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		out[i] = startingPasswordAlphabet[n.Int64()]
	}
	return string(out), nil
}

func hashPassword(password string) (salt, hash []byte, err error) {
	salt = make([]byte, 16)
	if _, err = rand.Read(salt); err != nil {
		return nil, nil, err
	}
	hash, err = pbkdf2.Key(sha256.New, password, salt, PasswordIterations, 32)
	return salt, hash, err
}
