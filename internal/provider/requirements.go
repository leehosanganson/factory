package restprovider

import (
	"html"
	"regexp"
	"strings"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// Requirement is the public part of a claim. Delivery retries keep neither the
// private report nor the file, name, caption, or reason for refusing a file.
type Requirement struct {
	Text  string
	Media string
}

var (
	privateLink     = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://|www\.|mailto:|\]\(|(?:^|\s)(?:/|\.\.?/))\S+`)
	cellEscape      = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "|", "&vert;", "@", "&commat;", "#", "&num;", "`", "&grave;", "[", "&lbrack;", "]", "&rbrack;", "\\", "&bsol;", "*", "&ast;", "_", "&lowbar;", "~", "&#x7e;")
	hiddenComment   = regexp.MustCompile(`(?s)<!--.*?(?:-->|$)`)
	rowNumber       = regexp.MustCompile(`^\s*\d+[.)]\s+`)
	evidenceHeading = regexp.MustCompile(`(?im)^#{1,6}[ \t]+(requirements checked|end-to-end test evidence)[ \t\r]*$`)
)

// sameRequirement is a requirement without the marks and numbers a writer may add to its words.
func sameRequirement(text string) string {
	text = privateLink.ReplaceAllString(strings.Join(strings.Fields(html.UnescapeString(text)), " "), " (link omitted)")
	text = rowNumber.ReplaceAllString(strings.NewReplacer("*", "", "_", "", "`", "", "\\", "").Replace(text), "")
	return strings.ToLower(strings.Trim(strings.Join(strings.Fields(text), " "), " ."))
}

// SetRequirements pairs only exact requirement labels with files the Worker
// actually read and validated. Passing project checks and ticks are not proof.
func (c *Change) SetRequirements(lines []string, files []restjobs.ProofFile) {
	c.Requirements = nil
	for _, line := range lines {
		text := strings.Join(strings.Fields(line), " ")
		if text == "" {
			continue
		}
		r := Requirement{Text: privateLink.ReplaceAllString(text, " (link omitted)")}
		for _, f := range files {
			if f.Requirement == text && len(f.Data) > 0 && f.Reason == "" && f.MediaType != "" {
				r.Media = "picture"
				if strings.HasPrefix(f.MediaType, "video/") {
					r.Media = "video"
				}
				break
			}
		}
		c.Requirements = append(c.Requirements, r)
	}
}

const requirementsHeader = "| Requirement | How it was tried | What was seen | Result | Test that keeps it true |\n| --- | --- | --- | --- | --- |\n"
const independentCheck = "\nSee the ticket for the independent check after publication."

func (c Change) withRequirements(body string) string {
	if len(c.Requirements) == 0 || len(c.Requirements) > 30 {
		return clip(body, maxSummaryBytes)
	}
	// Reserve space for every row before clipping a long summary. Only extend
	// an agent's table when it survives the cut; never replace their evidence.
	var rows []string
	for _, r := range c.Requirements {
		cell := cellEscape.Replace(r.Text)
		// Long requirements give way before the description does.
		limit := min(maxSummaryBytes-4096, max(maxSummaryBytes-len(body)-512, 0))/len(c.Requirements) - 128
		limit = max(limit, 80)
		if len(cell) > limit {
			for limit > 0 && !utf8.RuneStart(cell[limit]) {
				limit--
			}
			cell = cell[:limit]
			if sign := strings.LastIndex(cell, "&"); sign > strings.LastIndex(cell, ";") {
				cell = cell[:sign]
			}
			cell += "…"
		}
		result := " | – | No observation recorded | Not checked | – |\n"
		if r.Media == "picture" || r.Media == "video" {
			result = " | Agent hand-in | Worker read a " + r.Media + "; outcome unverified | Not checked | No test reported |\n"
		}
		rows = append(rows, "| "+cell+result)
	}
	table := strings.Join(rows, "")
	extra := "\n\n## Requirements checked\n\n" + requirementsHeader + table + independentCheck
	if c.AgentTitle == "" || len(body)+len(extra) > maxSummaryBytes {
		return clip(body, maxSummaryBytes-len(extra)) + extra
	}
	// Keep offsets into the original Markdown while ignoring hidden template rows.
	visible := hiddenComment.ReplaceAllStringFunc(body, func(s string) string { return strings.Repeat(" ", len(s)) })
	if heading := evidenceHeading.FindStringIndex(visible); heading != nil {
		before, after := body[:heading[1]], body[heading[1]:]
		lines := strings.Split(visible[heading[1]:], "\n")
		end := 0
		for i, line := range lines {
			trim := strings.TrimSpace(line)
			if strings.HasPrefix(trim, "#") || (end > 0 && !strings.HasPrefix(trim, "|")) {
				break
			}
			if strings.HasPrefix(trim, "|") {
				end = i + 1
				for j, r := range c.Requirements {
					label, _, _ := strings.Cut(strings.ReplaceAll(trim[1:], `\|`, "&vert;"), "|")
					if rows[j] != "" && sameRequirement(label) == sameRequirement(r.Text) {
						rows[j] = ""
						break
					}
				}
			}
		}
		if end == 0 {
			return before + "\n\n" + requirementsHeader + table + independentCheck + "\n" + after
		}
		offset := len(strings.Join(lines[:end], "\n"))
		return before + after[:offset] + "\n" + strings.Join(rows, "") + independentCheck + "\n" + after[offset:]
	}
	return body + extra
}
