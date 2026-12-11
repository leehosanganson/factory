package projectsfolder

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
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
	Hash      string    `json:"hash"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updated_at"`
}

var pagePathPattern = regexp.MustCompile(`^pages/[a-z0-9][a-z0-9._-]{0,79}\.md$`)

// ValidPagePath reports whether a notebook page path is a flat pages/ file name Factory
// will read or write. Names that look like secrets are refused, so no page is ever
// treated as one.
func ValidPagePath(pagePath string) bool {
	if !pagePathPattern.MatchString(pagePath) {
		return false
	}
	base := strings.TrimPrefix(pagePath, notebookPagesDir+"/")
	return !strings.HasPrefix(base, "id_") && !strings.Contains(base, ".env") &&
		!strings.Contains(base, ".pem") && !strings.Contains(base, ".npmrc")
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
	title = strings.TrimSpace(title)
	if !ValidNotebookTitle(title) {
		return "", ErrBadTitle
	}
	if template == "" {
		template = notebookDefaultTemplate
	}
	pages, err := notebookTemplatePages(template)
	if err != nil {
		return "", err
	}
	base := notebookSlug(title)
	for n := 1; n <= notebookSlugSuffixes+1; n++ {
		candidate := base
		if n > 1 {
			suffix := fmt.Sprintf("-%d", n)
			candidate = strings.TrimRight(truncateASCII(base, notebookSlugMax-len(suffix)), "-") + suffix
		}
		if !ValidName(candidate) {
			return "", ErrBadName
		}
		unlock := f.lockProject(candidate)
		_, statErr := os.Lstat(filepath.Join(f.root, candidate))
		if statErr == nil {
			unlock()
			continue
		}
		if !errors.Is(statErr, fs.ErrNotExist) {
			unlock()
			return "", ErrUnsupportedLayout
		}
		err := f.createNotebookLocked(ctx, candidate, title, template, pages)
		unlock()
		if err != nil {
			return "", err
		}
		return candidate, nil
	}
	return "", ErrAlreadyExists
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
func (f *Folder) createNotebookLocked(ctx context.Context, name, title, template string, pages []notebookPageFile) error {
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

func (f *Folder) writeNotebookFiles(ctx context.Context, dir, title, template string, pages []notebookPageFile) error {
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
		if err := os.WriteFile(filepath.Join(dir, page.Path), []byte(page.Content), 0o644); err != nil {
			return ErrUnsupportedLayout
		}
	}
	return f.initialize(ctx, dir, "Notebook created")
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

// ListPages lists a notebook's pages in name order. truncated says whether the notebook
// holds more pages than the list returns.
func (f *Folder) ListPages(ctx context.Context, name string) ([]Page, bool, error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return nil, false, err
	}
	exists, err := pagesDirExists(dir)
	if err != nil {
		return nil, false, err
	}
	if !exists {
		return []Page{}, false, nil
	}
	entries, err := os.ReadDir(filepath.Join(dir, notebookPagesDir))
	if err != nil {
		return nil, false, ErrUnsupportedLayout
	}
	pages := []Page{}
	for _, entry := range entries {
		if len(pages) == MaxNotebookPages {
			return pages, true, nil
		}
		if !ValidPagePath(notebookPagesDir + "/" + entry.Name()) {
			return nil, false, ErrPageUnsupported
		}
		page, _, err := readPageFile(dir, notebookPagesDir+"/"+entry.Name())
		if err != nil {
			return nil, false, err
		}
		pages = append(pages, page)
	}
	return pages, false, nil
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
	sum := sha256.Sum256(data)
	content := string(data)
	return Page{
		Path:      pagePath,
		Title:     pageTitle(pagePath, content),
		Hash:      hex.EncodeToString(sum[:]),
		Size:      int64(len(data)),
		UpdatedAt: info.ModTime().UTC(),
	}, content, nil
}

// pageTitle is the first "# " heading, or the file name made readable.
func pageTitle(pagePath, content string) string {
	for _, line := range strings.Split(content, "\n") {
		if heading, ok := strings.CutPrefix(line, "# "); ok {
			if title := strings.TrimSpace(heading); title != "" {
				return title
			}
		}
	}
	base := strings.TrimSuffix(path.Base(pagePath), ".md")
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
// with ErrPageChanged. Saving content identical to the page's current content changes nothing.
func (f *Folder) SavePage(ctx context.Context, name, pagePath, content, baseHash string, actor Actor, summary string) (Page, error) {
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
	if err := commitOutsideEdits(ctx, dir); err != nil {
		return Page{}, err
	}
	if err := requireClean(ctx, dir); err != nil {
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
	current, currentContent, currentErr := readPageFile(dir, pagePath)
	exists := currentErr == nil
	if currentErr != nil && !errors.Is(currentErr, ErrPageNotFound) {
		return Page{}, currentErr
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
	if exists && currentContent == content {
		return current, nil
	}
	if err := writePageAtomic(dir, pagePath, content); err != nil {
		return Page{}, ErrUnsupportedLayout
	}
	if _, err := git(ctx, dir, "add", "--", pagePath); err != nil {
		return Page{}, ErrUnsupportedLayout
	}
	kind := "save"
	if !exists {
		kind = "create"
	}
	if err := commitAs(ctx, dir, actor, pageSubject(actor, summary, pageTitle(pagePath, content)), kind); err != nil {
		return Page{}, err
	}
	page, _, err := readPageFile(dir, pagePath)
	return page, err
}

// pageSubject is the commit subject: a plain summary of at most 72 characters on one line.
func pageSubject(actor Actor, summary, title string) string {
	subject := strings.TrimSpace(strings.Join(strings.Fields(summary), " "))
	if subject == "" {
		who := "You"
		if actor == ActorFactory {
			who = "Factory"
		}
		subject = who + " edited " + title
	}
	if utf8.RuneCountInString(subject) > 72 {
		subject = string([]rune(subject)[:72])
	}
	return subject
}

// commitAs commits what is staged, with the actor's identity and the trailers History reads.
func commitAs(ctx context.Context, dir string, actor Actor, subject, kind string) error {
	message := subject + "\n\nFactory-Actor: " + string(actor) + "\nFactory-Kind: " + kind
	args := append(actorIdentity(actor), "commit", "--quiet", "-m", message)
	if _, err := git(ctx, dir, args...); err != nil {
		if errors.Is(err, ErrUnsafeGitConfig) {
			return err
		}
		return ErrUnsupportedLayout
	}
	return nil
}

// checkRoomForPage refuses a new page once the notebook holds MaxNotebookPages.
func checkRoomForPage(dir string) error {
	entries, err := os.ReadDir(filepath.Join(dir, notebookPagesDir))
	if err != nil {
		return ErrUnsupportedLayout
	}
	if len(entries) >= MaxNotebookPages {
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

// commitOutsideEdits commits changes made to pages/ or .factory/ outside Factory, as You,
// so they are kept before Factory's own change. Only plain page files and the metadata file
// are accepted; anything else refuses the save.
func commitOutsideEdits(ctx context.Context, dir string) error {
	out, err := git(ctx, dir, "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all", "--", notebookPagesDir, ".factory")
	if err != nil {
		if errors.Is(err, ErrUnsafeGitConfig) {
			return err
		}
		return ErrUnsupportedLayout
	}
	if out == "" {
		return nil
	}
	for _, entry := range nulSplit(out) {
		if len(entry) < 4 {
			return ErrPageUnsupported
		}
		status, changed := entry[:2], entry[3:]
		if strings.Contains(status, "D") {
			continue
		}
		if changed != notebookMetaPath && !ValidPagePath(changed) {
			return ErrPageUnsupported
		}
		if info, err := os.Lstat(filepath.Join(dir, changed)); err != nil || !info.Mode().IsRegular() {
			return ErrPageUnsupported
		}
	}
	if _, err := git(ctx, dir, "add", "--all", "--", notebookPagesDir, ".factory"); err != nil {
		return ErrUnsupportedLayout
	}
	return commitAs(ctx, dir, ActorYou, "Edited outside Factory", "save")
}
