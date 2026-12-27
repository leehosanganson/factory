package restjobs

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Mention struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// The controller snapshots configuration before taking the store lock. Check
// membership against the ticket in the transaction, not an earlier owner.
type MentionCandidate struct {
	Mention
	RequiresMembership bool
}

type MentionDirectory []MentionCandidate

func (d MentionDirectory) Visible(thread Thread) []Mention {
	choices := make([]Mention, 0, len(d))
	for _, candidate := range d {
		if !candidate.RequiresMembership || candidate.ID == thread.Owner || candidate.ID == thread.Submitter {
			choices = append(choices, candidate.Mention)
		}
	}
	return choices
}

func mentionBoundary(rest string) bool {
	r, size := utf8.DecodeRuneInString(rest)
	if r == '.' {
		r, _ = utf8.DecodeRuneInString(rest[size:])
	}
	return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) && !strings.ContainsRune("_-@", r)
}

// linkedAsset is a link to an asset, as the web app writes it. Its label is the asset's title, which can hold an "@name"
// that the writer of the comment did not mean.
var linkedAsset = regexp.MustCompile(`\[(?:[^\[\]\\\n]|\\[\[\]\\])*\]\(#asset/A-[1-9][0-9]*\)`)

func resolveMentions(body string, choices []Mention) []Mention {
	mentions := []Mention{}
	aliases := make(map[string]Mention)
	for _, choice := range choices {
		for _, label := range []string{choice.Name, choice.ID} {
			alias := strings.ToLower(label)
			if prior, ok := aliases[alias]; ok && prior != choice {
				aliases[alias] = Mention{} // Never guess between people with the same name.
			} else {
				aliases[alias] = choice
			}
		}
	}
	body = strings.ToLower(linkedAsset.ReplaceAllString(body, " "))
	for i, r := range body {
		if r != '@' {
			continue
		}
		if prev, _ := utf8.DecodeLastRuneInString(body[:i]); i > 0 && !unicode.IsSpace(prev) && !strings.ContainsRune("([{\"'", prev) {
			continue
		}
		// Prefer a full display name over a shorter name or ID.
		rest := body[i+1:]
		var match Mention
		longest := 0
		for alias, candidate := range aliases {
			if len(alias) > longest && strings.HasPrefix(rest, alias) && mentionBoundary(rest[len(alias):]) {
				match, longest = candidate, len(alias)
			}
		}
		if match.ID != "" && !slices.Contains(mentions, match) {
			mentions = append(mentions, match)
			if len(mentions) == 10 {
				break
			}
		}
	}
	return mentions
}
