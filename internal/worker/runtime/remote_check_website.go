package runtime

import (
	"context"
	"fmt"
	"html"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// The website check is built in. It reads files in the job worktree and runs
// no program, so it needs no tools on PATH and cannot reach the network.
const (
	// maxWebsitePages bounds the .html and .htm files checked for one job.
	maxWebsitePages = 100
	// maxWebsitePageBytes bounds one page. A larger page is skipped and the check is not completed.
	maxWebsitePageBytes = 512 << 10
	// maxWebsiteLinkChecks bounds the filesystem lookups for one job's links. Lookups past it are skipped and the check is not completed.
	maxWebsiteLinkChecks = 5000
)

var (
	websiteCommentPattern = regexp.MustCompile(`(?s)<!--.*?-->`)
	websiteRawTextPattern = regexp.MustCompile(`(?is)<(script|style)\b[^>]*>.*?</(script|style)\s*>`)
	websiteTagPattern     = regexp.MustCompile(`(?s)<(/?)([a-zA-Z][a-zA-Z0-9]*)\b([^>]*)>`)
	websiteLinkPattern    = regexp.MustCompile(`(?i)\b(?:href|src)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	websiteSchemePattern  = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
	// websiteContainers are elements whose start and end tags must nest. Other
	// elements are left alone because browsers tolerate omitted and stray end tags.
	websiteContainers = map[string]bool{
		"div": true, "section": true, "article": true, "header": true, "footer": true,
		"nav": true, "main": true, "aside": true, "ul": true, "ol": true, "table": true, "form": true,
	}
	websiteSkippedDirs = map[string]bool{".git": true, "node_modules": true}
)

// websitePagesPlan lists the HTML pages a website check reads, in path order.
type websitePagesPlan struct {
	pages  []string
	capped bool
}

// websiteState carries one run's root, its skip flag, and its link lookup budget.
type websiteState struct {
	root    string
	skipped bool
	lookups int
}

// listWebsitePages returns up to maxWebsitePages .html and .htm files under root,
// relative and slash-separated. It never follows symbolic links.
func listWebsitePages(root string) websitePagesPlan {
	var plan websitePagesPlan
	_ = filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if current == root {
			return nil
		}
		if entry.IsDir() {
			if websiteSkippedDirs[entry.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(entry.Name())) {
		case ".html", ".htm":
		default:
			return nil
		}
		if len(plan.pages) >= maxWebsitePages {
			plan.capped = true
			return filepath.SkipAll
		}
		rel, relErr := filepath.Rel(root, current)
		if relErr == nil {
			plan.pages = append(plan.pages, filepath.ToSlash(rel))
		}
		return nil
	})
	return plan
}

// runWebsiteCheck checks every listed page and returns one check entry. Its
// detail names the first problem found. A failure is reported, never a crash.
func runWebsiteCheck(ctx context.Context, root string, plan remoteCheck) restjobs.VerificationCheck {
	check := restjobs.VerificationCheck{Name: restjobs.VerificationCheckWebsite, Outcome: restjobs.VerificationPassed}
	var problems []string
	state := &websiteState{root: root, skipped: plan.PagesCapped}
	for _, page := range plan.Pages {
		if ctx.Err() != nil {
			return restjobs.VerificationCheck{Name: restjobs.VerificationCheckWebsite, Outcome: restjobs.VerificationCanceled}
		}
		problems = append(problems, checkWebsitePage(state, page)...)
	}
	switch {
	case len(problems) > 0:
		check.Outcome = restjobs.VerificationFailed
		check.Detail = websiteDetail(problems)
	case state.skipped:
		check.Outcome = restjobs.VerificationNotCompleted
		check.Detail = fmt.Sprintf("Factory could not check every page or link, so this check is not complete. It checks up to %d pages.", maxWebsitePages)
	}
	return check
}

// checkWebsitePage returns the problems in one page. It sets state.skipped when the page is too large to read.
func checkWebsitePage(state *websiteState, page string) []string {
	file := filepath.Join(state.root, filepath.FromSlash(page))
	info, err := os.Lstat(file)
	if err != nil || info.Size() > maxWebsitePageBytes {
		state.skipped = true
		return nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		state.skipped = true
		return nil
	}
	text := string(data)
	if !utf8.ValidString(text) {
		return []string{fmt.Sprintf("%s is not valid UTF-8 text", page)}
	}
	text = websiteRawTextPattern.ReplaceAllString(websiteCommentPattern.ReplaceAllString(text, ""), "")
	var problems []string
	var open []string
	for _, match := range websiteTagPattern.FindAllStringSubmatch(text, -1) {
		name := strings.ToLower(match[2])
		if websiteContainers[name] {
			problems, open = nestTag(page, name, match[1] == "/", strings.HasSuffix(strings.TrimSpace(match[3]), "/"), open, problems)
		}
		if match[1] == "" {
			for _, link := range websiteLinkPattern.FindAllStringSubmatch(match[3], -1) {
				value := firstNonEmpty(link[1], link[2], link[3])
				if problem := checkWebsiteLink(state, page, value); problem != "" {
					problems = append(problems, problem)
				}
			}
		}
	}
	for _, name := range open {
		problems = append(problems, fmt.Sprintf("%s has a <%s> that is never closed", page, name))
	}
	return problems
}

// nestTag tracks container start and end tags and reports a mismatch.
func nestTag(page, name string, closing, selfClosing bool, open, problems []string) ([]string, []string) {
	switch {
	case closing:
		if len(open) > 0 && open[len(open)-1] == name {
			return problems, open[:len(open)-1]
		}
		return append(problems, fmt.Sprintf("%s closes a </%s> that does not match an open tag", page, name)), open
	case selfClosing:
		return problems, open
	default:
		return problems, append(open, name)
	}
}

// checkWebsiteLink returns a problem when a local link does not point to a file in the project.
// A link that passes through a symbolic link is not followed and is not checked.
func checkWebsiteLink(state *websiteState, page, raw string) string {
	value := strings.TrimSpace(html.UnescapeString(raw))
	if value == "" || strings.HasPrefix(value, "#") || strings.HasPrefix(value, "//") || websiteSchemePattern.MatchString(value) {
		return ""
	}
	if cut := strings.IndexAny(value, "?#"); cut >= 0 {
		value = value[:cut]
	}
	if value == "" {
		return ""
	}
	decoded, err := url.PathUnescape(value)
	if err != nil {
		return fmt.Sprintf("%s has a link that is not a valid path: %s", page, value)
	}
	target := path.Join(path.Dir(page), decoded)
	if strings.HasPrefix(decoded, "/") {
		target = path.Clean(decoded)
	}
	target = strings.TrimPrefix(target, "/")
	if target == ".." || strings.HasPrefix(target, "../") {
		return fmt.Sprintf("%s links to %s, which is outside the project", page, value)
	}
	if state.lookups >= maxWebsiteLinkChecks {
		state.skipped = true
		return ""
	}
	state.lookups++
	info, entry := statWorkspacePath(state.root, target)
	if entry == workspaceLink {
		state.skipped = true
		return ""
	}
	if entry == workspaceFound && info.IsDir() {
		_, entry = statWorkspacePath(state.root, path.Join(target, "index.html"))
		if entry == workspaceLink {
			state.skipped = true
			return ""
		}
	}
	if entry != workspaceFound {
		return fmt.Sprintf("%s links to %s, which is missing", page, value)
	}
	return ""
}

// workspaceEntry says what a path under the workspace root is.
type workspaceEntry int

const (
	// workspaceFound means every component exists and none is a symbolic link.
	workspaceFound workspaceEntry = iota
	// workspaceMissing means a component does not exist, or is not a directory where one is needed.
	workspaceMissing
	// workspaceLink means a component is a symbolic link. Its target is never read.
	workspaceLink
)

// statWorkspacePath looks up a root-relative, slash-separated path one component at a
// time with Lstat. It stops at the first symbolic link, so nothing outside root is probed.
func statWorkspacePath(root, rel string) (os.FileInfo, workspaceEntry) {
	info, err := os.Lstat(root)
	if err != nil {
		return nil, workspaceMissing
	}
	current := root
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err = os.Lstat(current)
		if err != nil {
			return nil, workspaceMissing
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, workspaceLink
		}
	}
	return info, workspaceFound
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// sanitizeWebsiteText replaces invalid UTF-8, control and format characters
// (such as bidi overrides), and line or paragraph separators, such as tabs and
// line breaks from a hostile file name, with spaces. The result is safe to
// store as check evidence.
func sanitizeWebsiteText(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, text))
}

// websiteDetail shows the first problem, and how many more there are, within the evidence byte bound.
func websiteDetail(problems []string) string {
	detail := sanitizeWebsiteText(problems[0])
	if len(problems) > 1 {
		more := "problems"
		if len(problems) == 2 {
			more = "problem"
		}
		detail = fmt.Sprintf("%s (and %d more %s)", detail, len(problems)-1, more)
	}
	// Keep one byte for the closing full stop, so a cut detail still ends as a sentence.
	if len(detail) > restjobs.MaxVerificationDetailBytes-1 {
		cut := restjobs.MaxVerificationDetailBytes - 1
		for cut > 0 && !utf8.RuneStart(detail[cut]) {
			cut--
		}
		detail = detail[:cut]
	}
	if !strings.HasSuffix(detail, ".") {
		detail += "."
	}
	return detail
}
