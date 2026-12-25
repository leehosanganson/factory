package projectsfolder

import (
	"regexp"
	"slices"
	"strings"
)

// PageTypes are the types a written page can have. Factory fixes them; a page that names none of them is a note.
var PageTypes = []string{"note", "decision", "research"}

// maxPageHeadLines counts the line that ends the head too.
const maxPageHeadLines = 60

var (
	// pageHeadLine is a line that may stand in a page's head: a one-word name with a value, an entry of a list, the rest of a
	// longer value, or a remark.
	pageHeadLine = regexp.MustCompile(`^(?:[\pL\pN_][\pL\pN_.-]*:(?:[ \t].*)?|[ \t]*-(?:[ \t].*)?|[ \t]+[^ \t].*|#.*|)$`)
	// pageTypeLine is spelled out, because ignoring case would let letters of other alphabets in.
	pageTypeLine = regexp.MustCompile(`^[Tt][Yy][Pp][Ee]:(?:[ \t]+["']?([A-Za-z]+)["']?$)?`)
)

// SplitPageHead splits a page into its head and its text. The head is a few lines between two lines of three dashes at
// the very start of the file, and its first type is one of PageTypes. Everything else is text of the page, so nothing a
// person wrote between two dividers goes out of sight. readHead in frontend/src/page-types.ts reads it the same way.
func SplitPageHead(content string) (head, text string) {
	head, _, _, _ = readPageHead(content)
	return head, content[len(head):]
}

// readPageHead answers a page's head, the type it names, and where in it that type's line is.
func readPageHead(content string) (head, named string, from, to int) {
	first, rest, found := strings.Cut(content, "\n")
	if !found || strings.TrimRight(first, " \t\r") != "---" {
		return "", "", 0, 0
	}
	at, typed := len(first)+1, false
	for range maxPageHeadLines {
		line, after, more := strings.Cut(rest, "\n")
		bare := strings.TrimRight(line, " \t\r")
		if bare == "---" {
			if !slices.Contains(PageTypes, named) {
				break
			}
			return content[:min(at+len(line)+1, len(content))], named, from, to
		}
		if !more || !pageHeadLine.MatchString(bare) {
			break
		}
		if match := pageTypeLine.FindStringSubmatch(bare); match != nil && !typed {
			typed, named, from, to = true, strings.ToLower(match[1]), at, at+len(bare)
		}
		at += len(line) + 1
		rest = after
	}
	return "", "", 0, 0
}

// PageBody is a page's text without its head.
func PageBody(content string) string {
	_, text := SplitPageHead(content)
	return text
}

// PageType is the type a page names in its head, or "note".
func PageType(content string) string {
	if _, named, _, _ := readPageHead(content); named != "" {
		return named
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

// PageHeadAs is a page's head with another type. Everything else in it stays as it is.
func PageHeadAs(head, pageType string) string {
	if _, named, from, to := readPageHead(head); named != "" {
		return head[:from] + "type: " + pageType + head[to:]
	}
	return PageHead(pageType)
}
