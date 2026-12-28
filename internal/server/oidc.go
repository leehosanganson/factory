package restserver

import (
	"cmp"
	"crypto/rand"
	"slices"
	"strings"
	"time"
)

func validSignInPolicy(join, group string) bool {
	return (join == "invited" || join == "everyone") && group == strings.TrimSpace(group) && len(group) <= 255 && printable(group)
}

func (s *AccountStore) SignInPolicy() (join, group string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return "", "", errAccountsUnavailable
	}
	return cmp.Or(s.oidcJoin, "invited"), s.oidcGroup, nil
}

func (s *AccountStore) SetSignInPolicy(join, group string) error {
	if !validSignInPolicy(join, group) {
		return &AccountError{Code: "invalid_policy", Message: "Check the join rule and group."}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return errAccountsUnavailable
	}
	oldJoin, oldGroup := s.oidcJoin, s.oidcGroup
	s.oidcJoin, s.oidcGroup = join, group
	if err := s.commitLocked(s.accounts, s.invites); err != nil {
		s.oidcJoin, s.oidcGroup = oldJoin, oldGroup
		return err
	}
	return nil
}

func (s *AccountStore) groupAllowedLocked(id Identity) bool {
	return id.Provider != "oidc" || s.oidcGroup == "" || slices.Contains(id.Groups, s.oidcGroup)
}

// Keep lookup and creation under the same lock. Even disabled and removed
// accounts reserve their subject. Email can block a join, never grant it.
func (s *AccountStore) joinOIDCLocked(id Identity, agents []string) bool {
	username := "member-" + rand.Text()[:12]
	if s.usernameFreeLocked(username) != nil || checkEmail(s.accounts, id.Label, username) != nil {
		return false
	}
	principal := TeammatePrincipalPrefix + username
	name := strings.TrimSpace(id.DisplayName)
	if !ValidTeammateName(name) || s.nameFreeLocked(name, "", principal, agents) != nil {
		name = username
	}
	salt, hash, err := hashPassword(rand.Text())
	if err != nil {
		return false
	}
	now := s.clock().UTC().Format(time.RFC3339)
	record := storedAccount{Username: username, PrincipalID: principal, Role: "submitter", Salt: salt, Hash: hash, NoPassword: true, DisplayName: name, Enabled: true, CreatedAt: now, Identities: []storedIdentity{{Identity: id, LinkedAt: now}}, teammate: true}
	return s.commitLocked(append(slices.Clone(s.accounts), record), s.invites) == nil
}
