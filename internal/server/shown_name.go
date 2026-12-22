package restserver

import (
	"strings"

	"golang.org/x/text/unicode/norm"
)

var errNameTaken = &AccountError{Code: "name_taken", Message: "Someone here already uses that name. Add a last name or choose another."}

// usedName is a name that already stands for the person with principalID.
type usedName struct{ principalID, name string }

// sameNameKey is equal for names that read as the same name: it ignores case,
// repeated spaces and Unicode compatibility forms such as full-width letters.
func sameNameKey(name string) string {
	folded := strings.ToLower(strings.ToUpper(norm.NFKC.String(name)))
	return strings.Join(strings.Fields(folded), " ")
}

// configuredNames lists the names shown for the principals in the server configuration.
func configuredNames(principals []PrincipalConfig) []usedName {
	names := make([]usedName, 0, len(principals))
	for _, principal := range principals {
		name := principal.DisplayName
		if name == "" && principal.Role != "operator" {
			name = principal.ID
		}
		names = append(names, usedName{principal.ID, name})
	}
	return names
}

// checkNameFree refuses a name a person picks for themselves when it already
// stands for somebody else, an agent, Factory or, for everyone but the
// operator, the admin. present is the name the person has now, which they may keep.
func checkNameFree(name, present, principalID string, operator bool, used []usedName, agents []string) error {
	key := sameNameKey(name)
	if present != "" && key == sameNameKey(present) {
		return nil
	}
	if key == sameNameKey("Factory") || !operator && key == sameNameKey("Admin") {
		return errNameTaken
	}
	for _, agent := range agents {
		if key == sameNameKey(agent) {
			return errNameTaken
		}
	}
	for _, other := range used {
		if other.principalID != principalID && key == sameNameKey(other.name) {
			return errNameTaken
		}
	}
	return nil
}
