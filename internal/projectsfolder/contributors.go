package projectsfolder

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Contribution is either a writer, or the person who kept an agent's suggestion.
type Contribution struct {
	Person string `json:"person"`
	Name   string `json:"name,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Label  string `json:"label,omitempty"`
	// Direct is set when the agent wrote the version itself, for Person, who did not look at it first.
	Direct bool `json:"direct,omitempty"`
}

const BeforeNames = "Before names were recorded"

// Leave room for 50 versions and their subjects in a 1 MiB Worker answer.
const maxCredits = 16 << 10

var contributorID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func ValidHistoryName(name string) bool {
	return name != "" && len(name) <= 256 && utf8.ValidString(name) && strings.TrimSpace(name) == name && !strings.ContainsAny(name, "@<>") && strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

// EncodeContributors produces one bounded trailer value, never free-form message lines.
func EncodeContributors(people []Contribution) string {
	if len(people) == 0 {
		return ""
	}
	for _, c := range people {
		if !contributorID.MatchString(c.Person) || c.Person == "legacy-shared" ||
			(c.Name != "" && !ValidHistoryName(c.Name)) ||
			(c.Agent != "" && !contributorID.MatchString(c.Agent)) ||
			(c.Direct && c.Label == "") ||
			(c.Label != "" && (c.Agent == "" || !ValidHistoryName(c.Label))) {
			return ""
		}
	}
	data, _ := json.Marshal(people)
	if base64.RawURLEncoding.EncodedLen(len(data)) > maxCredits {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(data)
}

// Require the canonical encoding, rejecting duplicate fields, extra trailers and unknown shapes.
func DecodeContributors(value string) []Contribution {
	if value == "" || len(value) > maxCredits {
		return nil
	}
	data, err := base64.RawURLEncoding.DecodeString(value)
	var people []Contribution
	if err != nil || json.Unmarshal(data, &people) != nil || EncodeContributors(people) != value {
		return nil
	}
	return people
}

func contributorTrailers(values []string) []string {
	if len(values) != 1 || DecodeContributors(values[0]) == nil {
		return nil
	}
	return []string{"Factory-Contributors: " + values[0]}
}
