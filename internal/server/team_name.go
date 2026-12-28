package restserver

import "strings"

const maxTeamNameRunes = 60

func validTeamName(name string) bool {
	return validName(name, maxTeamNameRunes) && strings.TrimSpace(name) == name
}

// TeamName is the name the operator gave this server's team, or "".
func (s *AccountStore) TeamName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return ""
	}
	return s.teamName
}

// SetTeamName saves the team's name, without spaces around it, and returns what
// it saved. An empty name removes it.
func (s *AccountStore) SetTeamName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name != "" && !validTeamName(name) {
		return "", &AccountError{Code: "invalid_team_name", Message: "Use a team name of up to 60 characters, or leave it empty."}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensureLoadedLocked() != nil {
		return "", errAccountsUnavailable
	}
	if name == s.teamName {
		return name, nil
	}
	previous := s.teamName
	s.teamName = name
	if err := s.commitLocked(s.accounts, s.invites); err != nil {
		s.teamName = previous
		return "", err
	}
	return name, nil
}

// inviterLocked is the shown name of the account that made an invite, or "" when
// it has none. A shown name that repeats the username or principal ID counts as
// none, because an invited person must not learn how the inviter signs in. The caller holds mu.
func (s *AccountStore) inviterLocked(username string) string {
	index := s.indexLocked(username)
	if index < 0 {
		return ""
	}
	account := s.accounts[index]
	name := s.shownNameLocked(account)
	if strings.EqualFold(name, account.Username) || strings.EqualFold(name, account.PrincipalID) {
		return ""
	}
	return name
}

// shownNameLocked is the name of account, from the account or else the server
// configuration, or "". The caller holds mu.
func (s *AccountStore) shownNameLocked(account storedAccount) string {
	name := account.DisplayName
	for _, principal := range s.configured {
		if name == "" && principal.ID == account.PrincipalID {
			name = principal.DisplayName
		}
	}
	return name
}
