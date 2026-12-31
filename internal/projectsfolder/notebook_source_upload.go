package projectsfolder

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// MaxSourceChunkBytes is the largest piece of a file one add call writes. One piece, base64 in JSON,
	// fits the Worker's notebook channel with room to spare.
	MaxSourceChunkBytes = 256 << 10
	// MaxSourceUploads is how many files may be added to one notebook's sources folder at once.
	MaxSourceUploads = 3
	// sourceUploadPrefix starts the name of a file being added. The name starts with a dot, so it never
	// passes the source name rule and is never given to an agent; the list leaves it out.
	sourceUploadPrefix = ".upload-"
	// sourceUploadStale is how long a file being added may go without a new piece before a new upload
	// removes it, such as after the person closed the page partway.
	sourceUploadStale = 2 * time.Minute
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

// AddSource writes one piece of a file being added to the notebook's sources folder. The pieces go to a
// hidden partial file, opened in the sources folder without following a link, and the last piece checks
// the whole file and gives it its name, without replacing a file of that name. The first piece also checks
// the name, that no file has it yet, the kind, and how many files are being added at once. A piece sent
// again after a lost answer is accepted once. Any refusal after the first piece removes the partial file.
// It returns the file's name and the size written so far.
func (f *Folder) AddSource(ctx context.Context, name string, chunk SourceChunk) (Source, error) {
	if !ValidSourceUploadID(chunk.Upload) || chunk.Offset < 0 || len(chunk.Data) > MaxSourceChunkBytes || len(chunk.Data) == 0 && !chunk.Done {
		return Source{}, ErrBadInput
	}
	if !ValidSourceName(chunk.File) {
		return Source{}, ErrBadSourceName
	}
	first := chunk.Offset == 0
	if first && !chunk.Done && len(chunk.Data) < sourceSniffBytes {
		// The first piece holds the start the kind check reads, unless it is the whole file.
		return Source{}, ErrBadInput
	}
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return Source{}, err
	}
	if first {
		if err := os.Mkdir(filepath.Join(dir, SourcesDir), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return Source{}, ErrUnsupportedLayout
		}
	}
	sourcesDir, ok, err := openSourcesDir(dir)
	if err != nil {
		return Source{}, err
	}
	if !ok {
		return Source{}, ErrSourceUploadLost
	}
	defer sourcesDir.Close()
	dirFD := int(sourcesDir.Fd())
	partial := sourceUploadPrefix + chunk.Upload
	fail := func(err error) (Source, error) {
		_ = unix.Unlinkat(dirFD, partial, 0)
		return Source{}, err
	}
	if chunk.Offset > MaxSourceBytes-int64(len(chunk.Data)) {
		return fail(ErrSourceUploadTooLarge)
	}
	end := chunk.Offset + int64(len(chunk.Data))
	if first {
		var st unix.Stat_t
		switch err := unix.Fstatat(dirFD, chunk.File, &st, unix.AT_SYMLINK_NOFOLLOW); {
		case err == nil && chunk.Done && sourceAlreadyAdded(dirFD, chunk):
			return Source{File: chunk.File, Size: end}, nil
		case err == nil:
			return fail(&SourceExistsError{File: chunk.File})
		case !errors.Is(err, unix.ENOENT):
			return fail(ErrUnsupportedLayout)
		}
		if err := checkSourceHead(chunk.Data[:min(len(chunk.Data), sourceSniffBytes)], chunk.File); err != nil {
			return fail(addKindError(err))
		}
		if active, err := otherUploads(sourcesDir, sourceUploadPrefix, partial); err != nil {
			return Source{}, err
		} else if active >= MaxSourceUploads {
			return Source{}, ErrSourceUploadsBusy
		}
	}
	file, err := writeUploadPiece(dirFD, partial, chunk.Offset, chunk.Data)
	if errors.Is(err, fs.ErrNotExist) {
		if chunk.Done && sourceAlreadyAdded(dirFD, chunk) {
			return Source{File: chunk.File, Size: end}, nil
		}
		return Source{}, ErrSourceUploadLost
	}
	if err != nil {
		return fail(err)
	}
	defer file.Close()
	if !chunk.Done {
		return Source{File: chunk.File, Size: end}, nil
	}
	if _, err := file.Seek(0, 0); err != nil {
		return fail(ErrUnsupportedLayout)
	}
	if _, err := readSourceHead(file, chunk.File); err != nil {
		return fail(addKindError(err))
	}
	if isWordSource(chunk.File) {
		if _, err := wordSourceText(file, end); err != nil {
			return fail(err)
		}
	}
	if err := file.Sync(); err != nil {
		return fail(ErrUnsupportedLayout)
	}
	// A link to the new name fails when the name exists, so a file put there meanwhile is never replaced.
	if err := unix.Linkat(dirFD, partial, dirFD, chunk.File, 0); err != nil {
		if errors.Is(err, unix.EEXIST) {
			return fail(&SourceExistsError{File: chunk.File})
		}
		return fail(ErrUnsupportedLayout)
	}
	_ = unix.Unlinkat(dirFD, partial, 0)
	_ = sourcesDir.Sync()
	return Source{File: chunk.File, Size: end}, nil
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

// writeUploadPiece writes one piece to the partial file of an upload in an opened folder, without following a link, and
// returns the open file. The first piece makes the file. It returns fs.ErrNotExist when a later piece finds none.
func writeUploadPiece(dirFD int, partial string, offset int64, data []byte) (_ *os.File, err error) {
	flags := unix.O_RDWR | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	if offset == 0 {
		flags |= unix.O_CREAT
	}
	fd, err := unix.Openat(dirFD, partial, flags, 0o600)
	if errors.Is(err, unix.ENOENT) {
		return nil, fs.ErrNotExist
	}
	if err != nil {
		return nil, ErrSourceUploadLost
	}
	file := os.NewFile(uintptr(fd), partial)
	defer func() {
		if err != nil {
			_ = file.Close()
		}
	}()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrSourceUploadLost
	}
	switch info.Size() {
	case offset:
		if _, err := file.WriteAt(data, offset); err != nil {
			return nil, ErrUnsupportedLayout
		}
	case offset + int64(len(data)):
		// The piece was written before and its answer was lost; it is accepted once it matches.
		written := make([]byte, len(data))
		if _, err := file.ReadAt(written, offset); err != nil || !bytes.Equal(written, data) {
			return nil, ErrSourceUploadLost
		}
	default:
		return nil, ErrSourceUploadLost
	}
	return file, nil
}

// addKindError is the refusal for a file being added whose start does not match its kind: a Word file's own
// reason, or that the file is not the kind its name says.
func addKindError(err error) error {
	if errors.Is(err, ErrSourceWordLocked) {
		return err
	}
	return ErrSourceKindMismatch
}

// sourceAlreadyAdded reports whether the last piece of an upload was already written and the file given its
// name, so a last piece sent again after its answer was lost is answered as done. The named file must be a
// regular file that ends with that piece.
func sourceAlreadyAdded(dirFD int, chunk SourceChunk) bool {
	fd, err := unix.Openat(dirFD, chunk.File, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	file := os.NewFile(uintptr(fd), chunk.File)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != chunk.Offset+int64(len(chunk.Data)) {
		return false
	}
	written := make([]byte, len(chunk.Data))
	_, err = file.ReadAt(written, chunk.Offset)
	return err == nil && bytes.Equal(written, chunk.Data)
}

// AbortSource removes the partial file of an upload the person stopped or that failed. A partial file
// that is already gone is not an error.
func (f *Folder) AbortSource(ctx context.Context, name, upload string) error {
	if !ValidSourceUploadID(upload) {
		return ErrBadInput
	}
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return err
	}
	sourcesDir, ok, err := openSourcesDir(dir)
	if err != nil || !ok {
		return err
	}
	defer sourcesDir.Close()
	if err := unix.Unlinkat(int(sourcesDir.Fd()), sourceUploadPrefix+upload, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return ErrUnsupportedLayout
	}
	return nil
}

// otherUploads removes partial files no piece reached for a while, and counts the others that are still being added.
// Their names start with prefix. own is the new upload's partial file, which a retried first piece may already have made.
func otherUploads(dir *os.File, prefix, own string) (int, error) {
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return 0, ErrUnsupportedLayout
	}
	active := 0
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) || entry.Name() == own {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if time.Since(info.ModTime()) > sourceUploadStale {
			_ = unix.Unlinkat(int(dir.Fd()), entry.Name(), 0)
			continue
		}
		active++
	}
	return active, nil
}
