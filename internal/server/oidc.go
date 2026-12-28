package restserver

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"
)

func validSignInPolicy(join, group string) bool {
	return (join == "invited" || join == "everyone") && group == strings.TrimSpace(group) && len(group) <= 255 && printable(group)
}

func (s *AccountStore) BindSignInService(fingerprint string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activeService = fingerprint
}

func (s *AccountStore) joinLocked() string {
	// Keep enforcing the group even when the saved service is unknown or has changed.
	if s.activeService == "" || s.oidcService != s.activeService {
		return "invited"
	}
	return s.oidcJoin
}

type SignInPolicy struct{ Join, Group, Revision string }

func (s *AccountStore) policyLocked() SignInPolicy {
	join := s.joinLocked()
	revision := sha256.Sum256([]byte(s.activeService + "\x00" + join + "\x00" + s.oidcGroup))
	return SignInPolicy{join, s.oidcGroup, fmt.Sprintf("%x", revision)}
}

func (s *AccountStore) SignInPolicy() (SignInPolicy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return SignInPolicy{}, errAccountsUnavailable
	}
	return s.policyLocked(), nil
}

func (s *AccountStore) SetSignInPolicy(join, group, revision string) (SignInPolicy, error) {
	if !validSignInPolicy(join, group) || revision == "" {
		return SignInPolicy{}, &AccountError{Code: "invalid_policy", Message: "Check the join rule and group."}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return SignInPolicy{}, errAccountsUnavailable
	}
	if revision != s.policyLocked().Revision {
		return SignInPolicy{}, &AccountError{Code: "policy_changed", Message: "Someone else changed these settings."}
	}
	if s.activeService == "" {
		return SignInPolicy{}, &AccountError{Code: "invalid_policy", Message: "Team sign-in is off."}
	}
	oldJoin, oldGroup, oldService := s.oidcJoin, s.oidcGroup, s.oidcService
	s.oidcJoin, s.oidcGroup, s.oidcService = join, group, s.activeService
	if err := s.commitLocked(s.accounts, s.invites); err != nil {
		s.oidcJoin, s.oidcGroup, s.oidcService = oldJoin, oldGroup, oldService
		return SignInPolicy{}, err
	}
	return s.policyLocked(), nil
}

func (s *AccountStore) groupAllowedLocked(id Identity) bool {
	return id.Provider != "oidc" || s.oidcGroup == "" || slices.Contains(id.Groups, s.oidcGroup)
}

func (s *AccountStore) canJoinOIDCLocked(id Identity, username string) bool {
	return s.joinLocked() == "everyone" && s.usernameFreeLocked(username) == nil && checkEmail(s.accounts, id.Label, username) == nil
}

func (s *AccountStore) joinOIDCLocked(id Identity, agents []string, username string, salt, hash []byte) bool {
	principal := TeammatePrincipalPrefix + username
	name := strings.TrimSpace(id.DisplayName)
	if strings.Contains(name, "@") || !ValidTeammateName(name) || s.nameFreeLocked(name, "", principal, agents) != nil {
		name = username
	}
	now := s.clock().UTC().Format(time.RFC3339)
	record := storedAccount{Username: username, PrincipalID: principal, Role: "submitter", Salt: salt, Hash: hash, NoPassword: true, DisplayName: name, Enabled: true, CreatedAt: now, Identities: []storedIdentity{{Identity: id, LinkedAt: now}}, teammate: true}
	return s.commitLocked(append(slices.Clone(s.accounts), record), s.invites) == nil
}
