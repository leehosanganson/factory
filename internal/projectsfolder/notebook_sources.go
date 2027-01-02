package projectsfolder

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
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
