package restjobs

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/leehosanganson/factory/internal/projectsfolder"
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

// VisitAssetLinks reads the links that the dashboard shows as links: it skips fenced blocks and matching backtick
// spans, and an indented line is ordinary text there. A false return lets a reader stop as soon as it has enough
// distinct IDs.
func VisitAssetLinks(body string, visit func(int64) bool) {
	if !strings.Contains(body, "#asset/") {
		return
	}
	var fence string
	for line := range strings.SplitSeq(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if trimmed == fence {
				fence = ""
			}
			continue
		}
		indented := len(line)-len(strings.TrimLeft(line, " \t")) > 3
		if !indented && (strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")) {
			fence = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1]))]
			continue
		}
		for len(line) > 0 {
			before, after, tick := strings.Cut(line, "`")
			for match := linkedAsset.FindString(before); match != ""; match = linkedAsset.FindString(before) {
				digits := match[strings.LastIndex(match, "/A-")+3 : len(match)-1]
				if n, err := strconv.ParseInt(digits, 10, 64); err == nil && !visit(n) {
					return
				}
				_, before, _ = strings.Cut(before, match)
			}
			if !tick {
				break
			}
			rest := strings.TrimLeft(after, "`")
			delimiter := "`" + after[:len(after)-len(rest)]
			_, line, tick = strings.Cut(rest, delimiter)
			if !tick {
				line = rest
			}
		}
	}
}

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

// LinksToAsset finds a link to one asset in a text.
func LinksToAsset(target int64) func(string) bool {
	return func(body string) bool {
		found := false
		VisitAssetLinks(body, func(n int64) bool { found = n == target; return !found })
		return found
	}
}

// maxPageAssetLinks bounds the links of one notebook to assets.
const maxPageAssetLinks = 2000

// PageAssetLinks are the assets each page links to, by its file, once each and in the order of the text. It marks the
// list as truncated when there are more than it gives.
func PageAssetLinks(ctx context.Context, list *projectsfolder.PageList, contents map[string]string) (map[string][]int64, error) {
	links, remaining := make(map[string][]int64), maxPageAssetLinks
	for _, page := range list.Pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file := strings.TrimPrefix(page.Path, "pages/")
		seen := map[int64]bool{}
		VisitAssetLinks(projectsfolder.PageBody(contents[page.Path]), func(number int64) bool {
			if seen[number] {
				return true
			}
			if remaining == 0 {
				list.Truncated = true
				return false
			}
			seen[number], remaining = true, remaining-1
			links[file] = append(links[file], number)
			return true
		})
	}
	return links, nil
}
