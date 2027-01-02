package projectsfolder

import (
	"bytes"
	"errors"
	"regexp"
)

const (
	// MaxSourceChunkBytes is the largest piece of a file one add call writes. One piece, base64 in JSON,
	// fits the Worker's notebook channel with room to spare.
	MaxSourceChunkBytes = 256 << 10
	// MaxSourceUploads is how many files may be added to one notebook's sources folder at once.
	MaxSourceUploads = 3
)

// problemSourceAddKind is problemSourceKind for a file the person is adding from the dashboard.
const problemSourceAddKind = "This kind of file can't be added. Use PDF, Word (.docx), text, Markdown or CSV."

var sourceUploadIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidSourceUploadID reports whether id names one file being added: 32 lowercase hex characters.
func ValidSourceUploadID(id string) bool { return sourceUploadIDPattern.MatchString(id) }

// SourceNameProblem says in plain words why name can't be used for a source, or "" when it can.
func SourceNameProblem(name string) string {
	switch {
	case ValidSourceName(name):
		return ""
	case !sourceKindPattern.MatchString(name):
		return problemSourceAddKind
	}
	return problemSourceName + " Rename the file, then add it again."
}

// SourceChunk is one piece of a file the person adds to a notebook's sources folder. Upload names the file
// being added; Offset is where the piece goes; Done is set on the last piece.
type SourceChunk struct {
	Upload string
	File   string
	Offset int64
	Data   []byte
	Done   bool
}

// CheckSourceUpload checks a first piece, or all bytes before publishing a stored source.
func CheckSourceUpload(file string, data []byte, done bool) error {
	if !done && len(data) < sourceSniffBytes {
		return ErrBadInput
	}
	if err := checkSourceHead(data[:min(len(data), sourceSniffBytes)], file); err != nil {
		return addKindError(err)
	}
	if done && isWordSource(file) {
		_, err := wordSourceText(bytes.NewReader(data), int64(len(data)))
		return err
	}
	return nil
}

// addKindError is the refusal for a file being added whose start does not match its kind: a Word file's own
// reason, or that the file is not the kind its name says.
func addKindError(err error) error {
	if errors.Is(err, ErrSourceWordLocked) {
		return err
	}
	return ErrSourceKindMismatch
}
