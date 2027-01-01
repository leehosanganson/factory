package projectsfolder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	// SourcesDir is the folder in a notebook where the person puts files an agent may use as sources.
	// Factory never commits it, so the files stay out of the notebook's history, downloads and results.
	SourcesDir = "sources"
	// SourcesWorkDirName is the folder in a job's workspace that holds copies of the sources the person
	// picked. The Worker writes it before the agent starts and removes it before the result is saved.
	SourcesWorkDirName = ".factory-sources"
	// MaxSourceBytes is the largest source file Factory lists or hands to an agent.
	MaxSourceBytes = 20 << 20
	// MaxHandOffSources is how many sources one hand-off may name.
	MaxHandOffSources = 10
	// MaxWebSources is the most web pages Factory saves for one run.
	MaxWebSources = 10
	// SourceReadBytes is the size of a piece in which a Worker fetches a document from the Controller.
	SourceReadBytes = 2 << 20
	// MaxListedSources is how many entries of the sources folder a list looks at and returns.
	MaxListedSources = 200
	// sourceSniffBytes is how much of a text source is checked for NUL bytes.
	sourceSniffBytes = 8 << 10
)

const (
	problemSourceKind = "This type can't be used. Use PDF, Word (.docx), text, Markdown or CSV."
	problemSourceName = "This name can't be used. Use letters, numbers, spaces, dots, dashes, underscores and brackets, starting with a letter or number."
	problemSourceType = "This file is not the kind its name says, such as a PDF that is not a PDF, or text that is not plain text."
	problemSourceSize = "Larger than 20 MB."
)

var (
	sourceNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._()-]{0,74}\.(?i:pdf|docx|txt|md|csv)$`)
	sourceKindPattern = regexp.MustCompile(`\.(?i:pdf|docx|txt|md|csv)$`)
)

// ValidSourceName reports whether name is a flat file name Factory will use as a source. It has no
// path separator and cannot start with a dot, so it never names a file outside sources/. Names that
// look like secrets are refused, as for pages.
func ValidSourceName(name string) bool {
	if !sourceNamePattern.MatchString(name) || strings.HasSuffix(name, " ") {
		return false
	}
	lower := strings.ToLower(name)
	return !strings.HasPrefix(lower, "id_") && !strings.Contains(lower, ".env") &&
		!strings.Contains(lower, ".pem") && !strings.Contains(lower, ".npmrc")
}

// Source is one file in a notebook's sources folder.
type Source struct {
	File string `json:"file"`
	Size int64  `json:"size"`
}

// SourceList is a notebook's usable sources in name order, and the entries that cannot be used
// with a plain reason.
type SourceList struct {
	Sources   []Source
	Skipped   []SkippedPage
	Truncated bool
}

// ListSources lists the files in the notebook's sources folder that an agent can be given. A
// missing folder is an empty list. Links, folders, unknown kinds and oversize files are skipped with
// a reason. At most MaxListedSources entries are looked at; when the folder holds more, Truncated is set.
func (f *Folder) ListSources(ctx context.Context, name string) (SourceList, error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return SourceList{}, err
	}
	list := SourceList{Sources: []Source{}, Skipped: []SkippedPage{}}
	sourcesDir, ok, err := openSourcesDir(dir)
	if err != nil || !ok {
		return list, err
	}
	defer sourcesDir.Close()
	entries, err := sourcesDir.ReadDir(MaxListedSources + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return SourceList{}, ErrUnsupportedLayout
	}
	// Files being added are left out, so a partial file is never shown or chosen.
	entries = slices.DeleteFunc(entries, func(entry fs.DirEntry) bool { return strings.HasPrefix(entry.Name(), sourceUploadPrefix) })
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	if len(entries) > MaxListedSources {
		entries, list.Truncated = entries[:MaxListedSources], true
	}
	for _, entry := range entries {
		size, err := checkSource(sourcesDir, entry.Name())
		if err != nil {
			list.Skipped = append(list.Skipped, SkippedPage{File: entry.Name(), Problem: sourceProblem(err, entry)})
			continue
		}
		list.Sources = append(list.Sources, Source{File: entry.Name(), Size: size})
	}
	return list, nil
}

// PrepareSources copies the named sources into dest/.factory-sources, so the agent can read them. A Word
// file is given as a plain-text copy named by SourceCopyName, because an agent can't read a .docx well.
// Every name is checked again here, because the request that names them is not trusted. A failure
// removes whatever was copied, so an agent never starts with part of its sources.
func (f *Folder) PrepareSources(ctx context.Context, name, dest string, files []string) error {
	return f.prepareSources(ctx, name, dest, files, true)
}

// PrepareResearchSources requires a fresh directory for the uploaded files and fetched pages.
func (f *Folder) PrepareResearchSources(ctx context.Context, name, dest string, files []string) error {
	return f.prepareSources(ctx, name, dest, files, false)
}

func (f *Folder) prepareSources(ctx context.Context, name, dest string, files []string, replace bool) error {
	if len(files) == 0 || len(files) > MaxHandOffSources {
		return ErrBadInput
	}
	seen := map[string]bool{}
	for _, file := range files {
		if !ValidSourceName(file) {
			return ErrBadSourceName
		}
		if seen[file] {
			return ErrBadInput
		}
		seen[file] = true
	}
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return err
	}
	sourcesDir, ok, err := openSourcesDir(dir)
	if err != nil {
		return err
	}
	if !ok {
		return ErrSourceMissing
	}
	defer sourcesDir.Close()
	target := filepath.Join(dest, SourcesWorkDirName)
	if replace {
		if err := os.RemoveAll(target); err != nil {
			return ErrUnsupportedLayout
		}
		if err := os.MkdirAll(target, 0o700); err != nil {
			return ErrUnsupportedLayout
		}
	} else if err := os.Mkdir(target, 0o700); err != nil {
		return ErrUnsupportedLayout
	}
	for _, file := range files {
		if err := copySource(sourcesDir, file, filepath.Join(target, SourceCopyName(file))); err != nil {
			_ = os.RemoveAll(target)
			return err
		}
	}
	return nil
}

// openSourcesDir opens the notebook's sources folder without following a link, and reports whether
// there is one. A sources entry that is a link or a file is refused, so no source is read from outside
// the notebook. Every source is then opened relative to this folder, so a later swap of the folder for
// a link does not change which files are read.
func openSourcesDir(dir string) (*os.File, bool, error) {
	opened, err := os.OpenFile(filepath.Join(dir, SourcesDir), os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, ErrSourceUnsupported
	}
	return opened, true, nil
}

// openSource opens one source in the sources folder for reading. The open does not follow a link and
// does not wait on a pipe, and the checks run on the opened file itself, so what is checked is what is read:
// a regular file of at most MaxSourceBytes.
func openSource(sourcesDir *os.File, file string) (*os.File, int64, error) {
	if !ValidSourceName(file) {
		return nil, 0, ErrBadSourceName
	}
	fd, err := unix.Openat(int(sourcesDir.Fd()), file, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, 0, ErrSourceMissing
	}
	if err != nil {
		return nil, 0, ErrSourceUnsupported
	}
	opened := os.NewFile(uintptr(fd), file)
	info, err := opened.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = opened.Close()
		return nil, 0, ErrSourceUnsupported
	}
	if info.Size() > MaxSourceBytes {
		_ = opened.Close()
		return nil, 0, ErrSourceTooLarge
	}
	return opened, info.Size(), nil
}

// checkSource reports a usable source's size. A Word file's text is taken as for an agent, so a file
// listed as usable is one the agent can be given.
func checkSource(sourcesDir *os.File, file string) (int64, error) {
	opened, size, err := openSource(sourcesDir, file)
	if err != nil {
		return 0, err
	}
	defer opened.Close()
	if _, err := readSourceHead(opened, file); err != nil {
		return 0, err
	}
	if isWordSource(file) {
		_, err = wordSourceText(opened, size)
	}
	return size, err
}

// readSourceHead reads the start of a source and checks that it matches the kind its name says.
func readSourceHead(opened *os.File, file string) ([]byte, error) {
	head := make([]byte, sourceSniffBytes)
	n, err := io.ReadFull(opened, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, ErrSourceUnsupported
	}
	head = head[:n]
	if err := checkSourceHead(head, file); err != nil {
		return nil, err
	}
	return head, nil
}

// checkSourceHead checks that the start of a source matches the kind its name says: a PDF header for
// .pdf, a zip header for .docx, and no NUL bytes for text. A password-protected Word file says so.
func checkSourceHead(head []byte, file string) error {
	switch {
	case strings.EqualFold(filepath.Ext(file), ".pdf") && bytes.HasPrefix(head, []byte("%PDF-")):
		return nil
	case strings.EqualFold(filepath.Ext(file), ".pdf"):
		return ErrSourceUnsupported
	case isWordSource(file) && bytes.HasPrefix(head, zipHeader):
		return nil
	case isWordSource(file) && bytes.HasPrefix(head, lockedWordHeader):
		return ErrSourceWordLocked
	case isWordSource(file):
		return ErrSourceUnsupported
	case bytes.IndexByte(head, 0) >= 0:
		return ErrSourceUnsupported
	}
	return nil
}

// WebSourceName names a web page that Factory saves for a run. The run's ID keeps the pages of two runs apart.
func WebSourceName(job string, n int) string {
	return fmt.Sprintf("web-%s-%d.md", job[:min(len(job), 8)], n)
}

// SourceCopy returns what the agent reads of a whole source, to be saved as SourceCopyName: the file itself, or the text
// of a Word file after a line naming it.
func SourceCopy(file string, data []byte) ([]byte, error) {
	if !ValidSourceName(file) {
		return nil, ErrBadSourceName
	}
	if len(data) > MaxSourceBytes {
		return nil, ErrSourceTooLarge
	}
	if err := checkSourceHead(data[:min(len(data), sourceSniffBytes)], file); err != nil {
		return nil, err
	}
	if !isWordSource(file) {
		return data, nil
	}
	text, err := wordSourceText(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	copied := []byte(wordCopyHeader(file) + text)
	if len(copied) > MaxSourceBytes {
		return nil, ErrSourceTooLarge
	}
	return copied, nil
}

// copySource copies one checked source to dest, writing at most MaxSourceBytes. A Word file is written as
// its text, after a line naming the file.
func copySource(sourcesDir *os.File, file, dest string) error {
	opened, size, err := openSource(sourcesDir, file)
	if err != nil {
		return err
	}
	defer opened.Close()
	head, err := readSourceHead(opened, file)
	if err != nil {
		return err
	}
	// rest is what follows head: the rest of the file, or nothing once a Word file is turned into its text.
	var rest io.Reader = opened
	if isWordSource(file) {
		text, err := wordSourceText(opened, size)
		if err != nil {
			return err
		}
		head, rest = []byte(wordCopyHeader(file)+text), bytes.NewReader(nil)
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return ErrUnsupportedLayout
	}
	_, err = out.Write(head)
	var written int64
	if err == nil {
		written, err = io.Copy(out, io.LimitReader(rest, MaxSourceBytes+1-int64(len(head))))
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return ErrUnsupportedLayout
	}
	if int64(len(head))+written > MaxSourceBytes {
		return ErrSourceTooLarge
	}
	return nil
}

// sourceProblem maps a source check failure to a plain reason for the list.
func sourceProblem(err error, entry fs.DirEntry) string {
	switch {
	case entry.Type()&fs.ModeSymlink != 0:
		return problemLink
	case entry.IsDir():
		return problemFolder
	case errors.Is(err, ErrBadSourceName) && !sourceKindPattern.MatchString(entry.Name()):
		return problemSourceKind
	case errors.Is(err, ErrBadSourceName):
		return problemSourceName
	case errors.Is(err, ErrSourceTooLarge):
		return problemSourceSize
	case errors.Is(err, ErrSourceWordLocked), errors.Is(err, ErrSourceWordUnreadable), errors.Is(err, ErrSourceWordTooLarge):
		return err.Error()
	case errors.Is(err, ErrSourceUnsupported):
		return problemSourceType
	}
	return problemRead
}
