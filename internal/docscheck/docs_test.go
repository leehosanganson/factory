// Package docscheck checks the repository's Markdown: its links, and the length of the pages in docs/.
package docscheck

import (
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
)

const root = "../.."

// limits is the most words a page in each folder may have, as countWords counts them.
var limits = map[string]int{
	"docs/guides":      800,
	"docs/features":    600,
	"docs/reference":   1500,
	"docs/development": 800,
}

// ceilings holds the pages that were too long when the limits came. Never add a page or raise a number: split or
// shorten the page instead. A page that became shorter takes its number down with it, by slack words at most.
var ceilings = map[string]int{
	"docs/development/github-app-live-test.md":     1098,
	"docs/features/calendar.md":                    802,
	"docs/features/compose-local-control-plane.md": 4263,
	"docs/features/desktop-client.md":              1831,
	"docs/features/docker-compose.md":              829,
	"docs/features/docker-sandbox-execution.md":    10934,
	"docs/features/kubernetes.md":                  2685,
	"docs/features/notebooks.md":                   24776,
	"docs/features/rest-server-config.md":          4737,
	"docs/features/rest-server-operations.md":      14788,
	"docs/features/rest-web-ui.md":                 49827,
	"docs/features/rest-worker.md":                 26208,
	"docs/features/start.md":                       821,
	"docs/features/thread-model.md":                3068,
	"docs/features/ticket-comments.md":             5148,
	"docs/features/your-data.md":                   1579,
	"docs/guides/add-a-computer.md":                1914,
	"docs/guides/compose-backup-restore.md":        1532,
	"docs/guides/connected-agents.md":              2986,
	"docs/guides/desktop-launcher.md":              2561,
	"docs/guides/nix-worker.md":                    1978,
	"docs/guides/nixos-server.md":                  1857,
	"docs/guides/primary-workflow.md":              879,
	"docs/guides/rest-server-systemd.md":           1104,
	"docs/guides/server-install.md":                2021,
	"docs/reference/jobs.md":                       1610,
	"docs/reference/live-editing-contract.md":      4888,
	"docs/reference/rest-client.md":                2261,
}

const slack = 50

func TestLinksResolve(t *testing.T) {
	pages := map[string]page{}
	for _, name := range markdownFiles(t) {
		pages[name] = readPage(t, name)
	}
	for _, name := range slices.Sorted(maps.Keys(pages)) {
		for _, link := range pages[name].links {
			if problem := checkLink(pages, name, link.target); problem != "" {
				t.Errorf("%s:%d: %s: %s", name, link.line, link.target, problem)
			}
		}
	}
}

func TestPagesStayShort(t *testing.T) {
	sizes := map[string]int{}
	for _, name := range markdownFiles(t) {
		if limits[path.Dir(name)] > 0 {
			sizes[name] = countWords(read(t, name))
		}
	}
	for _, problem := range checkSizes(sizes, ceilings) {
		t.Error(problem)
	}
}

// countWords leaves out marks that stand alone, such as the bars of a table and the dash of a list.
func countWords(text string) int {
	count := 0
	for _, field := range strings.Fields(text) {
		if strings.ContainsFunc(field, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) {
			count++
		}
	}
	return count
}

func checkSizes(sizes, ceilings map[string]int) []string {
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(sizes)) {
		size, limit := sizes[name], limits[path.Dir(name)]
		ceiling, listed := ceilings[name]
		switch {
		case !listed && size > limit:
			problems = append(problems, fmt.Sprintf("%s has %d words, more than the %d of its folder: shorten or split it", name, size, limit))
		case listed && size <= limit:
			problems = append(problems, fmt.Sprintf("%s is within its limit now: remove it from ceilings", name))
		case listed && size > ceiling:
			problems = append(problems, fmt.Sprintf("%s has %d words, more than the %d it had: shorten it, do not raise the number", name, size, ceiling))
		case listed && size < ceiling-slack:
			problems = append(problems, fmt.Sprintf("%s became shorter: set its number in ceilings to %d", name, size))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(ceilings)) {
		if _, ok := sizes[name]; !ok {
			problems = append(problems, name+" is gone: remove it from ceilings")
		}
	}
	return problems
}

// markdownFiles lists the Markdown files that Git tracks.
func markdownFiles(t *testing.T) []string {
	t.Helper()
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		t.Skip("not a Git checkout")
	}
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--", "*.md").Output()
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, name := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
		// A file deleted in the working tree is still tracked until the commit.
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			files = append(files, name)
		}
	}
	if len(files) == 0 {
		t.Fatal("Git lists no Markdown files")
	}
	return files
}

func read(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

type page struct {
	links   []link
	anchors map[string]bool
}

type link struct {
	line   int
	target string
}

var (
	fence      = regexp.MustCompile("^\\s*(?:> ?)*(`{3,}|~{3,})")
	comment    = regexp.MustCompile(`(?s)<!--.*?-->`)
	codeSpan   = regexp.MustCompile("`+[^`]*`+")
	inlineLink = regexp.MustCompile(`\]\(\s*(?:<([^>]*)>|([^)\s]+))(?:\s+"[^"]*")?\s*\)`)
	definition = regexp.MustCompile(`^ {0,3}\[[^\]]+\]:\s*(\S+)`)
	htmlLink   = regexp.MustCompile(`(?:src|srcset|href)="([^"\s]+)`)
	htmlAnchor = regexp.MustCompile(`<[a-z0-9]+ [^>]*(?:id|name)="([^"]+)"`)
	heading    = regexp.MustCompile(`^ {0,3}#{1,6}\s+(.*?)\s*#*\s*$`)
	linkText   = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	htmlTag    = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
)

func readPage(t *testing.T, name string) page {
	t.Helper()
	return parsePage(read(t, name))
}

func parsePage(text string) page {
	// A comment keeps its line breaks, so that the line numbers stay right.
	text = comment.ReplaceAllStringFunc(text, func(s string) string { return strings.Repeat("\n", strings.Count(s, "\n")) })
	found := page{anchors: map[string]bool{}}
	closing := ""
	for i, line := range strings.Split(text, "\n") {
		if mark := fence.FindStringSubmatch(line); mark != nil {
			if closing == "" {
				closing = mark[1]
				continue
			}
			if strings.HasPrefix(mark[1], closing) {
				closing = ""
				continue
			}
		}
		if closing != "" {
			continue
		}
		if title := heading.FindStringSubmatch(line); title != nil {
			anchor := headingAnchor(title[1])
			for n, base := 1, anchor; found.anchors[anchor]; n++ {
				anchor = fmt.Sprintf("%s-%d", base, n)
			}
			found.anchors[anchor] = true
		}
		line = codeSpan.ReplaceAllString(line, "")
		for _, match := range htmlAnchor.FindAllStringSubmatch(line, -1) {
			found.anchors[match[1]] = true
		}
		for _, pattern := range []*regexp.Regexp{inlineLink, definition, htmlLink} {
			for _, match := range pattern.FindAllStringSubmatch(line, -1) {
				found.links = append(found.links, link{i + 1, strings.Join(match[1:], "")})
			}
		}
	}
	return found
}

// headingAnchor makes the anchor that GitHub gives a heading.
func headingAnchor(title string) string {
	title = htmlTag.ReplaceAllString(linkText.ReplaceAllString(title, "$1"), "")
	return strings.Map(func(r rune) rune {
		switch {
		case r == ' ':
			return '-'
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r):
			return unicode.ToLower(r)
		}
		return -1
	}, title)
}

// checkLink says what is wrong with a link on the page called from, or nothing. It leaves out links to other sites.
func checkLink(pages map[string]page, from, target string) string {
	parsed, err := url.Parse(target)
	if err != nil {
		return err.Error()
	}
	if parsed.Scheme != "" || parsed.Host != "" {
		return ""
	}
	name := from
	if parsed.Path != "" {
		name = path.Join(path.Dir(from), parsed.Path)
		if strings.HasPrefix(parsed.Path, "/") {
			return "use a relative link"
		}
		if _, err := os.Stat(filepath.Join(root, name)); err != nil || strings.HasPrefix(name, "..") {
			return "there is no such file"
		}
	}
	if linked, ok := pages[name]; ok && parsed.Fragment != "" && !linked.anchors[parsed.Fragment] {
		return "the page has no such heading"
	}
	return ""
}

func TestParsePage(t *testing.T) {
	got := parsePage("# A `b` & [c](x.md)\n## Same\n## Same\n<!-- [no](no.md)\n-->\n```md\n# Code\n[no](no.md)\n```\n" +
		"`[no](no.md)` [yes](y.md#z \"t\") ![p](<p q.png>)\n[ref]: r.md\n<a id=\"here\"></a><img src=\"i.png\">\n")
	if want := []string{"a-b--c", "here", "same", "same-1"}; !slices.Equal(slices.Sorted(maps.Keys(got.anchors)), want) {
		t.Errorf("anchors = %v, want %v", got.anchors, want)
	}
	want := []link{{1, "x.md"}, {10, "y.md#z"}, {10, "p q.png"}, {11, "r.md"}, {12, "i.png"}}
	if !slices.Equal(got.links, want) {
		t.Errorf("links = %v, want %v", got.links, want)
	}
}

func TestCheckLink(t *testing.T) {
	pages := map[string]page{"docs/ux/taste.md": {anchors: map[string]bool{"a": true}}, "docs/README.md": {}}
	for target, good := range map[string]bool{
		"ux/taste.md": true, "ux/taste.md#a": true, "ux/taste.md#b": false, "#b": false, "gone.md": false,
		"/README.md": false, "https://example.org/gone.md#b": true, "mailto:a@example.org": true, "../": true,
	} {
		if problem := checkLink(pages, "docs/README.md", target); (problem == "") != good {
			t.Errorf("checkLink(%q) = %q", target, problem)
		}
	}
}

func TestCountWords(t *testing.T) {
	if got := countWords("# Two words\n| a | `b` |\n| --- | --- |\n- 3 &\n"); got != 5 {
		t.Errorf("countWords = %d, want 5", got)
	}
}

func TestCheckSizes(t *testing.T) {
	const name = "docs/features/a.md"
	for _, test := range []struct {
		size, ceiling int
		good          bool
	}{{600, 0, true}, {601, 0, false}, {900, 900, true}, {901, 900, false}, {850, 900, true}, {849, 900, false}, {600, 620, false}} {
		ceilings := map[string]int{}
		if test.ceiling > 0 {
			ceilings[name] = test.ceiling
		}
		if problems := checkSizes(map[string]int{name: test.size}, ceilings); (len(problems) == 0) != test.good {
			t.Errorf("%d words with ceiling %d: %q", test.size, test.ceiling, problems)
		}
	}
	if problems := checkSizes(nil, map[string]int{name: 900}); len(problems) != 1 {
		t.Errorf("a page that is gone: %q", problems)
	}
}
