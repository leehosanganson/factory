package restprovider

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const (
	maxTitleRunes = 100
	maxTitleBytes = 256 // validateRequest's limit
	// minTitleWordCutRunes is the shortest title a word-boundary cut may leave, in runes.
	minTitleWordCutRunes = 25
	maxTaskBytes         = 2000
	maxReplyBytes        = 8000
	maxSummaryBytes      = 16384
)

// Check is one verification check and its outcome, as shown to reviewers.
type Check struct {
	Name    string
	Outcome string
}

// Change is what a reviewer needs to judge a job's pull request.
type Change struct {
	// ReviewHead pins delivery retries to the branch the agent actually saw.
	ReviewHead string `json:"review_head,omitempty"`
	// ReviewBase pins the project commit verified by CloneUpdate for the initial scan and delivery retries.
	ReviewBase string `json:"review_base,omitempty"`
	JobID      string
	Task       string
	// Reply is the harness's own account of the change. It may be empty.
	Reply string
	// Files is the bounded list of changed paths, as the result page shows them. FilesTruncated says more changed.
	Files          []restjobs.ChangedFile
	FilesTruncated bool
	Checks         []Check
	// NoChecksReason is a plain sentence saying why no checks ran. It is shown
	// only when Checks is empty; when empty, the pull request says no checks are set up.
	NoChecksReason string
	// SourceRepository and IssueNumber name the GitHub issue the poller admitted the job from, if any. The pull request
	// names that issue, so GitHub links the pull request on the issue's timeline. It does not close the issue.
	SourceRepository      string
	IssueNumber           int
	AgentTitle, AgentBody string
	Requirements          []Requirement `json:"requirements,omitempty"`
}

// issueReference is the issue as GitHub links it across repositories, such as acme/widget#12, or an empty
// text when the job did not come from a valid issue.
func (c Change) issueReference() string {
	if c.IssueNumber < 1 || !ValidRepository(c.SourceRepository) {
		return ""
	}
	return fmt.Sprintf("%s#%d", c.SourceRepository, c.IssueNumber)
}

const numberSlot = "{number}"

var skipChecks = regexp.MustCompile(`(?i)\[(skip[ -]ci|ci[ -]skip|no ci|skip actions|actions skip)\]`)

// SetPullRequest uses the agent's Markdown only if it supplies a usable title.
func (c *Change) SetPullRequest(file string) {
	c.AgentTitle, c.AgentBody = "", ""
	if !utf8.ValidString(file) || strings.ContainsRune(file, 0) {
		return
	}
	line, body, _ := strings.Cut(strings.TrimLeftFunc(file, unicode.IsSpace), "\n")
	title := strings.TrimSpace(strings.TrimPrefix(line, "# "))
	if len(title) > maxTitleBytes || utf8.RuneCountInString(title) > maxTitleRunes || strings.IndexFunc(title, unicode.IsControl) >= 0 {
		return
	}
	// Removing {number} can join parts of a skip instruction in the commit title.
	opening := openingTitle(title)
	if opening == "" || skipChecks.MatchString(opening) || strings.Contains(opening, "<!-- factory-job:") {
		return
	}
	c.AgentTitle, c.AgentBody = title, strings.TrimSpace(body)
}

func openingTitle(title string) string {
	if !strings.Contains(title, numberSlot) {
		return title
	}
	title = strings.ReplaceAll(title, "#"+numberSlot, "")
	title = strings.ReplaceAll(title, numberSlot, "")
	return strings.TrimSpace(strings.TrimSuffix(strings.Join(strings.Fields(title), " "), " #"))
}

// Describe attaches the opening text and keeps placeholders local to the agent's part.
func (c Change) Describe(request PublishRequest) PublishRequest {
	request.Title, request.Summary = c.Title(), c.Summary()
	if request.PullNumber > 0 && c.ReviewHead != "" {
		request.PreviousCommit = c.ReviewHead
		request.reviewBase = c.ReviewBase
	}
	if c.AgentTitle != "" {
		request.agentText = &c
	} else if request.PullNumber > 0 {
		request.reviewHeader = c.agentHeader()
	}
	return request
}

// Title defaults to the first non-empty line of the task.
func (c Change) Title() string {
	if c.AgentTitle != "" {
		return openingTitle(c.AgentTitle)
	}
	line := ""
	for _, candidate := range strings.Split(c.Task, "\n") {
		if line = strings.Join(strings.Fields(candidate), " "); line != "" {
			break
		}
	}
	line = strings.TrimRight(line, ".:;, ")
	if line == "" {
		return "Factory job " + c.JobID
	}
	first, size := utf8.DecodeRuneInString(line)
	line = string(unicode.ToUpper(first)) + line[size:]
	if utf8.RuneCountInString(line) <= maxTitleRunes && len(line) <= maxTitleBytes {
		return line
	}
	runes := []rune(line)[:min(maxTitleRunes-1, utf8.RuneCountInString(line))]
	for len(string(runes))+len("…") > maxTitleBytes {
		runes = runes[:len(runes)-1]
	}
	// Keep a word-boundary cut only when it leaves enough of the title; otherwise
	// a short first word would be the whole title and the long word is cut inside.
	if cut := strings.LastIndexByte(string(runes), ' '); cut > 0 {
		if words := strings.TrimRight(string(runes)[:cut], ".:;, "); utf8.RuneCountInString(words) >= minTitleWordCutRunes {
			return words + "…"
		}
	}
	return string(runes) + "…"
}

// CommitMessage is the job commit's message: the title, then a job trailer.
func (c Change) CommitMessage() string {
	return c.Title() + "\n\nFactory-Job: " + c.JobID + "\n"
}

// Summary is the pull request body, before the provider's job marker.
func (c Change) Summary() string {
	if c.AgentTitle != "" {
		text := strings.ReplaceAll(c.AgentBody, "<!-- factory-job:", "&lt;!-- factory-job:")
		return c.withRequirements(strings.TrimSpace(c.agentHeader() + "\n\n" + text))
	}
	var body strings.Builder
	if reply := strings.TrimSpace(c.Reply); reply != "" {
		body.WriteString("## Summary\n\n" + clip(neutralize(reply), maxReplyBytes) + "\n\n")
	}
	body.WriteString("## Task\n\n")
	for _, line := range strings.Split(clip(neutralize(strings.TrimSpace(c.Task)), maxTaskBytes), "\n") {
		body.WriteString(strings.TrimRight("> "+line, " ") + "\n")
	}
	if issue := c.issueReference(); issue != "" {
		body.WriteString("\nFrom issue " + issue + ".\n")
	}
	if len(c.Files) > 0 {
		body.WriteString("\n## What changed\n\n" + changedSentence(c.Files, c.FilesTruncated) + "\n")
	}
	return c.withRequirements(body.String() + c.checks() + "\n---\n\n" + c.notice())
}

func (c Change) agentHeader() string {
	var source string
	if issue := c.issueReference(); issue != "" {
		source = "From issue " + issue + ".\n"
	}
	return strings.TrimSpace(source+c.checks()) + "\n\n" + c.notice() + "\n\n---"
}

func (c Change) notice() string {
	return "Opened by Factory job `" + c.JobID + "`. An AI agent wrote this change. Review it before you merge."
}

func (c Change) checks() string {
	var body strings.Builder
	body.WriteString("\n## Checks\n\n")
	if len(c.Checks) == 0 {
		reason := c.NoChecksReason
		if reason == "" {
			reason = "No checks are set up for this project."
		}
		body.WriteString(reason + " Test the change yourself before merging.\n")
	}
	for _, check := range c.Checks {
		fmt.Fprintf(&body, "- %s `%s` %s\n", checkMark(check.Outcome), oneLine(neutralize(strings.ReplaceAll(check.Name, "`", "'")), 120), checkWords(check.Outcome))
	}
	return body.String()
}

// changedSentence says what changed in the words the result page uses, so the pull request matches it.
func changedSentence(files []restjobs.ChangedFile, truncated bool) string {
	parts := make([]string, 0, len(files))
	for _, file := range files {
		path := "`" + oneLine(neutralize(strings.ReplaceAll(file.Path, "`", "'")), 200) + "`"
		switch {
		case file.Binary:
			parts = append(parts, "changed the binary file "+path)
		case file.Added > 0 && file.Deleted > 0:
			parts = append(parts, fmt.Sprintf("added %s and removed %s from %s", plural(file.Added, "line"), plural(file.Deleted, "line"), path))
		case file.Added > 0:
			parts = append(parts, fmt.Sprintf("added %s to %s", plural(file.Added, "line"), path))
		case file.Deleted > 0:
			parts = append(parts, fmt.Sprintf("removed %s from %s", plural(file.Deleted, "line"), path))
		default:
			parts = append(parts, "changed "+path)
		}
	}
	lead := "Changed"
	if truncated {
		lead = "Changed at least"
	}
	return fmt.Sprintf("%s %s: %s.", lead, plural(len(files), "file"), strings.Join(parts, ", "))
}

func plural(count int, word string) string {
	if count == 1 {
		return fmt.Sprintf("%d %s", count, word)
	}
	return fmt.Sprintf("%d %ss", count, word)
}

func checkMark(outcome string) string {
	if outcome == "passed" {
		return "✅"
	}
	if outcome == "failed" {
		return "❌"
	}
	return "⚪"
}

func checkWords(outcome string) string {
	switch outcome {
	case "not_completed":
		return "did not finish"
	case "passed", "failed", "canceled", "skipped":
		return outcome
	}
	return "did not run"
}

// neutralize stops untrusted text from opening an HTML comment, which could
// hide content or forge another job's marker.
func neutralize(text string) string {
	return strings.ReplaceAll(text, "<!--", "&lt;!--")
}

// oneLine collapses whitespace and cuts text to at most limit runes.
func oneLine(text string, limit int) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit-1]) + "…"
}

const cutNote = "\n\n…(cut for length)"

func clip(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	text = text[:limit-len(cutNote)]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text + cutNote
}
