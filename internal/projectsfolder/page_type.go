package projectsfolder

import (
	"regexp"
	"slices"
	"strings"
)

// PageTypes are the types a written page can have. Factory fixes them; a page that names none of them is a note.
var PageTypes = []string{"note", "decision", "research"}

const maxPageHeadLines = 60

var (
	// pageHeadLine is a line that may stand in a page's head: a one-word name with a value, an entry of a list, the rest of a
	// longer value, or a remark. Ordinary text between two dividers holds some other line.
	pageHeadLine = regexp.MustCompile(`^(?:[\pL\pN_][\pL\pN_.-]*:(?:[ \t].*)?|[ \t]*-(?:[ \t].*)?|[ \t]+[^ \t].*|#.*|)$`)
	pageTypeLine = regexp.MustCompile(`(?i)^type:[ \t]+["']?([a-z]+)["']?$`)
)

// SplitPageHead splits a page into its head and its text. The head is a few lines between two lines of three dashes at
// the very start of the file, as other Markdown apps write it. It says things about the page and is not part of its text.
// splitHead in frontend/src/page-types.ts reads it the same way.
func SplitPageHead(content string) (head, text string) {
	first, rest, found := strings.Cut(content, "\n")
	if !found || strings.TrimRight(first, " \t\r") != "---" {
		return "", content
	}
	size, named := len(first)+1, false
	for range maxPageHeadLines {
		line, after, more := strings.Cut(rest, "\n")
		size += len(line) + 1
		line = strings.TrimRight(line, " \t\r")
		if line == "---" {
			if !named {
				return "", content
			}
			size = min(size, len(content))
			return content[:size], content[size:]
		}
		if !more || !pageHeadLine.MatchString(line) {
			break
		}
		named = named || !strings.HasPrefix(line, "#") && strings.Contains(line, ":")
		rest = after
	}
	return "", content
}

// PageBody is a page's text without its head.
func PageBody(content string) string {
	_, text := SplitPageHead(content)
	return text
}

// PageType is the type a page names in its head, or "note".
func PageType(content string) string {
	head, _ := SplitPageHead(content)
	for line := range strings.Lines(head) {
		if match := pageTypeLine.FindStringSubmatch(strings.TrimRight(line, " \t\r\n")); match != nil {
			if named := strings.ToLower(match[1]); slices.Contains(PageTypes, named) {
				return named
			}
			break
		}
	}
	return PageTypes[0]
}

// PageHead is the start of a new page of a type. A note needs none.
func PageHead(pageType string) string {
	if pageType == "" || pageType == PageTypes[0] {
		return ""
	}
	return "---\ntype: " + pageType + "\n---\n"
}
