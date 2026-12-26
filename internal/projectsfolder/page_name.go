package projectsfolder

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	pageExtension    = ".md"
	pageNameMaxRunes = 120
	pageNameMaxBytes = 200
	// untitledPage is the file name, without .md, of a page whose title has nothing a file name can hold.
	untitledPage    = "Untitled"
	emojiJoiner     = rune(0x200d)
	emojiStyle      = rune(0xfe0f)
	keycapMark      = rune(0x20e3)
	blankBraille    = rune(0x2800)
	refusedPageMark = `/\:*?"<>|`
)

var (
	// plainPagePattern is the first page name rule. It allows a few names the present rule refuses, such as
	// con.md, and those pages must stay readable.
	plainPagePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,79}\.md$`)
	// reservedNames are the names Windows keeps for devices, whatever follows their first dot.
	reservedNames = regexp.MustCompile(`(?i)^(?:con|prn|aux|nul|conin\$|conout\$|com[0-9¹²³]|lpt[0-9¹²³])[ .]*(?:\.|$)`)
	mdEnding      = regexp.MustCompile(`(?i)\.md$`)
)

// ValidPagePath reports whether a notebook page path is a flat pages/ file name Factory will read or write.
func ValidPagePath(pagePath string) bool {
	base, ok := strings.CutPrefix(pagePath, notebookPagesDir+"/")
	return ok && (validPageName(base) || plainPagePattern.MatchString(base) && !secretPageName(base))
}

// ValidNewPagePath reports whether Factory may make a page with this path. A few names that ValidPagePath allows for
// pages that already exist are refused here, because another computer could not hold them.
func ValidNewPagePath(pagePath string) bool {
	base, ok := strings.CutPrefix(pagePath, notebookPagesDir+"/")
	return ok && validPageName(base)
}

// validPageName is the rule for a page's file name: words a person writes, in any script, that every computer can
// hold as a file name, that look the same to everyone who reads them, and that have one form only.
func validPageName(file string) bool {
	name, ok := strings.CutSuffix(file, pageExtension)
	return ok && validNameStem(name) && !secretPageName(file)
}

// validNameStem is that rule for the name before its ending, which pages and pictures share.
func validNameStem(name string) bool {
	if name == "" || len(name) > pageNameMaxBytes || !utf8.ValidString(name) || !norm.NFC.IsNormalString(name) {
		return false
	}
	runes := []rune(name)
	if len(runes) > pageNameMaxRunes || strings.ContainsRune(". -~", runes[0]) || strings.ContainsRune(". ", runes[len(runes)-1]) {
		return false
	}
	for i := range runes {
		if !pageRuneAllowed(runes, i) {
			return false
		}
	}
	return !reservedNames.MatchString(name)
}

// secretPageName reports whether a file name looks like a secret, so no page is ever treated as one.
func secretPageName(file string) bool {
	file = strings.ToLower(file)
	return strings.HasPrefix(file, "id_") || strings.Contains(file, ".env") || strings.Contains(file, ".pem") || strings.Contains(file, ".npmrc")
}

// pageRuneAllowed reports whether the character at i may be in a page name. Invisible characters are refused, except
// the two that belong to an emoji: the joiner between two emoji, and the mark that asks for a symbol in colour.
func pageRuneAllowed(runes []rune, i int) bool {
	switch r := runes[i]; {
	case r == ' ':
		return true
	case strings.ContainsRune(refusedPageMark, r):
		return false
	case r == emojiStyle:
		return i > 0 && (unicode.Is(unicode.So, runes[i-1]) || i+1 < len(runes) && runes[i+1] == keycapMark)
	case r == emojiJoiner:
		before := i - 1
		for before > 0 && (runes[before] == emojiStyle || runes[before] >= 0x1f3fb && runes[before] <= 0x1f3ff) {
			before--
		}
		return before >= 0 && unicode.Is(unicode.So, runes[before]) && i+1 < len(runes) && unicode.Is(unicode.So, runes[i+1])
	case r == blankBraille, unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
		return false
	default:
		return unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S)
	}
}

// PageFileName is the file name of a new page with this title: the title itself, without what a file name cannot
// hold. Attempt 2 and later add a number, for when the name is taken.
func PageFileName(title string, attempt int) string {
	title = mdEnding.ReplaceAllString(strings.Join(strings.Fields(norm.NFC.String(strings.ToValidUTF8(title, ""))), " "), "")
	name := cleanPageName(title)
	number := ""
	if attempt > 1 {
		number = " " + strconv.Itoa(attempt)
	}
	name = shortPageName(name, number) + number + pageExtension
	if validPageName(name) {
		return name
	}
	// The words are ones a page may not have as its whole name, such as con or id_card.
	if name = shortPageName("Page "+cleanPageName(title), number) + number + pageExtension; validPageName(name) {
		return name
	}
	return untitledPage + number + pageExtension
}

// cleanPageName replaces or leaves out the characters of a title that a page name cannot hold.
func cleanPageName(title string) string {
	runes := []rune(title)
	cleaned := make([]rune, 0, len(runes))
	for i, r := range runes {
		switch {
		case r == ':' && (i+1 == len(runes) || runes[i+1] == ' '):
		case strings.ContainsRune(`/\|:`, r):
			cleaned = append(cleaned, '-')
		case r == emojiJoiner || r == emojiStyle || pageRuneAllowed(runes, i):
			cleaned = append(cleaned, r)
		}
	}
	runes = cleaned
	cleaned = make([]rune, 0, len(runes))
	for i, r := range runes {
		if pageRuneAllowed(runes, i) {
			cleaned = append(cleaned, r)
		}
	}
	name := strings.Join(strings.Fields(norm.NFC.String(string(cleaned))), " ")
	return strings.TrimLeft(name, ". -~")
}

// shortPageName cuts a name so that it and its number fit, and ends it on a character a name may end on.
func shortPageName(name, number string) string {
	runes := []rune(name)
	runes = runes[:min(len(runes), pageNameMaxRunes-len(number))]
	for len(string(runes)) > pageNameMaxBytes-len(number) {
		runes = runes[:len(runes)-1]
	}
	name = strings.TrimRight(string(runes), ". "+string(emojiJoiner))
	if name == "" {
		return untitledPage
	}
	return name
}

// pageKey is the same for two names that a Mac or Windows computer holds as one file: names that differ only in
// upper and lower case, or in how an accent is written.
func pageKey(name string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFD.String(name)))
}

// SamePageFile reports whether some computers hold these two names as one file.
func SamePageFile(a, b string) bool { return pageKey(a) == pageKey(b) }

// pageOnDisk looks for a page's file in pages/. Exact says that a file has this very name; twin is another name there
// that some computers treat as the same file, or empty. It reads the folder rather than asking for the file, because
// on such a computer asking for either name finds the other.
func pageOnDisk(dir, pagePath string) (exact bool, twin string, err error) {
	entries, err := os.ReadDir(filepath.Join(dir, notebookPagesDir))
	if err != nil {
		return false, "", ErrUnsupportedLayout
	}
	file := strings.TrimPrefix(pagePath, notebookPagesDir+"/")
	key := pageKey(file)
	for _, entry := range entries {
		if entry.Name() == file {
			exact = true
		} else if twin == "" && pageKey(entry.Name()) == key {
			twin = entry.Name()
		}
	}
	return exact, twin, nil
}

// addedPageProblems finds the pages and pictures a result adds under a name the notebook cannot take: one that Factory would not
// make, or one that some computers treat as the same file as another one. present holds the files of the notebook
// now, or nil for a result that is already kept; inResult holds the files of the result itself.
func addedPageProblems(changes []resultChange, inResult, present map[string]int64) map[string]string {
	added := map[string]bool{}
	removed := map[string]bool{}
	for _, change := range changes {
		added[change.Path] = change.Status == "A"
		removed[change.Path] = change.Status == "D"
	}
	taken := map[string][]string{}
	for page := range inResult {
		if !added[page] {
			taken[pageKey(page)] = append(taken[pageKey(page)], page)
		}
	}
	for page := range present {
		if _, both := inResult[page]; !removed[page] && !both {
			taken[pageKey(page)] = append(taken[pageKey(page)], page)
		}
	}
	problems := map[string]string{}
	for _, change := range changes {
		picture := ValidPicturePath(change.Path)
		if change.Status != "A" || !picture && !ValidPagePath(change.Path) {
			continue
		}
		key := pageKey(change.Path)
		switch {
		case !picture && !ValidNewPagePath(change.Path):
			problems[change.Path] = problemPageNewName
		case slices.ContainsFunc(taken[key], func(other string) bool { return other != change.Path }):
			problems[change.Path] = problemPageTwin
			if picture {
				problems[change.Path] = problemPictureTwin
			}
		default:
			taken[key] = append(taken[key], change.Path)
		}
	}
	return problems
}
