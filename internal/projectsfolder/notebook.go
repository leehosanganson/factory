package projectsfolder

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// NotebookKind marks a project as a notebook in its metadata file.
const NotebookKind = "notebook"

const (
	notebookMetaPath        = ".factory/notebook.json"
	notebookVersion         = 1
	notebookPagesDir        = "pages"
	notebookMetaMaxBytes    = 4 << 10
	notebookTitleMax        = 80
	notebookSlugMax         = 39
	notebookSlugSuffixes    = 99
	notebookDefaultTemplate = "blank"
	// MaxPageBytes is the largest page Factory reads or saves.
	MaxPageBytes = 256 << 10
	// MaxNotebookPages is how many pages a notebook may hold.
	MaxNotebookPages = 200
	// MaxExportBytes is the most page text one notebook download holds. It keeps the Worker's answer
	// under the Controller's limit once the text is encoded as JSON.
	MaxExportBytes = 768 << 10
)

// Actor says who made a change to a notebook page. The actor sets the commit's
// author and a trailer, so History can tell your edits from Factory's.
type Actor string

const (
	ActorYou     Actor = "you"
	ActorFactory Actor = "factory"
)

// NotebookMeta is the metadata file each notebook keeps in .factory/notebook.json.
type NotebookMeta struct {
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Template string `json:"template"`
	Version  int    `json:"version"`
}

// Page describes one notebook page. Path is relative to the notebook, such as pages/plan.md.
type Page struct {
	Path      string    `json:"path"`
	Title     string    `json:"title"`
	Type      string    `json:"type"`
	Hash      string    `json:"hash"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ValidNotebookTitle reports whether a title has 1 to 80 characters and no control characters.
func ValidNotebookTitle(title string) bool {
	if !utf8.ValidString(title) {
		return false
	}
	n := utf8.RuneCountInString(title)
	if n < 1 || n > notebookTitleMax {
		return false
	}
	for _, r := range title {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// NewNotebook creates a notebook folder from a template, with a first commit by Factory.
// It returns the folder name, which is a slug of the title; the title is kept in the metadata.
func (f *Folder) NewNotebook(ctx context.Context, title, template string) (string, error) {
	base := notebookSlug(title)
	for n := 1; n <= notebookSlugSuffixes; n++ {
		candidate := base
		if n > 1 {
			candidate = nameWithSuffix(base, fmt.Sprintf("-%d", n))
		}
		if err := f.NewNotebookNamed(ctx, candidate, title, template); err == nil {
			return candidate, nil
		} else if !errors.Is(err, ErrAlreadyExists) {
			return "", err
		}
	}
	return "", ErrAlreadyExists
}

// NewNotebookNamed is NewNotebook with the folder name chosen by the caller. It returns ErrAlreadyExists for a taken one.
func (f *Folder) NewNotebookNamed(ctx context.Context, name, title, template string) error {
	title = strings.TrimSpace(title)
	if !ValidNotebookTitle(title) {
		return ErrBadTitle
	}
	if template == "" {
		template = notebookDefaultTemplate
	}
	pages, err := NotebookTemplatePages(template)
	if err != nil {
		return err
	}
	if !ValidName(name) {
		return ErrBadName
	}
	defer f.lockProject(name)()
	if _, err := os.Lstat(filepath.Join(f.root, name)); err == nil {
		return ErrAlreadyExists
	} else if !errors.Is(err, fs.ErrNotExist) {
		return ErrUnsupportedLayout
	}
	return f.createNotebookLocked(ctx, name, title, template, pages)
}

// RandomNotebookName is a name for a title that says nothing about the other notebooks, and that no folder of a Worker
// this server cannot ask now is likely to have. The numbered name that NewNotebook picks tells that the plain one is taken.
func RandomNotebookName(title string) string {
	return nameWithSuffix(notebookSlug(title), "-"+strings.ToLower(rand.Text()[:6]))
}

func nameWithSuffix(base, suffix string) string {
	return strings.TrimRight(truncateASCII(base, notebookSlugMax-len(suffix)), "-") + suffix
}

// notebookSlug turns a title into a folder name made of lowercase letters, digits and dashes.
func notebookSlug(title string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(title) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > notebookSlugMax {
		slug = strings.Trim(slug[:notebookSlugMax], "-")
	}
	if slug == "" {
		return "notebook"
	}
	return slug
}

func truncateASCII(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// createNotebookLocked writes the notebook folder. The caller holds the name's lock.
// A failed step removes the folder, so no half-made notebook is left behind.
func (f *Folder) createNotebookLocked(ctx context.Context, name, title, template string, pages []NotebookTemplatePage) error {
	dir := filepath.Join(f.root, name)
	if err := os.Mkdir(dir, 0o755); err != nil {
		return ErrBadInput
	}
	if err := f.writeNotebookFiles(ctx, dir, title, template, pages); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	return nil
}

// notebookCreateFailure lets tests fail one step of creating a notebook. It is nil in production.
var notebookCreateFailure func(step string) error

func notebookStepFailed(step string) error {
	if notebookCreateFailure != nil {
		return notebookCreateFailure(step)
	}
	return nil
}

func (f *Folder) writeNotebookFiles(ctx context.Context, dir, title, template string, pages []NotebookTemplatePage) error {
	if err := notebookStepFailed("meta"); err != nil {
		return ErrUnsupportedLayout
	}
	if err := os.MkdirAll(filepath.Join(dir, ".factory"), 0o755); err != nil {
		return ErrUnsupportedLayout
	}
	meta, err := json.MarshalIndent(NotebookMeta{Kind: NotebookKind, Title: title, Template: template, Version: notebookVersion}, "", "  ")
	if err != nil {
		return ErrUnsupportedLayout
	}
	if err := os.WriteFile(filepath.Join(dir, notebookMetaPath), append(meta, '\n'), 0o644); err != nil {
		return ErrUnsupportedLayout
	}
	if err := os.MkdirAll(filepath.Join(dir, notebookPagesDir), 0o755); err != nil {
		return ErrUnsupportedLayout
	}
	for _, page := range pages {
		if err := notebookStepFailed("page"); err != nil {
			return ErrUnsupportedLayout
		}
		if err := os.WriteFile(filepath.Join(dir, page.Path), []byte(page.Content), 0o644); err != nil {
			return ErrUnsupportedLayout
		}
	}
	if err := notebookStepFailed("commit"); err != nil {
		return ErrUnsupportedLayout
	}
	// The first commit names Factory as its author and records the created kind.
	return f.initialize(ctx, dir, "Notebook created\n\nFactory-Actor: Factory\nFactory-Kind: created")
}

// ReadNotebookMeta reports whether a project is a notebook and returns its metadata. A
// missing, oversize or malformed metadata file means the project is not a notebook.
func (f *Folder) ReadNotebookMeta(name string) (NotebookMeta, bool, error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, err := f.versionedProject(name)
	if err != nil {
		return NotebookMeta{}, false, err
	}
	meta, ok := readNotebookMeta(dir)
	return meta, ok, nil
}

// readNotebookMeta reads .factory/notebook.json without following links.
func readNotebookMeta(dir string) (NotebookMeta, bool) {
	if info, err := os.Lstat(filepath.Join(dir, ".factory")); err != nil || !info.IsDir() {
		return NotebookMeta{}, false
	}
	path := filepath.Join(dir, notebookMetaPath)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > notebookMetaMaxBytes {
		return NotebookMeta{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return NotebookMeta{}, false
	}
	var meta NotebookMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return NotebookMeta{}, false
	}
	if meta.Kind != NotebookKind || meta.Version != notebookVersion || !ValidNotebookTitle(meta.Title) {
		return NotebookMeta{}, false
	}
	return meta, true
}

// openNotebookLocked checks that a project is a ready notebook. The caller holds the
// project's lock.
func (f *Folder) openNotebookLocked(ctx context.Context, name string) (string, NotebookMeta, error) {
	dir, err := f.readyLocked(ctx, name)
	if err != nil {
		return "", NotebookMeta{}, err
	}
	meta, ok := readNotebookMeta(dir)
	if !ok {
		return "", NotebookMeta{}, ErrNotNotebook
	}
	return dir, meta, nil
}

// pagesDirExists reports whether the notebook's pages folder exists. A pages entry that is
// a link or a file is refused, so no page is read from outside the notebook.
func pagesDirExists(dir string) (bool, error) {
	info, err := os.Lstat(filepath.Join(dir, notebookPagesDir))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, ErrUnsupportedLayout
	}
	if !info.IsDir() {
		return false, ErrPageUnsupported
	}
	return true, nil
}

// SkippedPage names an entry in pages/ that is not a readable page, with the plain reason.
type SkippedPage struct {
	File    string `json:"file"`
	Problem string `json:"problem"`
}

// Folder says that it is a folder, so it is no page that could not be read.
func (p SkippedPage) Folder() bool { return p.Problem == problemFolder }

// PageList is a notebook's pages in name order. Truncated says whether more valid pages exist
// than the list returns. Pictures are the pictures beside the pages, in name order. Skipped names
// entries in pages/ that are neither; they stay on disk and are not committed.
type PageList struct {
	Pages     []Page
	Pictures  []Picture
	Skipped   []SkippedPage
	Truncated bool
	// unread holds the files of the pages a limited scan did not read, so that a link by name can still find them.
	unread []string
}

const (
	problemPageName = "This name cannot be a page name. Rename the file to plain words that end in .md."
	problemLink     = "This is a link, not a page."
	problemFolder   = "This is a folder, not a page."
	problemLarge    = "This file is larger than 256 KB."
	problemText     = "This file is not plain text."
	problemRead     = "This file could not be read."
	// saveTempMaxAge is how old a leftover save file must be before it is removed.
	saveTempMaxAge = time.Minute
)

// isSaveTemp reports whether a name in pages/ is a temporary file from an interrupted save.
func isSaveTemp(name string) bool {
	return strings.HasPrefix(name, ".save-") && strings.HasSuffix(name, ".tmp")
}

// removeStaleSaveFiles deletes leftover temporary save files older than saveTempMaxAge. The
// caller holds the notebook's lock.
func removeStaleSaveFiles(dir string) {
	pagesDir := filepath.Join(dir, notebookPagesDir)
	entries, err := os.ReadDir(pagesDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !isSaveTemp(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		maxAge := saveTempMaxAge
		if strings.HasPrefix(entry.Name(), pictureUploadPrefix) {
			maxAge = sourceUploadStale
		}
		info, err := entry.Info()
		if err != nil || time.Since(info.ModTime()) < maxAge {
			continue
		}
		_ = os.Remove(filepath.Join(pagesDir, entry.Name()))
	}
}

// ListPages lists a notebook's valid pages in name order. Entries that are not valid pages are
// returned in Skipped with a plain reason, and do not fail the list.
func (f *Folder) ListPages(ctx context.Context, name string) (PageList, error) {
	list, _, err := f.scanPages(ctx, name, 0)
	return list, err
}

// PagesWithText is ListPages with the text of each listed page, by its path.
func (f *Folder) PagesWithText(ctx context.Context, name string) (PageList, map[string]string, error) {
	return f.scanPages(ctx, name, keepAll)
}

// PageText is one page's file name and text, as a download sends it.
type PageText struct {
	File    string
	Content string
}

// ExportPages returns the text of each page ListPages lists, in the same order. A notebook with more pages
// than ListPages shows, or more text than MaxExportBytes, is refused, so a download never leaves pages out.
func (f *Folder) ExportPages(ctx context.Context, name string) ([]PageText, error) {
	list, contents, err := f.scanPages(ctx, name, keepAll)
	if err != nil {
		return nil, err
	}
	if list.Truncated {
		return nil, ErrNotebookTooLarge
	}
	total := 0
	pages := make([]PageText, 0, len(list.Pages))
	for _, page := range list.Pages {
		content := contents[page.Path]
		total += len(content)
		if total > MaxExportBytes {
			return nil, ErrNotebookTooLarge
		}
		pages = append(pages, PageText{File: strings.TrimPrefix(page.Path, notebookPagesDir+"/"), Content: content})
	}
	return pages, nil
}

// keepAll has scanPages return the text of every listed page.
const keepAll = math.MaxInt64

// scanPages lists the valid pages of a notebook. It also returns the text of the listed pages, up to the first one
// with which that text would be more than keep bytes.
func (f *Folder) scanPages(ctx context.Context, name string, keep int64) (PageList, map[string]string, error) {
	return f.scanPagesWithin(ctx, name, keep, nil)
}

// scanPagesWithin is scanPages with a limit on the bytes it reads, shared between calls. It counts each page
// against remaining, and stops with a truncated list and remaining at zero at the first page that does not fit.
// With remaining set, it answers errInUse for a notebook that stays in use, and does not wait for it.
func (f *Folder) scanPagesWithin(ctx context.Context, name string, keep int64, remaining *int64) (PageList, map[string]string, error) {
	if remaining == nil {
		defer f.lockProject(name)()
	} else {
		unlock, ok := f.tryLockProject(name)
		if !ok {
			return PageList{}, nil, errInUse
		}
		defer unlock()
	}
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return PageList{}, nil, err
	}
	list := PageList{Pages: []Page{}, Pictures: []Picture{}, Skipped: []SkippedPage{}}
	contents := map[string]string{}
	exists, err := pagesDirExists(dir)
	if err != nil {
		return PageList{}, nil, err
	}
	if !exists {
		return list, contents, nil
	}
	removeStaleSaveFiles(dir)
	pagesDir, err := openPagesDir(dir)
	if err != nil {
		return PageList{}, nil, err
	}
	defer pagesDir.Close()
	entries, err := os.ReadDir(filepath.Join(dir, notebookPagesDir))
	if err != nil {
		return PageList{}, nil, ErrUnsupportedLayout
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return PageList{}, nil, err
		}
		picture := pictureEnding.MatchString(entry.Name())
		if isSaveTemp(entry.Name()) || remaining != nil && picture {
			continue
		}
		rel := notebookPagesDir + "/" + entry.Name()
		if list.Truncated && !picture {
			if remaining != nil && entry.Type().IsRegular() && ValidPagePath(rel) {
				list.unread = append(list.unread, entry.Name())
			}
			continue
		}
		switch {
		case entry.Type()&fs.ModeSymlink != 0:
			list.Skipped = append(list.Skipped, SkippedPage{File: entry.Name(), Problem: problemLink})
			continue
		case entry.IsDir():
			list.Skipped = append(list.Skipped, SkippedPage{File: entry.Name(), Problem: problemFolder})
			continue
		case picture:
			found, err := checkPicture(pagesDir, entry.Name())
			if err == nil && len(list.Pictures) == MaxNotebookPictures {
				err = ErrPicturesFull
			}
			if err != nil {
				list.Skipped = append(list.Skipped, SkippedPage{File: entry.Name(), Problem: pictureProblem(err)})
				continue
			}
			list.Pictures = append(list.Pictures, found)
			continue
		case !ValidPagePath(rel):
			list.Skipped = append(list.Skipped, SkippedPage{File: entry.Name(), Problem: problemPageName})
			continue
		}
		if remaining != nil {
			info, err := entry.Info()
			if err != nil || !info.Mode().IsRegular() || info.Size() > MaxPageBytes {
				continue
			}
			if info.Size() > *remaining {
				*remaining = 0
				list.Truncated = true
				list.unread = append(list.unread, entry.Name())
				continue
			}
			*remaining -= info.Size()
		}
		page, content, err := readPageFile(dir, rel)
		if err != nil {
			list.Skipped = append(list.Skipped, SkippedPage{File: entry.Name(), Problem: pageProblem(err)})
			continue
		}
		if len(list.Pages) == MaxNotebookPages {
			list.Truncated = true
			if remaining != nil {
				break
			}
			continue
		}
		list.Pages = append(list.Pages, page)
		if keep -= int64(len(content)); keep >= 0 {
			contents[rel] = content
		}
	}
	return list, contents, nil
}

// pageProblem maps a page read failure to a plain reason.
func pageProblem(err error) string {
	switch {
	case errors.Is(err, ErrPageTooLarge):
		return problemLarge
	case errors.Is(err, ErrPageUnsupported):
		return problemText
	}
	return problemRead
}

// ReadPage returns a page and its content.
func (f *Folder) ReadPage(ctx context.Context, name, pagePath string) (Page, string, error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return Page{}, "", err
	}
	if !ValidPagePath(pagePath) {
		return Page{}, "", ErrBadPageName
	}
	exists, err := pagesDirExists(dir)
	if err != nil {
		return Page{}, "", err
	}
	if !exists {
		return Page{}, "", ErrPageNotFound
	}
	if exact, _, err := pageOnDisk(dir, pagePath); err != nil {
		return Page{}, "", err
	} else if !exact {
		return Page{}, "", ErrPageNotFound
	}
	return readPageFile(dir, pagePath)
}

// readPageFile reads one page. It refuses links, non-regular files, pages over the size
// limit, and content that is not UTF-8 text without NUL bytes.
func readPageFile(dir, pagePath string) (Page, string, error) {
	full := filepath.Join(dir, pagePath)
	info, err := os.Lstat(full)
	if errors.Is(err, fs.ErrNotExist) {
		return Page{}, "", ErrPageNotFound
	}
	if err != nil {
		return Page{}, "", ErrPageUnsupported
	}
	if !info.Mode().IsRegular() {
		return Page{}, "", ErrPageUnsupported
	}
	if info.Size() > MaxPageBytes {
		return Page{}, "", ErrPageTooLarge
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return Page{}, "", ErrPageUnsupported
	}
	if len(data) > MaxPageBytes {
		return Page{}, "", ErrPageTooLarge
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return Page{}, "", ErrPageUnsupported
	}
	content := string(data)
	return DescribePage(pagePath, content, info.ModTime()), content, nil
}

// DescribePage is what a list shows of a page with this text.
func DescribePage(pagePath, content string, updated time.Time) Page {
	sum := sha256.Sum256([]byte(content))
	return Page{
		Path:      pagePath,
		Title:     pageTitle(pagePath, content),
		Type:      PageType(content),
		Hash:      hex.EncodeToString(sum[:]),
		Size:      int64(len(content)),
		UpdatedAt: updated.UTC(),
	}
}

// pageTitle is the first "# " heading, or the file name. A file name without spaces or capitals, such as
// house-plan.md, is made readable.
func pageTitle(pagePath, content string) string {
	for _, line := range strings.Split(PageBody(content), "\n") {
		if heading, ok := strings.CutPrefix(line, "# "); ok {
			if title := strings.TrimSpace(heading); title != "" {
				return title
			}
		}
	}
	base := strings.TrimSuffix(path.Base(pagePath), ".md")
	if !plainPagePattern.MatchString(path.Base(pagePath)) {
		return base
	}
	words := strings.Fields(strings.NewReplacer("-", " ", "_", " ").Replace(base))
	if len(words) == 0 {
		return "Untitled page"
	}
	first := []rune(words[0])
	words[0] = string(unicode.ToUpper(first[0])) + string(first[1:])
	return strings.Join(words, " ")
}

// SavePage writes a page and commits it. An empty baseHash creates the page, which must not
// exist yet. Otherwise baseHash must match the page's current hash, or the save is refused
// with ErrPageChanged. Content identical to the page's current content succeeds without a
// commit, even when baseHash is stale, so a retry after a lost answer is not refused.
func (f *Folder) SavePage(ctx context.Context, name, pagePath, content, baseHash string, actor Actor, summary string, credits ...string) (Page, error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return Page{}, err
	}
	if !ValidPagePath(pagePath) {
		return Page{}, ErrBadPageName
	}
	if actor != ActorYou && actor != ActorFactory {
		return Page{}, ErrBadInput
	}
	if len(content) > MaxPageBytes {
		return Page{}, ErrPageTooLarge
	}
	if !utf8.ValidString(content) || strings.IndexByte(content, 0) >= 0 {
		return Page{}, ErrPageUnsupported
	}
	return savePageLocked(ctx, dir, pagePath, content, baseHash, actor, summary, "", contributorTrailers(credits))
}

// savePageLocked writes and commits a page. The caller holds the notebook's lock and has
// checked the page path, the actor and the content. An empty kind means a save, or a create
// when the page is new; trailers are extra "Key: value" lines for the commit message.
func savePageLocked(ctx context.Context, dir, pagePath, content, baseHash string, actor Actor, summary, kind string, trailers []string) (Page, error) {
	removeStaleSaveFiles(dir)
	if err := commitOutsideEdits(ctx, dir); err != nil {
		return Page{}, err
	}
	if err := requireNotebookClean(ctx, dir); err != nil {
		return Page{}, err
	}
	pagesExist, err := pagesDirExists(dir)
	if err != nil {
		return Page{}, err
	}
	if !pagesExist {
		if err := os.Mkdir(filepath.Join(dir, notebookPagesDir), 0o755); err != nil {
			return Page{}, ErrUnsupportedLayout
		}
	}
	exact, twin, err := pageOnDisk(dir, pagePath)
	if err != nil {
		return Page{}, err
	}
	if !exact {
		switch {
		case baseHash != "":
			return Page{}, ErrPageNotFound
		case twin != "":
			return Page{}, ErrPageExists
		case !ValidNewPagePath(pagePath):
			return Page{}, ErrBadPageName
		}
	}
	current, currentContent, currentErr := readPageFile(dir, pagePath)
	exists := currentErr == nil
	if currentErr != nil && !errors.Is(currentErr, ErrPageNotFound) {
		return Page{}, currentErr
	}
	if exists && currentContent == content {
		return current, nil
	}
	if baseHash == "" {
		if exists {
			return Page{}, ErrPageExists
		}
		if err := checkRoomForPage(dir); err != nil {
			return Page{}, err
		}
	} else {
		if !exists {
			return Page{}, ErrPageNotFound
		}
		if current.Hash != baseHash {
			return Page{}, ErrPageChanged
		}
	}
	if err := writePageAtomic(dir, pagePath, content); err != nil {
		return Page{}, ErrUnsupportedLayout
	}
	if _, err := git(ctx, dir, "add", "--", pagePath); err != nil {
		return Page{}, ErrUnsupportedLayout
	}
	if kind == "" {
		kind = "save"
		if !exists {
			kind = "create"
		}
	}
	if err := commitAs(ctx, dir, actor, PageSubject(actor, summary, pageTitle(pagePath, content)), kind, trailers...); err != nil {
		return Page{}, err
	}
	page, _, err := readPageFile(dir, pagePath)
	return page, err
}

// PageSubject is the commit subject: a plain summary of at most 72 characters on one line.
func PageSubject(actor Actor, summary, title string) string {
	subject := strings.TrimSpace(strings.Join(strings.Fields(summary), " "))
	if subject == "" {
		subject = "Edited " + title
		if actor == ActorFactory {
			subject = "Factory edited " + title
		}
	}
	if utf8.RuneCountInString(subject) > 72 {
		subject = string([]rune(subject)[:72])
	}
	return subject
}

// commitAs commits what is staged, with the actor's identity and the trailers History reads.
// Extra trailers are whole "Key: value" lines.
func commitAs(ctx context.Context, dir string, actor Actor, subject, kind string, trailers ...string) error {
	lines := append([]string{"Factory-Actor: " + string(actor), "Factory-Kind: " + kind}, trailers...)
	message := subject + "\n\n" + strings.Join(lines, "\n")
	args := append(actorIdentity(actor), "commit", "--quiet", "-m", message)
	if _, err := git(ctx, dir, args...); err != nil {
		if errors.Is(err, ErrUnsafeGitConfig) {
			return err
		}
		return ErrUnsupportedLayout
	}
	return nil
}

// checkRoomForPage refuses a new page once the notebook holds MaxNotebookPages valid pages.
func checkRoomForPage(dir string) error {
	entries, err := os.ReadDir(filepath.Join(dir, notebookPagesDir))
	if err != nil {
		return ErrUnsupportedLayout
	}
	count := 0
	for _, entry := range entries {
		if !isSaveTemp(entry.Name()) && ValidPagePath(notebookPagesDir+"/"+entry.Name()) {
			count++
		}
	}
	if count >= MaxNotebookPages {
		return ErrNotebookFull
	}
	return nil
}

// writePageAtomic writes content to a temporary file in pages/ and renames it into place.
func writePageAtomic(dir, pagePath, content string) error {
	pagesDir := filepath.Join(dir, notebookPagesDir)
	tmp, err := os.CreateTemp(pagesDir, ".save-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(pagesDir, path.Base(pagePath)))
}

// statusEntry is one line of git status output: a two-letter status and a path.
type statusEntry struct {
	status string
	path   string
}

// notebookStatus lists the notebook's changes. The output is read untrimmed, so the
// leading space of a status such as " M" is kept.
func notebookStatus(ctx context.Context, dir string) ([]statusEntry, error) {
	out, err := gitRaw(ctx, dir, "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		if errors.Is(err, ErrUnsafeGitConfig) {
			return nil, err
		}
		return nil, ErrUnsupportedLayout
	}
	var entries []statusEntry
	for _, raw := range strings.Split(out, "\x00") {
		if raw == "" {
			continue
		}
		if len(raw) < 4 {
			return nil, ErrUnsupportedLayout
		}
		entries = append(entries, statusEntry{status: raw[:2], path: raw[3:]})
	}
	return entries, nil
}

// notebookEntryIsPage reports whether a changed path is one Factory commits: a valid page, a picture or
// the notebook metadata file.
func notebookEntryIsPage(changed string) bool {
	return changed == notebookMetaPath || ValidPagePath(changed) || ValidPicturePath(changed)
}

// commitOutsideEdits commits valid page, picture and metadata changes made outside Factory, as You, so
// they are kept before Factory's own change. Anything that is not a valid page stays on disk
// uncommitted; ListPages reports it as skipped and the save is not refused for it.
func commitOutsideEdits(ctx context.Context, dir string) error {
	entries, err := notebookStatus(ctx, dir)
	if err != nil {
		return err
	}
	var paths []string
	for _, entry := range entries {
		if !notebookEntryIsPage(entry.path) {
			continue
		}
		if !strings.Contains(entry.status, "D") {
			info, err := os.Lstat(filepath.Join(dir, entry.path))
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if ValidPicturePath(entry.path) && !pictureAt(dir, entry.path) {
				continue
			}
		}
		paths = append(paths, entry.path)
	}
	if len(paths) == 0 {
		return nil
	}
	if _, err := git(ctx, dir, append([]string{"add", "--all", "--"}, paths...)...); err != nil {
		return ErrUnsupportedLayout
	}
	return commitAs(ctx, dir, ActorYou, "Edited outside Factory", "save")
}

// requireNotebookClean refuses a save when anything outside pages/ and sources/ has uncommitted changes.
// Changes under pages/ are ignored: valid ones were committed by commitOutsideEdits, and the
// rest are skipped entries or leftover save files that must never block a save. Files under
// sources/ are never committed, so they never block a save either.
func requireNotebookClean(ctx context.Context, dir string) error {
	entries, err := notebookStatus(ctx, dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.path, notebookPagesDir+"/") && !strings.HasPrefix(entry.path, SourcesDir+"/") {
			return ErrDirty
		}
	}
	return nil
}
