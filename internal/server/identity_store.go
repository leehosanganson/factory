package restserver

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxIdentitySubjectBytes = 255
	maxIdentityLabelBytes   = 320
)

// identityProviders are the sign-in providers an account can link.
var identityProviders = map[string]bool{"google": true, "github": true, "oidc": true}

var identityFieldNames = map[string]bool{"provider": true, "issuer": true, "subject": true, "label": true, "linked_at": true}

var (
	// errIdentityTaken does not say which account holds the identity.
	errIdentityTaken = &AccountError{Code: "identity_taken", Message: "That sign-in can't be linked to this account. Use a different one."}
	// errTeamRefused says nothing about which account, email or group was in the way.
	errTeamRefused = &AccountError{Code: "team_refused", Message: "Team sign-in was refused. Ask your admin."}
	errNoPassword  = &AccountError{Code: "no_password", Message: "Your account has no password, so this change can't be confirmed. Ask your Factory admin to reset your password, then try again."}
)

// Identity identifies a provider account. Only the subject and issuer identify
// an OIDC account. Label is what the person recognises it by, such as an email
// address or a login, and is shown only to the account's owner.
type Identity struct {
	Provider    string
	Subject     string
	Issuer      string
	Groups      []string // Checked at admission, never written to disk.
	DisplayName string
	Label       string
}

// LinkedIdentity is an identity as its account's owner sees it.
type LinkedIdentity struct {
	Issuer   string
	Provider string
	Label    string
	LinkedAt string
}

type storedIdentity struct {
	Identity
	LinkedAt string
}

type identityJSON struct {
	Provider string `json:"provider"`
	Issuer   string `json:"issuer,omitempty"`
	Subject  string `json:"subject"`
	Label    string `json:"label"`
	LinkedAt string `json:"linked_at"`
}

// ConfirmPassword checks username's password before a sign-in provider is
// linked, and returns the account's credential. LinkIdentity refuses the link
// when the account changed since, such as a password change or a reset.
func (s *AccountStore) ConfirmPassword(username, password string) (string, error) {
	index, unlock, err := s.lockAfterPassword(username, password, func(storedAccount) error { return nil })
	if err != nil {
		return "", err
	}
	defer unlock()
	return s.accounts[index].credential(), nil
}

// OnIdentityChange installs the session store's admission check before serving requests.
// Change it before writing the account file: on failure, never leave an unlinked session usable.
func (s *AccountStore) OnIdentityChange(change func(provider, username, link string) error) {
	s.changeLink = change
}

func (i storedIdentity) fingerprint() string {
	subject := i.Subject
	if i.Issuer != "" {
		subject = i.Issuer + "\x00" + subject
	}
	sum := sha256.Sum256([]byte(subject + "\x00" + i.LinkedAt))
	return hex.EncodeToString(sum[:])
}

// LinkIdentity links identity to username, whose credential must still be the
// one ConfirmPassword returned. An identity links to one account, and an
// account links one identity per provider.
func (s *AccountStore) LinkIdentity(username, credential string, identity Identity) error {
	if !validIdentity(identity) {
		return errIdentityTaken
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.enabledAccountLocked(username)
	if err != nil {
		return err
	}
	if s.accounts[index].credential() != credential {
		return &AccountError{Code: "changed_elsewhere", Message: "Your account was changed elsewhere. Sign in again."}
	}
	if slices.ContainsFunc(s.accounts[index].Identities, func(linked storedIdentity) bool { return linked.Provider == identity.Provider }) {
		return &AccountError{Code: "provider_linked", Message: "Your account already has a " + providerName(identity.Provider) + " account linked. Unlink it first."}
	}
	if !s.groupAllowedLocked(identity) || s.identityIndexLocked(identity) >= 0 {
		return errIdentityTaken
	}
	next := slices.Clone(s.accounts)
	linked := storedIdentity{Identity: identity, LinkedAt: s.clock().UTC().Format(time.RFC3339Nano)}
	if s.changeLink != nil {
		if err := s.changeLink(identity.Provider, username, linked.fingerprint()); err != nil {
			return err
		}
	}
	next[index].Identities = append(slices.Clone(next[index].Identities), linked)
	return s.commitLocked(next, s.invites)
}

// UnlinkIdentity removes username's linked identity at provider when password
// is the account's password.
func (s *AccountStore) UnlinkIdentity(username, password, provider string) error {
	index, unlock, err := s.lockAfterPassword(username, password, func(record storedAccount) error {
		if !slices.ContainsFunc(record.Identities, func(linked storedIdentity) bool { return linked.Provider == provider }) {
			return &AccountError{Code: "not_linked", Message: "No " + providerName(provider) + " account is linked. Reload the page."}
		}
		return nil
	})
	if err != nil {
		return err
	}
	defer unlock()
	if s.changeLink != nil {
		if err := s.changeLink(provider, username, ""); err != nil {
			return err
		}
	}
	next := slices.Clone(s.accounts)
	next[index].Identities = slices.DeleteFunc(slices.Clone(next[index].Identities), func(linked storedIdentity) bool { return linked.Provider == provider })
	return s.commitLocked(next, s.invites)
}

// SignInIdentity finds the enabled account linked to the identity. The
// returned account still needs the second step when two-step sign-in is on.
func (s *AccountStore) SignInIdentity(identity Identity) (Account, bool) {
	return s.signInIdentity(identity, hashPassword)
}

func (s *AccountStore) signInIdentity(identity Identity, hash func(string) ([]byte, []byte, error)) (Account, bool) {
	if !validIdentity(identity) {
		return Account{}, false
	}
	var agents []string
	if identity.Provider == "oidc" {
		agents = s.agents()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil || !s.groupAllowedLocked(identity) {
		return Account{}, false
	}
	provider := identity.Provider
	index := s.identityIndexLocked(identity)
	if index < 0 && provider == "oidc" && s.joinLocked() == "everyone" {
		username := "member-" + rand.Text()[:12]
		if !s.canJoinOIDCLocked(identity, username) {
			return Account{}, false
		}
		// Even passwordless records require a salt and hash. Recheck after
		// dropping the lock: another request may have joined or changed policy.
		s.mu.Unlock()
		salt, digest, err := hash(rand.Text())
		s.mu.Lock()
		if err != nil || s.ensureLoadedLocked() != nil || !s.groupAllowedLocked(identity) {
			return Account{}, false
		}
		index = s.identityIndexLocked(identity)
		if index < 0 {
			if !s.canJoinOIDCLocked(identity, username) || !s.joinOIDCLocked(identity, agents, username, salt, digest) {
				return Account{}, false
			}
			index = len(s.accounts) - 1
		}
	}
	if index < 0 || !s.accounts[index].Enabled {
		return Account{}, false
	}
	record := s.accounts[index]
	i := slices.IndexFunc(record.Identities, func(link storedIdentity) bool { return link.Provider == provider })
	var groups []string
	if provider == "oidc" && record.TwoStep != nil {
		groups = slices.Clone(identity.Groups)
	}
	return Account{pendingGroups: groups, Provider: provider, Link: record.Identities[i].fingerprint(), Username: record.Username, Principal: Principal{ID: record.PrincipalID, Role: record.Role}, generation: s.generation, credential: record.credential(), secondStep: record.TwoStep != nil}, true
}

// LinkedIdentities lists username's linked identities.
func (s *AccountStore) LinkedIdentities(username string) []LinkedIdentity {
	s.mu.Lock()
	defer s.mu.Unlock()
	linked := []LinkedIdentity{}
	if s.ensureLoadedLocked() != nil {
		return linked
	}
	if index := s.indexLocked(username); index >= 0 {
		for _, identity := range s.accounts[index].Identities {
			linked = append(linked, LinkedIdentity{Issuer: identity.Issuer, Provider: identity.Provider, Label: identity.Label, LinkedAt: identity.LinkedAt})
		}
	}
	return linked
}

// HasPassword reports whether username can sign in with a password. A teammate
// who accepted an invite through a sign-in provider has none until an admin
// resets it.
func (s *AccountStore) HasPassword(username string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return false
	}
	index := s.indexLocked(username)
	return index >= 0 && !s.accounts[index].NoPassword
}

// CheckInviteChoices reports whether token is a pending invite that name and
// username can accept, so a sign-in provider round trip starts only when the accept can
// work. AcceptInviteWithIdentity checks again.
func (s *AccountStore) CheckInviteChoices(token string, name *string, username string) error {
	agents := s.agents()
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.pendingInviteLocked(token)
	if err != nil {
		return err
	}
	chosen, err := chosenInviteeName(name)
	if err != nil {
		return err
	}
	if !webUsernamePattern.MatchString(username) {
		return errInvalidUsername
	}
	if err := s.usernameFreeLocked(username); err != nil {
		return err
	}
	return s.inviteeNameFreeLocked(s.invites[index], chosen, username, agents)
}

// AcceptInviteWithIdentity creates an enabled teammate with the chosen name and
// username, linked to identity and without a password, and uses up the invite, in one
// file write. The teammate signs in through the provider; an admin reset gives
// them a password.
func (s *AccountStore) AcceptInviteWithIdentity(token string, name *string, username string, identity Identity) (Account, error) {
	agents := s.agents()
	if !validIdentity(identity) {
		if identity.Provider == "oidc" {
			return Account{}, errTeamRefused
		}
		return Account{}, errIdentityTaken
	}
	// The hash of a random secret matches no password; NoPassword makes that explicit.
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return Account{}, errAccountsUnavailable
	}
	salt, hash, err := hashPassword(hex.EncodeToString(random))
	if err != nil {
		return Account{}, errAccountsUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.pendingInviteLocked(token)
	if err != nil {
		return Account{}, err
	}
	chosen, err := chosenInviteeName(name)
	if err != nil {
		return Account{}, err
	}
	if !webUsernamePattern.MatchString(username) {
		return Account{}, errInvalidUsername
	}
	if err := s.usernameFreeLocked(username); err != nil {
		return Account{}, err
	}
	if err := s.inviteeNameFreeLocked(s.invites[index], chosen, username, agents); err != nil {
		return Account{}, err
	}
	taken := s.identityIndexLocked(identity) >= 0
	if identity.Provider == "oidc" && (!s.groupAllowedLocked(identity) || taken || checkEmail(s.accounts, identity.Label, username) != nil) {
		return Account{}, errTeamRefused
	}
	if taken {
		return Account{}, errIdentityTaken
	}
	now := s.clock().UTC().Truncate(time.Second)
	record := storedAccount{Username: username, PrincipalID: TeammatePrincipalPrefix + username, Role: "submitter", Salt: salt, Hash: hash, NoPassword: true, DisplayName: cmp.Or(chosen, s.invites[index].Name, username), Enabled: true, CreatedAt: now.Format(time.RFC3339), InvitedBy: s.invites[index].CreatedBy, Identities: []storedIdentity{{Identity: identity, LinkedAt: now.Format(time.RFC3339)}}, teammate: true}
	invites := slices.Clone(s.invites)
	invites[index].UsedAt, invites[index].UsedBy = now, username
	if err := s.commitLocked(append(slices.Clone(s.accounts), record), invites); err != nil {
		return Account{}, err
	}
	return Account{Provider: identity.Provider, Link: record.Identities[0].fingerprint(), Username: username, Principal: Principal{ID: record.PrincipalID, Role: record.Role}, generation: s.generation, credential: record.credential()}, nil
}

// identityIndexLocked returns the index of the account linked to the identity,
// enabled or not, so a removed teammate's identity stays reserved. The caller holds mu.
func (s *AccountStore) identityIndexLocked(id Identity) int {
	return slices.IndexFunc(s.accounts, func(account storedAccount) bool {
		return slices.ContainsFunc(account.Identities, func(linked storedIdentity) bool {
			return linked.Provider == id.Provider && linked.Issuer == id.Issuer && linked.Subject == id.Subject
		})
	})
}

func validIdentity(identity Identity) bool {
	return (identity.Provider == "oidc") == (identity.Issuer != "") && printable(identity.Issuer) && len(identity.Issuer) <= maxOIDCIssuerBytes && identityProviders[identity.Provider] && identity.Subject != "" && len(identity.Subject) <= maxIdentitySubjectBytes && printable(identity.Subject) && len(identity.Label) <= maxIdentityLabelBytes && printable(identity.Label)
}

func printable(text string) bool {
	if !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func providerName(provider string) string {
	if provider == "oidc" {
		return "team service"
	}
	if provider == "github" {
		return "GitHub"
	}
	return "Google"
}

func (i storedIdentity) json() identityJSON {
	return identityJSON{Issuer: i.Issuer, Provider: i.Provider, Subject: i.Subject, Label: i.Label, LinkedAt: i.LinkedAt}
}

// parseIdentities validates an account's identities: known providers, one per
// provider, each held by no other account in seen.
func parseIdentities(raw []identityJSON, seen map[string]bool) ([]storedIdentity, error) {
	invalid := errors.New("invalid identity")
	providers := map[string]bool{}
	identities := make([]storedIdentity, 0, len(raw))
	for _, item := range raw {
		identity := Identity{Issuer: item.Issuer, Provider: item.Provider, Subject: item.Subject, Label: item.Label}
		key := item.Provider + "\x00" + item.Issuer + "\x00" + item.Subject
		if _, err := time.Parse(time.RFC3339, item.LinkedAt); err != nil || !validIdentity(identity) || providers[item.Provider] || seen[key] {
			return nil, invalid
		}
		providers[item.Provider], seen[key] = true, true
		identities = append(identities, storedIdentity{Identity: identity, LinkedAt: item.LinkedAt})
	}
	return identities, nil
}
