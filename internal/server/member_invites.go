package restserver

import (
	"cmp"
	"slices"
	"time"
)

// MembersCanInvite reports whether the operator lets everyone make invites.
func (s *AccountStore) MembersCanInvite() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ensureLoadedLocked() == nil && s.membersCanInvite
}

// SetMembersCanInvite turns invites made by members on or off. Turning it off
// cancels their open invites for good, in the same file write, and returns how many.
// Turning it on again brings none of them back.
func (s *AccountStore) SetMembersCanInvite(on bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return 0, errAccountsUnavailable
	}
	if on == s.membersCanInvite {
		return 0, nil
	}
	invites, cancelled := s.withoutUnusedLocked(func(invite storedInvite) bool { return !s.operatorLocked(invite.CreatedBy) })
	s.membersCanInvite = on
	if err := s.commitLocked(s.accounts, invites); err != nil {
		return 0, err
	}
	return cancelled, nil
}

// CanInvite reports whether username may make invites now.
func (s *AccountStore) CanInvite(username string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ensureLoadedLocked() == nil && s.canInviteLocked(username)
}

// ShownName is the name to show the operator for the account with username, or ""
// when there is no such account. An account without a name shows its username.
func (s *AccountStore) ShownName(username string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return ""
	}
	index := s.indexLocked(username)
	if index < 0 {
		return ""
	}
	name := s.shownNameLocked(s.accounts[index])
	if name == "" && s.accounts[index].Role == "operator" {
		return "Admin"
	}
	return cmp.Or(name, username)
}

// canInviteLocked is false for an unknown or removed account. The caller holds mu.
func (s *AccountStore) canInviteLocked(username string) bool {
	index := s.indexLocked(username)
	return index >= 0 && s.accounts[index].Enabled && (s.membersCanInvite || s.accounts[index].Role == "operator")
}

func (s *AccountStore) operatorLocked(username string) bool {
	index := s.indexLocked(username)
	return index >= 0 && s.accounts[index].Role == "operator"
}

// usableLocked reports whether invite can still be used, which also needs the person who made
// it to be allowed to invite right now. The caller holds mu.
func (s *AccountStore) usableLocked(invite storedInvite, now time.Time) bool {
	return invite.pending(now) && s.canInviteLocked(invite.CreatedBy)
}

func (s *AccountStore) seesInviteLocked(viewer string, invite storedInvite) bool {
	return invite.CreatedBy == viewer || s.operatorLocked(viewer)
}

// withoutUnusedLocked returns the invites without the unused ones that match, and how many of
// those could still be used. The caller holds mu.
func (s *AccountStore) withoutUnusedLocked(match func(storedInvite) bool) ([]storedInvite, int) {
	now, open := s.clock(), 0
	kept := slices.DeleteFunc(slices.Clone(s.invites), func(invite storedInvite) bool {
		if !invite.UsedAt.IsZero() || !match(invite) {
			return false
		}
		if s.usableLocked(invite, now) {
			open++
		}
		return true
	})
	return kept, open
}
