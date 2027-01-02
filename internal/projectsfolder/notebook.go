package projectsfolder

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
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

// ReadNotebookMeta reports whether a project is a notebook and returns its metadata. A missing, oversize or
// malformed metadata file means the project is not a notebook. A metadata file that cannot be read is an error, so
// a caller never takes it for a plain project.
func (f *Folder) ReadNotebookMeta(name string) (NotebookMeta, bool, error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, err := f.project(name)
	if err != nil {
		return NotebookMeta{}, false, err
	}
	return readNotebookMeta(dir)
}

// refuseNotebook fails for a notebook in the old folder format, and for a folder whose metadata cannot be read. Such a
// folder is never set up, run, published into or changed as a code project.
func refuseNotebook(dir string) error {
	_, ok, err := readNotebookMeta(dir)
	if err != nil || ok {
		return ErrFolderNotebook
	}
	return nil
}

// readNotebookMeta reads .factory/notebook.json without following links. Only a file that is there and cannot be
// read gives an error.
func readNotebookMeta(dir string) (NotebookMeta, bool, error) {
	info, err := os.Lstat(filepath.Join(dir, ".factory"))
	if errors.Is(err, fs.ErrNotExist) {
		return NotebookMeta{}, false, nil
	}
	if err != nil {
		return NotebookMeta{}, false, err
	}
	if !info.IsDir() {
		return NotebookMeta{}, false, nil
	}
	path := filepath.Join(dir, notebookMetaPath)
	info, err = os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return NotebookMeta{}, false, nil
	}
	if err != nil {
		return NotebookMeta{}, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > notebookMetaMaxBytes {
		return NotebookMeta{}, false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return NotebookMeta{}, false, err
	}
	var meta NotebookMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return NotebookMeta{}, false, nil
	}
	if meta.Kind != NotebookKind || meta.Version != notebookVersion || !ValidNotebookTitle(meta.Title) {
		return NotebookMeta{}, false, nil
	}
	return meta, true, nil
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
}

const (
	problemPageName = "This name cannot be a page name. Rename the file to plain words that end in .md."
	problemLink     = "This is a link, not a page."
	problemFolder   = "This is a folder, not a page."
	problemLarge    = "This file is larger than 256 KB."
	problemText     = "This file is not plain text."
	problemRead     = "This file could not be read."
)

// PageText is one page's file name and text, as a download sends it.
type PageText struct {
	File    string
	Content string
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
