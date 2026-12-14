package projectsfolder

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"path/filepath"
	"strings"
)

const (
	// maxWordXMLBytes is the most of a Word file's main part Factory unpacks. A .docx is a zip archive, and
	// a small one can unpack to far more, so reading stops here whatever the archive says.
	maxWordXMLBytes = 50 << 20
	// maxWordTextBytes is the most text Factory takes from one Word file.
	maxWordTextBytes = MaxSourceBytes
	// maxWordXMLDepth is the deepest nesting of elements Factory reads. Word documents nest a few dozen deep;
	// the XML reader keeps every open element, so a file nested millions deep would use memory without end.
	maxWordXMLDepth = 1000
	// wordMainPart is the part of a .docx that holds the document's text.
	wordMainPart = "word/document.xml"
	// wordCopySuffix ends the name of the text copy of a Word file. No source name ends this way, so the
	// copy never has the name of another source.
	wordCopySuffix = ".text"
)

var (
	zipHeader = []byte("PK\x03\x04")
	// lockedWordHeader starts a password-protected .docx: Word stores it in an older container, not a zip.
	lockedWordHeader = []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}
)

// isWordSource reports whether file names a Word (.docx) source.
func isWordSource(file string) bool { return strings.EqualFold(filepath.Ext(file), ".docx") }

// SourceCopyName is the name of the copy of file the agent reads: the file's own name, or for a Word file,
// a plain-text copy named after it.
func SourceCopyName(file string) string {
	if isWordSource(file) {
		return file + wordCopySuffix
	}
	return file
}

// wordCopyHeader starts the text copy of a Word file, so the agent cites the file the person gave.
func wordCopyHeader(file string) string {
	return "Text taken from " + file + ". Cite it as " + file + ".\n\n"
}

// wordSourceText takes the text of a .docx: paragraphs as lines, tabs and line breaks kept, table cells
// joined by " | " and table rows as lines. Only the main part is read, into memory; no entry is written
// anywhere. A file that is not a .docx, is password protected, or holds more than Factory reads is refused.
func wordSourceText(r io.ReaderAt, size int64) (string, error) {
	head := make([]byte, len(lockedWordHeader))
	if n, _ := r.ReadAt(head, 0); bytes.Equal(head[:n], lockedWordHeader) {
		return "", ErrSourceWordLocked
	}
	archive, err := zip.NewReader(r, size)
	if err != nil {
		return "", ErrSourceWordUnreadable
	}
	var main *zip.File
	for _, entry := range archive.File {
		if entry.Name == wordMainPart {
			main = entry
			break
		}
	}
	switch {
	case main == nil:
		return "", ErrSourceWordUnreadable
	case main.Flags&0x1 != 0:
		return "", ErrSourceWordLocked
	case main.UncompressedSize64 > maxWordXMLBytes:
		return "", ErrSourceWordTooLarge
	}
	part, err := main.Open()
	if err != nil {
		return "", ErrSourceWordUnreadable
	}
	defer part.Close()
	// The archive's stated size may be false, so the bytes actually unpacked are capped as well.
	limited := &io.LimitedReader{R: part, N: maxWordXMLBytes + 1}
	text, err := wordDocumentText(limited)
	if limited.N <= 0 {
		return "", ErrSourceWordTooLarge
	}
	return text, err
}

// wordDocumentText walks the main part's XML and writes out its text.
func wordDocumentText(r io.Reader) (string, error) {
	decoder := xml.NewDecoder(r)
	var out bytes.Buffer
	inText := false
	depth := 0
	fallback := 0   // depth inside mc:Fallback, which repeats the text of the mc:Choice before it
	var cells []int // cells seen so far in each open table row, innermost last
	inCell := func() bool { return len(cells) > 0 }
	trimSpaces := func() { out.Truncate(len(bytes.TrimRight(out.Bytes(), " "))) }
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", ErrSourceWordUnreadable
		}
		switch t := token.(type) {
		case xml.StartElement:
			if depth++; depth > maxWordXMLDepth {
				return "", ErrSourceWordUnreadable
			}
			if t.Name.Local == "Fallback" {
				fallback++
			}
			if fallback > 0 {
				continue
			}
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				out.WriteByte('\t')
			case "br", "cr":
				if inCell() {
					out.WriteByte(' ')
				} else {
					out.WriteByte('\n')
				}
			case "tr":
				cells = append(cells, 0)
			case "tc":
				if inCell() {
					if cells[len(cells)-1] > 0 {
						trimSpaces()
						out.WriteString(" | ")
					}
					cells[len(cells)-1]++
				}
			}
		case xml.EndElement:
			depth--
			if t.Name.Local == "Fallback" && fallback > 0 {
				fallback--
				continue
			}
			if fallback > 0 {
				continue
			}
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				if inCell() {
					out.WriteByte(' ')
				} else {
					out.WriteByte('\n')
				}
			case "tr":
				if inCell() {
					cells = cells[:len(cells)-1]
					trimSpaces()
					out.WriteByte('\n')
				}
			}
		case xml.CharData:
			if inText && fallback == 0 {
				out.Write(t)
			}
		}
		if out.Len() > maxWordTextBytes {
			return "", ErrSourceWordTooLarge
		}
	}
	return out.String(), nil
}
