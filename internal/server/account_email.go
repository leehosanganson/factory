package restserver

import (
	"crypto/rand"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxEmailBytes = 254

var errInvalidEmail = &AccountError{Code: "email_invalid", Message: "Enter a valid email address."}

// Usernames cannot contain @, so the two sign-in names can never overlap.
func validEmail(email string) bool {
	local, domain, _ := strings.Cut(email, "@")
	return len(email) <= maxEmailBytes && local != "" && domain != "" && !strings.Contains(domain, "@") && !slices.Contains(strings.Split(domain, "."), "") && utf8.ValidString(email) && strings.IndexFunc(email, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

func checkEmail(accounts []storedAccount, email, username string) error {
	if email == "" {
		return nil
	}
	if !validEmail(email) {
		return errInvalidEmail
	}
	for _, a := range accounts {
		if a.Username != username && strings.EqualFold(a.Email, email) {
			return &AccountError{Code: "email_taken", Message: "That email address is in use."}
		}
	}
	return nil
}

// LoginName lets sign-in limits count email and username attempts together.
func (s *AccountStore) LoginName(input string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return input
	}
	return s.loginNameLocked(input)
}

func (s *AccountStore) loginNameLocked(input string) string {
	if !strings.Contains(input, "@") {
		return input
	}
	for _, a := range s.accounts {
		if strings.EqualFold(input, a.Email) {
			return a.Username
		}
	}
	return strings.ToLower(input)
}

func (s *AccountStore) Email(username string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() == nil {
		if i := s.indexLocked(username); i >= 0 {
			return s.accounts[i].Email
		}
	}
	return ""
}

// SetEmail changes only the password sign-in alias, never a provider link.
func (s *AccountStore) SetEmail(username, email string) (Teammate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return Teammate{}, errAccountsUnavailable
	}
	i := s.indexLocked(username)
	if i < 0 {
		return Teammate{}, &AccountError{Code: "not_found", Message: "No user has that username."}
	}
	if s.accounts[i].removed() {
		return Teammate{}, errTeammateRemoved
	}
	if err := checkEmail(s.accounts, email, username); err != nil {
		return Teammate{}, err
	}
	next := slices.Clone(s.accounts)
	next[i].Email = email
	if err := s.commitLocked(next, s.invites); err != nil {
		return Teammate{}, err
	}
	return next[i].view(), nil
}

// SetTeammateEnabled never targets the operator. Rotate the session fingerprint
// in the same write so even a crash before the session sweep cannot revive a session.
func (s *AccountStore) SetTeammateEnabled(username string, enabled bool) (Teammate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, err := s.teammateLocked(username)
	if err != nil {
		return Teammate{}, err
	}
	a := s.accounts[i]
	if a.removed() {
		return Teammate{}, errTeammateRemoved
	}
	if a.Enabled == enabled {
		return a.view(), nil
	}
	next := slices.Clone(s.accounts)
	next[i].Enabled = enabled
	if !enabled {
		next[i].SessionRevision = rand.Text()
	}
	if err := s.commitLocked(next, s.invites); err != nil {
		return Teammate{}, err
	}
	return next[i].view(), nil
}
