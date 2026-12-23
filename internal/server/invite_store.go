package restserver

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"
)

const (
	// DefaultInviteDays is how long an invite works when the operator does not choose.
	DefaultInviteDays = 7
	// MaxInviteDays is the longest an invite can work.
	MaxInviteDays = 14
	// maxMemberInviteDays and maxMemberInvites bound the invites of everyone but the operator.
	maxMemberInviteDays = 7
	maxMemberInvites    = 5
	maxPendingInvites   = 50
	// maxStoredInvites bounds the file: pending invites plus used or revoked ones kept until their expiry.
	maxStoredInvites = 200
	inviteTokenBytes = 32
	inviteIDBytes    = 8
	// maxInviteTokenLength refuses absurd input before any work; a real token is 43 characters.
	maxInviteTokenLength = 128
)

var inviteFieldNames = map[string]bool{"id": true, "token_hash": true, "name": true, "created_by": true, "created_at": true, "expires_at": true, "used_at": true, "used_by": true, "revoked_at": true}

var errMembersCannotInvite = &AccountError{Code: "forbidden", Message: "Only the admin can invite people here."}

// errInviteInvalid is the one refusal for an expired, used, revoked or unknown
// invite, so the reply never says which it was.
var errInviteInvalid = &AccountError{Code: "invite_invalid", Message: "This invite link doesn't work any more. Ask the person who invited you for a new one."}

// Invite is a pending invite as the operator or the person who made it sees it. It carries no token material.
type Invite struct {
	ID        string
	Name      string
	CreatedBy string
	CreatedAt time.Time
	ExpiresAt time.Time
	// FromMember is set in a list for an invite that somebody other than the operator made.
	FromMember bool
}

// InviteCheck is what the invite page may show someone who holds a working link.
type InviteCheck struct {
	Invite
	// Inviter is the shown name of the person who made the invite, or "" when they have none.
	Inviter string
	// Team is the name of this server's team, or "".
	Team string
}

type inviteJSON struct {
	ID        string  `json:"id"`
	TokenHash string  `json:"token_hash"`
	Name      *string `json:"name,omitempty"`
	CreatedBy string  `json:"created_by"`
	CreatedAt string  `json:"created_at"`
	ExpiresAt string  `json:"expires_at"`
	UsedAt    *string `json:"used_at,omitempty"`
	UsedBy    *string `json:"used_by,omitempty"`
	RevokedAt *string `json:"revoked_at,omitempty"`
}

// storedInvite keeps only the SHA-256 of the token, so the file cannot recreate
// a link. A used or revoked invite stays until its expiry and is then dropped.
type storedInvite struct {
	ID        string
	TokenHash []byte
	Name      string
	CreatedBy string
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    time.Time
	UsedBy    string
	RevokedAt time.Time
}

func (i storedInvite) pending(now time.Time) bool {
	return i.UsedAt.IsZero() && i.RevokedAt.IsZero() && now.Before(i.ExpiresAt)
}

func (i storedInvite) view() Invite {
	return Invite{ID: i.ID, Name: i.Name, CreatedBy: i.CreatedBy, CreatedAt: i.CreatedAt, ExpiresAt: i.ExpiresAt}
}

// CreateInvite records a one-time invite that works for days days and returns
// its token once. Only the token's hash is stored. While members can invite, everyone
// but the operator may have only a few invites open, each for a shorter time.
func (s *AccountStore) CreateInvite(name, createdBy string, days int) (Invite, string, error) {
	name = strings.TrimSpace(name)
	if name != "" && !ValidTeammateName(name) {
		return Invite{}, "", &AccountError{Code: "invalid_name", Message: "Use a name of up to 80 characters, or leave it empty."}
	}
	if days < 1 || days > MaxInviteDays {
		return Invite{}, "", &AccountError{Code: "invalid_expiry", Message: "Choose an expiry of 1 to 14 days."}
	}
	if !webUsernamePattern.MatchString(createdBy) {
		return Invite{}, "", errAccountsUnavailable
	}
	secret, id := make([]byte, inviteTokenBytes), make([]byte, inviteIDBytes)
	if _, err := rand.Read(secret); err != nil {
		return Invite{}, "", errAccountsUnavailable
	}
	if _, err := rand.Read(id); err != nil {
		return Invite{}, "", errAccountsUnavailable
	}
	token := base64.RawURLEncoding.EncodeToString(secret)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureLoadedLocked(); err != nil {
		return Invite{}, "", errAccountsUnavailable
	}
	if !s.canInviteLocked(createdBy) {
		return Invite{}, "", errMembersCannotInvite
	}
	member := !s.operatorLocked(createdBy)
	if member && days > maxMemberInviteDays {
		return Invite{}, "", &AccountError{Code: "invalid_expiry", Message: "Choose an expiry of 1 to 7 days."}
	}
	now := s.clock().UTC().Truncate(time.Second)
	pending, stored, own := 0, 0, 0
	for _, invite := range s.invites {
		if s.usableLocked(invite, now) {
			pending++
			if invite.CreatedBy == createdBy {
				own++
			}
		}
		// The next write drops invites past their expiry, so they do not count.
		if now.Before(invite.ExpiresAt) {
			stored++
		}
	}
	if member && own >= maxMemberInvites {
		return Invite{}, "", &AccountError{Code: "invite_limit", Message: "You have 5 open invites, the most you can have. Revoke one to make another."}
	}
	if member && pending >= maxPendingInvites {
		return Invite{}, "", &AccountError{Code: "invite_limit", Message: "This server has 50 invites waiting, the most it can hold. Ask the admin to revoke some."}
	}
	if pending >= maxPendingInvites {
		return Invite{}, "", &AccountError{Code: "invite_limit", Message: "This server has 50 invites waiting. Revoke one before creating another."}
	}
	if stored >= maxStoredInvites {
		// Used and revoked invites are kept until their expiry, so revoking does not free room here.
		return Invite{}, "", &AccountError{Code: "invite_limit", Message: "Too many invites were created recently. Used and revoked invites count until their link would have expired. Wait for older invites to expire, then try again."}
	}
	if len(s.accounts) >= MaxWebAccounts {
		return Invite{}, "", &AccountError{Code: "account_limit", Message: "This server has reached its limit of 100 accounts, including removed teammates."}
	}
	record := storedInvite{ID: hex.EncodeToString(id), TokenHash: inviteTokenHash(token), Name: name, CreatedBy: createdBy, CreatedAt: now, ExpiresAt: now.Add(time.Duration(days) * 24 * time.Hour)}
	if err := s.commitLocked(s.accounts, append(slices.Clone(s.invites), record)); err != nil {
		return Invite{}, "", err
	}
	return record.view(), token, nil
}

// PendingInvites lists the invites that can still be used, oldest first: all of
// them for the operator, and only viewer's own for anyone else. The caller says who
// is the operator, because an operator signed in without an account has no username.
func (s *AccountStore) PendingInvites(viewer string, operator bool) []Invite {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return nil
	}
	now := s.clock()
	invites := []Invite{}
	for _, invite := range s.invites {
		if s.usableLocked(invite, now) && (operator || invite.CreatedBy == viewer) {
			view := invite.view()
			view.FromMember = !s.operatorLocked(invite.CreatedBy)
			invites = append(invites, view)
		}
	}
	return invites
}

// RevokeInvite stops a pending invite from working. Only the operator can revoke
// another person's invite; to anyone else it does not exist.
func (s *AccountStore) RevokeInvite(id, by string, operator bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureLoadedLocked(); err != nil {
		return errAccountsUnavailable
	}
	now := s.clock()
	index := slices.IndexFunc(s.invites, func(invite storedInvite) bool {
		return invite.ID == id && s.usableLocked(invite, now) && (operator || invite.CreatedBy == by)
	})
	if index < 0 {
		return &AccountError{Code: "not_found", Message: "That invite is no longer waiting. Reload the page to see the current list."}
	}
	if !s.operatorLocked(s.invites[index].CreatedBy) {
		// Dropped, not kept as revoked: a member must not fill the file by making and revoking invites.
		return s.commitLocked(s.accounts, slices.Delete(slices.Clone(s.invites), index, index+1))
	}
	next := slices.Clone(s.invites)
	next[index].RevokedAt = now.UTC().Truncate(time.Second)
	return s.commitLocked(s.accounts, next)
}

// CheckInvite reports whether token names a pending invite, so the invite page
// can say at once when a link no longer works. Only for a pending invite does it
// also return who made it and the team name.
func (s *AccountStore) CheckInvite(token string) (InviteCheck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.pendingInviteLocked(token)
	if err != nil {
		return InviteCheck{}, err
	}
	invite := s.invites[index]
	return InviteCheck{Invite: invite.view(), Inviter: s.inviterLocked(invite.CreatedBy), Team: s.teamName}, nil
}

// chosenInviteeName cleans the name an invited person chose for themselves. A
// nil name, from a page that does not ask for one, stays empty, and the account
// is then named by the invite or the username.
func chosenInviteeName(name *string) (string, error) {
	if name == nil {
		return "", nil
	}
	chosen := strings.TrimSpace(*name)
	if !ValidTeammateName(chosen) {
		return "", errInvalidName
	}
	return chosen, nil
}

// inviteeNameFreeLocked checks the name a person joins with: the one they chose or, when neither they
// nor the invite gave one, the username. A name the admin put on the invite is not checked, but one
// from a member is, so a member cannot make an account that carries somebody else's name. The caller holds mu.
func (s *AccountStore) inviteeNameFreeLocked(invite storedInvite, chosen, username string, agents []string) error {
	if chosen == "" && invite.Name != "" && s.operatorLocked(invite.CreatedBy) {
		return nil
	}
	return s.nameFreeLocked(cmp.Or(chosen, invite.Name, username), "", TeammatePrincipalPrefix+username, agents)
}

// AcceptInvite creates an enabled teammate with the chosen name, username and
// password and uses up the invite, in one file write. A refused choice leaves
// the invite pending. Of several accepts of one invite, only one creates an
// account.
func (s *AccountStore) AcceptInvite(token string, name *string, username, password string) (Account, error) {
	agents := s.agents()
	s.mu.Lock()
	_, err := s.pendingInviteLocked(token)
	s.mu.Unlock()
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
	if len(password) < minPasswordBytes || len(password) > maxPasswordBytes {
		return Account{}, &AccountError{Code: "invalid_password", Message: "Use a password of 16 to 1024 characters."}
	}
	salt, hash, err := hashPassword(password)
	if err != nil {
		return Account{}, errAccountsUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// The invite is looked up again: another accept may have used it while the password was hashed.
	index, err := s.pendingInviteLocked(token)
	if err != nil {
		return Account{}, err
	}
	if err := s.usernameFreeLocked(username); err != nil {
		return Account{}, err
	}
	if err := s.inviteeNameFreeLocked(s.invites[index], chosen, username, agents); err != nil {
		return Account{}, err
	}
	now := s.clock().UTC().Truncate(time.Second)
	record := storedAccount{Username: username, PrincipalID: TeammatePrincipalPrefix + username, Role: "submitter", Salt: salt, Hash: hash, DisplayName: cmp.Or(chosen, s.invites[index].Name, username), Enabled: true, CreatedAt: now.Format(time.RFC3339), InvitedBy: s.invites[index].CreatedBy, teammate: true}
	invites := slices.Clone(s.invites)
	invites[index].UsedAt, invites[index].UsedBy = now, username
	if err := s.commitLocked(append(slices.Clone(s.accounts), record), invites); err != nil {
		return Account{}, err
	}
	return Account{Username: username, Principal: Principal{ID: record.PrincipalID, Role: record.Role}, generation: s.generation, credential: record.credential()}, nil
}

// pendingInviteLocked finds the invite that token can still use. Every stored hash is
// compared in constant time, so the time taken does not depend on which
// invite, if any, matched. The caller holds mu.
func (s *AccountStore) pendingInviteLocked(token string) (int, error) {
	if token == "" || len(token) > maxInviteTokenLength {
		return -1, errInviteInvalid
	}
	if err := s.ensureLoadedLocked(); err != nil {
		return -1, errAccountsUnavailable
	}
	want := inviteTokenHash(token)
	now := s.clock()
	found := -1
	for i, invite := range s.invites {
		if subtle.ConstantTimeCompare(invite.TokenHash, want) == 1 && s.usableLocked(invite, now) {
			found = i
		}
	}
	if found < 0 {
		return -1, errInviteInvalid
	}
	return found, nil
}

func inviteTokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func (i storedInvite) json() inviteJSON {
	out := inviteJSON{ID: i.ID, TokenHash: hex.EncodeToString(i.TokenHash), CreatedBy: i.CreatedBy, CreatedAt: i.CreatedAt.UTC().Format(time.RFC3339), ExpiresAt: i.ExpiresAt.UTC().Format(time.RFC3339)}
	if i.Name != "" {
		name := i.Name
		out.Name = &name
	}
	if !i.UsedAt.IsZero() {
		usedAt, usedBy := i.UsedAt.UTC().Format(time.RFC3339), i.UsedBy
		out.UsedAt, out.UsedBy = &usedAt, &usedBy
	}
	if !i.RevokedAt.IsZero() {
		revokedAt := i.RevokedAt.UTC().Format(time.RFC3339)
		out.RevokedAt = &revokedAt
	}
	return out
}

// parseInvites validates the invites of an account file. Only version 2 files hold invites.
func parseInvites(version int, raw []inviteJSON) ([]storedInvite, error) {
	invalid := errors.New("invalid invite")
	if len(raw) > 0 && version != 2 || len(raw) > maxStoredInvites {
		return nil, invalid
	}
	ids, hashes := map[string]bool{}, map[string]bool{}
	invites := make([]storedInvite, 0, len(raw))
	for _, item := range raw {
		id, idErr := hex.DecodeString(item.ID)
		hash, hashErr := hex.DecodeString(item.TokenHash)
		createdAt, createdErr := time.Parse(time.RFC3339, item.CreatedAt)
		expiresAt, expiresErr := time.Parse(time.RFC3339, item.ExpiresAt)
		if idErr != nil || len(id) != inviteIDBytes || hashErr != nil || len(hash) != sha256.Size || createdErr != nil || expiresErr != nil || !webUsernamePattern.MatchString(item.CreatedBy) || ids[item.ID] || hashes[item.TokenHash] {
			return nil, invalid
		}
		ids[item.ID], hashes[item.TokenHash] = true, true
		invite := storedInvite{ID: item.ID, TokenHash: hash, CreatedBy: item.CreatedBy, CreatedAt: createdAt, ExpiresAt: expiresAt}
		if item.Name != nil {
			if !ValidTeammateName(*item.Name) {
				return nil, invalid
			}
			invite.Name = *item.Name
		}
		if (item.UsedAt == nil) != (item.UsedBy == nil) {
			return nil, invalid
		}
		if item.UsedAt != nil {
			usedAt, err := time.Parse(time.RFC3339, *item.UsedAt)
			if err != nil || !webUsernamePattern.MatchString(*item.UsedBy) {
				return nil, invalid
			}
			invite.UsedAt, invite.UsedBy = usedAt, *item.UsedBy
		}
		if item.RevokedAt != nil {
			revokedAt, err := time.Parse(time.RFC3339, *item.RevokedAt)
			if err != nil {
				return nil, invalid
			}
			invite.RevokedAt = revokedAt
		}
		invites = append(invites, invite)
	}
	return invites, nil
}
