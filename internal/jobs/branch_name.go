package restjobs

import (
	"regexp"
	"strings"
	"unicode"
)

var unsafeBranchTitle = regexp.MustCompile(`(?i)[/\\@=_]|\.\.|password|passwd|secret|token|credential|bearer|api[- ]?key|private[- ]?key|\bsk-|[a-z0-9]{24,}`)
var branchWord = regexp.MustCompile(`^[a-z0-9]+$`)

// ProposedBranchName suggests a name for a new job, never proof of branch ownership.
// The step that saves the name must handle collisions between jobs with the same ID prefix.
// It returns an empty string for an invalid job ID.
func ProposedBranchName(kind, title, id string) string {
	if !validJobID(id) {
		return ""
	}
	switch kind {
	case "fix", "feature", "docs", "refactor", "test", "perf", "build", "ci", "style", "revert":
	default:
		kind = "chore"
	}
	return kind + "/" + branchSummary(title) + "-" + id[:8]
}

func branchSummary(title string) string {
	const maxSummary = 48
	if unsafeBranchTitle.MatchString(title) {
		return "job"
	}
	words := strings.FieldsFunc(strings.ToLower(title), func(char rune) bool {
		return !unicode.IsLetter(char) && !unicode.IsNumber(char) && !unicode.IsMark(char)
	})
	var summary string
	for _, word := range words {
		if !branchWord.MatchString(word) {
			continue
		}
		if summary != "" {
			word = "-" + word
		}
		if len(summary)+len(word) > maxSummary {
			break
		}
		summary += word
	}
	if summary == "" {
		return "job"
	}
	return summary
}
