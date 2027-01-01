package projectsfolder

import (
	"context"
	"errors"
	"iter"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	// MaxSearchBytes bounds page text across all notebooks in one scan.
	MaxSearchBytes   = 8 << 20
	maxSearchBytes   = MaxSearchBytes
	maxSearchResults = 20
)

// ValidPageQuery reports whether a search has 1 to 200 characters, not counting spaces around it.
func ValidPageQuery(q string) bool {
	q = strings.TrimSpace(q)
	return q != "" && utf8.ValidString(q) && utf8.RuneCountInString(q) <= 200
}

// PageMatch names a page and shows a short piece of its text without Markdown marks.
type PageMatch struct {
	File    string `json:"file"`
	Title   string `json:"title"`
	Type    string `json:"type,omitempty"` // missing from a Worker that does not know types
	Snippet string `json:"snippet"`
}

// SearchResult names the notebook and, on newer Workers, the page file's modification time.
type SearchResult struct {
	PageMatch
	Notebook      string    `json:"notebook"`
	NotebookTitle string    `json:"notebook_title"`
	UpdatedAt     time.Time `json:"updated_at,omitzero"`
	content       string
	titleMatch    bool
}

// PageSearch is a search's answer. Truncated says that more pages may match than it returns.
type PageSearch struct {
	Results   []SearchResult `json:"results"`
	Truncated bool           `json:"truncated"`
	// Limited says that the search was told which notebooks to look in, so nothing here is about any other.
	Limited bool `json:"limited,omitempty"`
}

// SearchPages finds the pages that hold every word of q in their title or text, in any case. Pages with every
// word in the title come first, then the newest change. When ctx's deadline passes, or enough text has been
// read, it returns what it found so far as truncated. When only is not nil, it looks in those notebooks alone.
func (f *Folder) SearchPages(ctx context.Context, q string, only []string) (PageSearch, error) {
	if !ValidPageQuery(q) {
		return PageSearch{}, ErrBadInput
	}
	search := NewPageSearch(q)
	answer := &search.answer
	answer.Limited = only != nil
	entries, err := os.ReadDir(f.root)
	if err != nil {
		return PageSearch{}, ErrRootInvalid
	}
	remaining := int64(maxSearchBytes)
	notebooks := 0
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		name := entry.Name()
		if !entry.IsDir() || !ValidName(name) || only != nil && !slices.Contains(only, name) {
			continue
		}
		// Don't run the project's readiness checks, or wait for its lock, for unrelated code folders.
		dir, err := f.versionedProject(name)
		if err != nil {
			continue
		}
		meta, ok := readNotebookMeta(dir)
		if !ok {
			continue
		}
		if notebooks == f.limits.MaxProjects || remaining == 0 {
			answer.Truncated = true
			break
		}
		notebooks++
		list, contents, err := f.scanPagesWithin(ctx, name, keepAll, &remaining)
		if err != nil {
			answer.Truncated = answer.Truncated || errors.Is(err, errInUse)
			continue
		}
		answer.Truncated = answer.Truncated || list.Truncated
		for _, page := range list.Pages {
			search.Add(name, meta.Title, page, contents[page.Path])
		}
	}
	if err := ctx.Err(); errors.Is(err, context.DeadlineExceeded) {
		answer.Truncated = true
	} else if err != nil {
		return PageSearch{}, err
	}
	return search.Finish(PageSearch{}), nil
}

// PageSearcher ranks saved pages and an optional Worker's matches together.
type PageSearcher struct {
	words  []string
	answer PageSearch
}

func NewPageSearch(q string) *PageSearcher {
	return &PageSearcher{words: strings.Fields(strings.ToLower(q)), answer: PageSearch{Results: []SearchResult{}}}
}

func (s *PageSearcher) Add(name, title string, page Page, text string) {
	content := PageBody(text)
	found, titleMatch := matchWords(strings.ToLower(page.Title), strings.ToLower(content), s.words)
	if found {
		s.answer.Results = append(s.answer.Results, SearchResult{PageMatch: pageMatch(page), Notebook: name, NotebookTitle: title, content: content, titleMatch: titleMatch, UpdatedAt: page.UpdatedAt})
	}
}

func (s *PageSearcher) Finish(worker PageSearch) PageSearch {
	answer := s.answer
	answer.Truncated = answer.Truncated || worker.Truncated
	for i := range worker.Results {
		result := &worker.Results[i]
		_, result.titleMatch = matchWords(strings.ToLower(result.Title), "", s.words)
	}
	answer.Results = append(answer.Results, worker.Results...)
	slices.SortStableFunc(answer.Results, func(a, b SearchResult) int {
		if a.titleMatch != b.titleMatch {
			if a.titleMatch {
				return -1
			}
			return 1
		}
		return b.UpdatedAt.Compare(a.UpdatedAt)
	})
	if len(answer.Results) > maxSearchResults {
		answer.Results = answer.Results[:maxSearchResults]
		answer.Truncated = true
	}
	for i := range answer.Results {
		result := &answer.Results[i]
		// The title is shown beside the snippet, so the snippet does not repeat it.
		if result.content != "" {
			result.Snippet = pageSnippet(titleLine.ReplaceAllString(result.content, "$1"), s.words)
		}
	}
	return answer
}

// matchWords reports whether every word is in a page's title or text, and whether the title alone has them all.
func matchWords(title, body string, words []string) (found, inTitle bool) {
	inTitle = true
	for _, word := range words {
		if strings.Contains(title, word) {
			continue
		}
		inTitle = false
		if !strings.Contains(body, word) {
			return false, false
		}
	}
	return true, inTitle
}

// Bound headings too: a single Markdown heading can be as large as the page.
func pageMatch(page Page) PageMatch {
	title := page.Title
	if utf8.RuneCountInString(title) > 200 {
		title = string([]rune(title)[:199]) + "…"
	}
	return PageMatch{File: strings.TrimPrefix(page.Path, "pages/"), Title: title, Type: page.Type}
}

var (
	// titleLine is the start of a page up to the end of a title on its first line of text.
	titleLine = regexp.MustCompile(`^(\s*)# [^\n]*`)
	// markdownLink is [words](<address>), [words](address) or [[name]]. An address and a name may hold one level of
	// brackets of their own kind, as in budget-(2027).md.
	markdownLink = regexp.MustCompile(`!?\[([^\]\n]*)\]\((?:<([^<>\n]*)>|((?:[^()\n]|\([^()\n]*\))*))\)|\[\[((?:[^\[\]\n]|\[[^\[\]\n]*\])+)\]\]`)
	// ruleLine is a divider, or the row of dashes under a table's header.
	ruleLine   = regexp.MustCompile(`(?m)^[ \t|:]*-[ \t|:-]*$`)
	fenceLine  = regexp.MustCompile("(?m)^[ \t]*(?:```|~~~)[^`\n]*$")
	blockMarks = regexp.MustCompile(`(?m)^[ \t]*(?:(?:#{1,6}|>|[-*+]|[0-9]+[.)])[ \t]+)+(?:\[[ xX]\][ \t]+)?`)
	// An underscore inside a word, as in due_date, is text.
	underscores = regexp.MustCompile(`(^|[^\pL\pN_])_+|_+([^\pL\pN_]|$)`)
	inlineMarks = strings.NewReplacer("*", "", "~~", "", "`", "", "|", " ")
)

// pageSnippet is a short piece of Markdown as plain text, around the first of the words it holds. It counts in
// characters, so it never cuts one in half.
func pageSnippet(content string, words []string) string {
	plain := markdownLink.ReplaceAllString(content, "$1$4")
	plain = fenceLine.ReplaceAllString(ruleLine.ReplaceAllString(plain, ""), "")
	plain = underscores.ReplaceAllString(blockMarks.ReplaceAllString(plain, ""), "$1$2")
	plain = inlineMarks.Replace(plain)
	plain = strings.Join(strings.Fields(plain), " ")
	lower := strings.ToLower(plain)
	first := len(lower)
	for _, word := range words {
		if at := strings.Index(lower, word); at >= 0 && at < first {
			first = at
		}
	}
	start := 0
	if first < len(lower) {
		start = max(0, utf8.RuneCountInString(lower[:first])-48)
	}
	runes := []rune(plain)
	end := min(len(runes), start+160)
	snippet := string(runes[start:end])
	if start > 0 {
		snippet = "…" + snippet
	}
	if end < len(runes) {
		snippet += "…"
	}
	return snippet
}

// PageLinks lists the other pages of a notebook that link to target, once each and in name order, with the first
// line that does. In a very large notebook it looks at the pages that come first by name.
func (f *Folder) PageLinks(ctx context.Context, name, target string) ([]PageMatch, error) {
	_, text, err := f.ReadPage(ctx, name, target)
	if err != nil {
		return nil, err
	}
	remaining := int64(maxSearchBytes)
	list, contents, err := f.scanPagesWithin(ctx, name, keepAll, &remaining)
	if err != nil {
		return nil, err
	}
	return list.PageLinks(ctx, contents, target, pageTitle(target, text))
}

// PageLinks finds backlinks even when the target itself falls beyond the scan.
func (list PageList) PageLinks(ctx context.Context, contents map[string]string, target, title string) ([]PageMatch, error) {
	file := strings.TrimPrefix(target, "pages/")
	links := []PageMatch{}
	names := list.linkNames(file, title)
	for _, page := range list.Pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if page.Path == target {
			continue
		}
		if line := linkLine(PageBody(contents[page.Path]), file, names); line != "" {
			match := pageMatch(page)
			match.Snippet = pageSnippet(line, []string{strings.ToLower(title), strings.ToLower(strings.TrimSuffix(file, ".md"))})
			links = append(links, match)
		}
	}
	return links, nil
}

var (
	codeSpan   = regexp.MustCompile("``[^`]*``|`[^`]*`")
	fenceStart = regexp.MustCompile("^[ \t>]*(?:(?:[-*+]|[0-9]+[.)])[ \t]+)?(`{3,}|~{3,})[^`]*$")
	listItem   = regexp.MustCompile(`^[ \t>]*(?:[-*+]|[0-9]+[.)])[ \t]`)
)

// linkLine is the first line of a page that links to file, outside code, or empty when none does.
func linkLine(content, file string, names pageNames) string {
	for line, link := range textLinks(content) {
		if !link.shown && (link.file == file || names.file(link.name) == file) {
			return line
		}
	}
	return ""
}

// maxListedLinks bounds the links PagesWithLinks names for one page, and maxNotebookLinks those of a whole notebook.
const (
	maxListedLinks   = 50
	maxNotebookLinks = 2000
)

// PagesWithLinks is ListPages with, for each listed page by its path, the other pages and the pictures of the notebook
// that its text links to or shows, once each and in the order of the text. In a very large notebook it gives the
// links of the pages that come first by name.
func (f *Folder) PagesWithLinks(ctx context.Context, name string) (PageList, map[string][]string, error) {
	list, contents, err := f.scanPages(ctx, name, maxSearchBytes)
	if err != nil {
		return PageList{}, nil, err
	}
	links, err := list.FileLinks(ctx, contents)
	return list, links, err
}

// IncomingPages checks one destination without the canvas's fan-out limits.
// Use the same file and title rules as PageLinks, even for a target beyond the scan.
func (f *Folder) IncomingPages(ctx context.Context, name, file string, mentions func(string) bool) (PageList, error) {
	var title string
	if strings.HasSuffix(file, pageExtension) {
		path := "pages/" + file
		_, text, err := f.ReadPage(ctx, name, path)
		if err != nil {
			return PageList{}, err
		}
		title = pageTitle(path, text)
	}
	remaining := int64(maxSearchBytes)
	list, contents, err := f.scanPagesWithin(ctx, name, keepAll, &remaining)
	if err != nil {
		return PageList{}, err
	}
	list.Pictures = nil
	if err := list.KeepIncoming(ctx, contents, file, title, mentions); err != nil {
		return PageList{}, err
	}
	return list, nil
}

// KeepIncoming leaves only the pages that link to the file, by its name or title, or whose text mentions finds.
func (list *PageList) KeepIncoming(ctx context.Context, contents map[string]string, file, title string, mentions func(string) bool) error {
	names := list.linkNames(file, title)
	found := list.Pages[:0]
	for _, page := range list.Pages {
		if err := ctx.Err(); err != nil {
			return err
		}
		body := PageBody(contents[page.Path])
		if mentions(body) || file != "" && linkLine(body, file, names) != "" {
			found = append(found, page)
		}
	}
	list.Pages = found
	return nil
}

// FileLinks resolves notebook links from the same scan used for asset IDs.
func (list *PageList) FileLinks(ctx context.Context, contents map[string]string) (map[string][]string, error) {
	files := make(map[string]bool, len(list.Pages)+len(list.Pictures))
	names := list.linkNames("", "")
	for _, page := range list.Pages {
		files[strings.TrimPrefix(page.Path, notebookPagesDir+"/")] = true
	}
	for _, picture := range list.Pictures {
		files[picture.File] = true
	}
	links, total := map[string][]string{}, 0
	for _, page := range list.Pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		own := strings.TrimPrefix(page.Path, notebookPagesDir+"/")
		var found []string
		for _, link := range textLinks(PageBody(contents[page.Path])) {
			file := link.file
			if link.name != "" {
				file = names.file(link.name)
			}
			if file != own && files[file] && !slices.Contains(found, file) {
				if total == maxNotebookLinks || len(found) == maxListedLinks {
					list.Truncated = true
					break
				}
				found, total = append(found, file), total+1
			}
		}
		if len(found) > 0 {
			links[page.Path] = found
		}
	}
	return links, nil
}

// textLink is one link of a page: the file its address names, or the name written as [[name]]. A shown one is a picture.
type textLink struct {
	file, name string
	shown      bool
}

// textLinks gives each link of a page outside code, with the line it is on.
func textLinks(content string) iter.Seq2[string, textLink] {
	return func(yield func(string, textLink) bool) {
		fence := ""
		inList, afterBlank, inCode := false, true, false
		for line := range strings.SplitSeq(content, "\n") {
			if fence != "" {
				rest := strings.Trim(line, " \t\r>")
				if strings.HasPrefix(rest, fence) && strings.Trim(rest, fence[:1]) == "" {
					fence, afterBlank = "", true
				}
				continue
			}
			if strings.TrimSpace(line) == "" {
				afterBlank = true
				continue
			}
			// Four spaces are code only outside a list, where they nest an item, and not right after a line of text.
			indented := strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")
			inCode = indented && !inList && (afterBlank || inCode)
			afterBlank = strings.HasPrefix(line, "#")
			if inCode {
				continue
			}
			if listItem.MatchString(line) {
				inList = true
			} else if line[0] != ' ' && line[0] != '\t' {
				inList = false
			}
			if start := fenceStart.FindStringSubmatch(line); start != nil {
				fence = start[1]
				continue
			}
			if !strings.Contains(line, "[") {
				continue
			}
			for _, parts := range markdownLink.FindAllStringSubmatch(codeSpan.ReplaceAllString(line, ""), -1) {
				link := textLink{name: parts[4], shown: strings.HasPrefix(parts[0], "!")}
				if link.name == "" {
					link.file = linkedFile(parts[2], parts[3])
				}
				if !yield(line, link) {
					return
				}
			}
		}
	}
}

// linkedFile is the file a link's address names, from between angle brackets or without them, or empty. linkedPage in
// frontend/src/page-names.ts reads addresses the same way.
func linkedFile(inAngles, bare string) string {
	address := inAngles
	if address == "" {
		address, _, _ = strings.Cut(strings.TrimSpace(bare), " ")
	}
	// A # starts a place in the page, unless it is part of the page's own name.
	if file, _, _ := strings.Cut(address, "#"); strings.HasSuffix(file, pageExtension) || !strings.HasSuffix(address, pageExtension) {
		address = file
	}
	address = strings.TrimPrefix(address, "./")
	// A percent sign that is not part of a code stands for itself.
	if decoded, err := url.PathUnescape(address); err == nil && utf8.ValidString(decoded) {
		address = decoded
	}
	return norm.NFC.String(address)
}

// pageNames gives the file each name in [[name]] stands for. A file name goes before a title, and of two pages with the
// same title the first in the list wins.
type pageNames map[string]string

// linkNames also knows the page a caller asks about, which may fall beyond the scan.
func (list PageList) linkNames(file, title string) pageNames {
	names := make(pageNames, 2*len(list.Pages)+2)
	for _, page := range list.Pages {
		file := strings.TrimPrefix(page.Path, notebookPagesDir+"/")
		names[pageKey(strings.TrimSuffix(file, pageExtension))] = file
	}
	for _, file := range append(list.unread, file) {
		if name, ok := strings.CutSuffix(file, pageExtension); ok {
			names[pageKey(name)] = file
		}
	}
	for _, page := range list.Pages {
		if key := pageKey(strings.TrimSpace(page.Title)); names[key] == "" {
			names[key] = strings.TrimPrefix(page.Path, notebookPagesDir+"/")
		}
	}
	if key := pageKey(strings.TrimSpace(title)); title != "" && names[key] == "" {
		names[key] = file
	}
	return names
}

// file is empty when no page has the name.
func (names pageNames) file(name string) string {
	if name, _, _ = strings.Cut(name, "|"); strings.TrimSpace(name) == "" {
		return ""
	}
	if file := names[pageKey(strings.TrimSpace(name))]; file != "" {
		return file
	}
	place, _, _ := strings.Cut(name, "#")
	if strings.TrimSpace(place) == "" {
		return ""
	}
	return names[pageKey(strings.TrimSpace(place))]
}
