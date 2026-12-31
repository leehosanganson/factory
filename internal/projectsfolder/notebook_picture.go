package projectsfolder

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// MaxPictureBytes is the largest picture Factory adds or shows.
	MaxPictureBytes = 10 << 20
	// MaxNotebookPictures is how many pictures a notebook may hold.
	MaxNotebookPictures = 500
	// MaxPictureChunkBytes is the largest piece of a picture one add call writes, as for a source.
	MaxPictureChunkBytes = MaxSourceChunkBytes
	// MaxPictureReadBytes is the largest piece of a picture one read call returns. In base64 it leaves room under the
	// size of one Worker answer.
	MaxPictureReadBytes = 512 << 10
	// MaxPictureUploads is how many pictures may be added to one notebook at once.
	MaxPictureUploads = 8
	// A notebook over the project limits can't be opened at all, so pictures stop short of them and leave this much
	// room for pages.
	pictureSpareBytes = 20 << 20
	pictureSpareFiles = 500
	// pictureHeadBytes is how much of a picture's start shows its kind.
	pictureHeadBytes = 12
	// The name of a picture being added. It is a save file, so no list shows it, no save commits it, and it is removed
	// when it is old.
	pictureUploadPrefix = ".save-picture-"
	pictureUploadSuffix = ".tmp"
)

var pictureEnding = regexp.MustCompile(`(?i)\.(?:png|jpe?g|gif|webp)$`)

// Picture is one picture in pages/. File is its name there, such as Kitchen plan.png.
type Picture struct {
	File string `json:"file"`
	Size int64  `json:"size"`
	// Only page lists include the file modification time.
	UpdatedAt time.Time `json:"updated_at,omitzero"`
}

// ValidPictureName reports whether file is a name a picture in a notebook may have: the rule for pages, with the ending
// of a picture instead of .md.
func ValidPictureName(file string) bool {
	ending := pictureEnding.FindString(file)
	return ending != "" && validNameStem(strings.TrimSuffix(file, ending)) && !secretPageName(file)
}

// ValidPicturePath is ValidPictureName for a path in the notebook, such as pages/Kitchen plan.png.
func ValidPicturePath(picturePath string) bool {
	base, ok := strings.CutPrefix(picturePath, notebookPagesDir+"/")
	return ok && ValidPictureName(base)
}

// PagePictures names the pictures of the notebook that a page shows or links to, once each.
func PagePictures(content string) []string {
	var files []string
	for _, link := range textLinks(PageBody(content)) {
		if ValidPictureName(link.file) && !slices.Contains(files, link.file) {
			files = append(files, link.file)
		}
	}
	return files
}

// PictureContentType is the media type of a picture with this name.
func PictureContentType(file string) string {
	switch strings.ToLower(path.Ext(file)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	}
	return "application/octet-stream"
}

// PictureMatchesName reports whether a file that starts with head is the kind of picture its name says.
func PictureMatchesName(head []byte, file string) bool {
	switch PictureContentType(file) {
	case "image/png":
		return bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n"))
	case "image/jpeg":
		return bytes.HasPrefix(head, []byte("\xff\xd8\xff"))
	case "image/gif":
		return bytes.HasPrefix(head, []byte("GIF87a")) || bytes.HasPrefix(head, []byte("GIF89a"))
	case "image/webp":
		return len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP"
	}
	return false
}

// PictureNames visits the possible names in the same order as a folder upload.
func PictureNames(file string, count int) func(func(string) bool) {
	return func(yield func(string) bool) {
		for attempt := 1; attempt <= count+1; attempt++ {
			if !yield(pictureFileName(file, attempt)) {
				return
			}
		}
	}
}

// pictureFileName is the name a new picture gets. Attempt 2 and later add a number, as for a page. The ending is in
// lower case.
func pictureFileName(file string, attempt int) string {
	ending := pictureEnding.FindString(file)
	name, number := strings.TrimSuffix(file, ending), ""
	if attempt > 1 {
		number = " " + strconv.Itoa(attempt)
		name = shortPageName(name, number)
	}
	return name + number + strings.ToLower(ending)
}

// openPagesDir opens the notebook's pages folder without following a link. Pictures are opened relative to it, so a
// later swap of the folder for a link does not change which files are read or written.
func openPagesDir(dir string) (*os.File, error) {
	opened, err := os.OpenFile(filepath.Join(dir, notebookPagesDir), os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrPictureMissing
	}
	if err != nil {
		return nil, ErrPageUnsupported
	}
	return opened, nil
}

// openPicture opens one picture in pages/, without following a link or waiting on a pipe. The checks run on the opened
// file: a regular file, within the size limit, that is the kind of picture its name says.
func openPicture(pagesDir *os.File, file string) (*os.File, int64, error) {
	if !ValidPictureName(file) {
		return nil, 0, ErrBadPictureName
	}
	fd, err := unix.Openat(int(pagesDir.Fd()), file, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, 0, ErrPictureMissing
	}
	if err != nil {
		return nil, 0, ErrPictureUnsupported
	}
	opened := os.NewFile(uintptr(fd), file)
	size, err := checkOpenPicture(opened, file)
	if err != nil {
		_ = opened.Close()
		return nil, 0, err
	}
	return opened, size, nil
}

func checkOpenPicture(opened *os.File, file string) (int64, error) {
	info, err := opened.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return 0, ErrPictureUnsupported
	}
	if info.Size() > MaxPictureBytes {
		return 0, ErrPictureTooLarge
	}
	head := make([]byte, pictureHeadBytes)
	n, err := opened.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, ErrPictureUnsupported
	}
	if !PictureMatchesName(head[:n], file) {
		return 0, ErrPictureKind
	}
	return info.Size(), nil
}

func checkPicture(pagesDir *os.File, file string) (Picture, error) {
	opened, size, err := openPicture(pagesDir, file)
	if err != nil {
		return Picture{}, err
	}
	defer opened.Close()
	info, err := opened.Stat()
	if err != nil {
		return Picture{}, ErrPictureUnsupported
	}
	return Picture{File: file, Size: size, UpdatedAt: info.ModTime()}, nil
}

// pictureAt reports whether the notebook holds a picture Factory can show at this path.
func pictureAt(dir, picturePath string) bool {
	pagesDir, err := openPagesDir(dir)
	if err != nil {
		return false
	}
	defer pagesDir.Close()
	_, err = checkPicture(pagesDir, strings.TrimPrefix(picturePath, notebookPagesDir+"/"))
	return err == nil
}

// readPicture reads a whole picture. It reads one byte more than it may hold, so a file that grew meanwhile is refused.
func readPicture(pagesDir *os.File, file string) ([]byte, error) {
	opened, _, err := openPicture(pagesDir, file)
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	data, err := io.ReadAll(io.LimitReader(opened, MaxPictureBytes+1))
	switch {
	case err != nil:
		return nil, ErrPictureUnsupported
	case len(data) > MaxPictureBytes:
		return nil, ErrPictureTooLarge
	case !PictureMatchesName(data, file):
		return nil, ErrPictureKind
	}
	return data, nil
}

// pictureTitle is what a list calls a picture: its name without the ending.
func pictureTitle(picturePath string) string {
	return strings.TrimSuffix(path.Base(picturePath), path.Ext(picturePath))
}

// pictureVersion reads a picture at a version, with the checks a picture in the folder gets.
func pictureVersion(ctx context.Context, dir, picturePath, versionID string) (string, error) {
	spec := versionID + ":" + picturePath
	sizeOut, err := git(ctx, dir, "cat-file", "-s", spec)
	if err != nil {
		return "", ErrVersionNotFound
	}
	size, err := strconv.ParseInt(sizeOut, 10, 64)
	if err != nil {
		return "", ErrVersionNotFound
	}
	if size > MaxPictureBytes {
		return "", ErrPictureTooLarge
	}
	data, err := gitRaw(ctx, dir, "cat-file", "blob", spec)
	if err != nil {
		return "", ErrVersionNotFound
	}
	if !PictureMatchesName([]byte(data[:min(len(data), pictureHeadBytes)]), path.Base(picturePath)) {
		return "", ErrPictureKind
	}
	return data, nil
}

// pictureProblem maps a picture that can't be shown to a plain reason for the list.
func pictureProblem(err error) string {
	switch {
	case errors.Is(err, ErrBadPictureName):
		return "This name cannot be a picture name. Rename the file to plain words that end in .png, .jpg, .jpeg, .gif or .webp."
	case errors.Is(err, ErrPictureTooLarge):
		return "This picture is larger than 10 MB."
	case errors.Is(err, ErrPictureKind):
		return "This file is not the kind of picture its name says."
	case errors.Is(err, ErrPicturesFull):
		return err.Error()
	}
	return problemRead
}

// PicturePiece is a piece of a picture, with the size and hash of the whole file it was cut from. Pieces with the same
// hash belong to one picture.
type PicturePiece struct {
	Size int64
	Hash string
	Data []byte
}

// ReadPicture returns a piece of at most limit bytes of a picture, from offset. With limit 0 it returns only the size
// and the hash.
func (f *Folder) ReadPicture(ctx context.Context, name, file string, offset int64, limit int) (PicturePiece, error) {
	if offset < 0 || limit < 0 || limit > MaxPictureReadBytes {
		return PicturePiece{}, ErrBadInput
	}
	data, err := f.PictureFile(ctx, name, file)
	if err != nil {
		return PicturePiece{}, err
	}
	return pieceOf(data, offset, limit), nil
}

func pieceOf(data []byte, offset int64, limit int) PicturePiece {
	sum := sha256.Sum256(data)
	from := min(offset, int64(len(data)))
	to := min(from+int64(limit), int64(len(data)))
	return PicturePiece{Size: int64(len(data)), Hash: hex.EncodeToString(sum[:]), Data: data[from:to]}
}

// ReadResultPicture is ReadPicture for a saved result, kept or not: the picture as the job left it, or, with before, as
// it was when the job started.
func (f *Folder) ReadResultPicture(ctx context.Context, name, shortID, file string, before bool, offset int64, limit int) (PicturePiece, error) {
	if offset < 0 || limit < 0 || limit > MaxPictureReadBytes || !validShortID(shortID) {
		return PicturePiece{}, ErrBadInput
	}
	if !ValidPictureName(file) {
		return PicturePiece{}, ErrBadPictureName
	}
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return PicturePiece{}, err
	}
	rev, err := revParse(ctx, dir, branchRef(shortID))
	if err != nil {
		return PicturePiece{}, ErrUnsupportedLayout
	}
	if rev == "" {
		return PicturePiece{}, ErrPictureMissing
	}
	if before {
		if rev, err = resultBase(ctx, dir, rev); err != nil {
			return PicturePiece{}, err
		}
	}
	picturePath := notebookPagesDir + "/" + file
	if mode, err := pageFileMode(ctx, dir, rev, picturePath); err != nil {
		return PicturePiece{}, err
	} else if mode == "" {
		return PicturePiece{}, ErrPictureMissing
	}
	data, err := pageSideContent(ctx, dir, rev, picturePath)
	if errors.Is(err, ErrPageUnsupported) {
		return PicturePiece{}, ErrPictureUnsupported
	}
	if err != nil {
		return PicturePiece{}, err
	}
	return pieceOf([]byte(data), offset, limit), nil
}

// PictureFile returns the whole of a picture.
func (f *Folder) PictureFile(ctx context.Context, name, file string) ([]byte, error) {
	if !ValidPictureName(file) {
		return nil, ErrBadPictureName
	}
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return nil, err
	}
	pagesDir, err := openPagesDir(dir)
	if err != nil {
		return nil, err
	}
	defer pagesDir.Close()
	if exact, _, err := pageOnDisk(dir, notebookPagesDir+"/"+file); err != nil {
		return nil, err
	} else if !exact {
		return nil, ErrPictureMissing
	}
	return readPicture(pagesDir, file)
}

// PictureChunk is one piece of a picture the person adds. Upload names the picture being added; Offset is where the
// piece goes; Done is set on the last piece.
type PictureChunk struct {
	Upload string
	File   string
	Offset int64
	Data   []byte
	Done   bool
}

func pictureUploadFile(prefix, upload string) string { return prefix + upload + pictureUploadSuffix }

// AddPicture writes one piece of a picture being added to pages/. The pieces go to a hidden file, and the last piece
// gives the picture its name and commits it as You. A name that is taken gets a number, as a new page does, so no file is
// ever replaced. When the same picture is already there under that name or its numbered names, that one is the answer
// and no second file is made. Any refusal of the picture itself removes the hidden file. The answer holds the name the
// picture has, and the size written so far.
func (f *Folder) AddPicture(ctx context.Context, name string, chunk PictureChunk, credits ...string) (Picture, error) {
	if !ValidSourceUploadID(chunk.Upload) || chunk.Offset < 0 || len(chunk.Data) > MaxPictureChunkBytes || len(chunk.Data) == 0 && !chunk.Done {
		return Picture{}, ErrBadInput
	}
	if !ValidPictureName(chunk.File) {
		return Picture{}, ErrBadPictureName
	}
	first := chunk.Offset == 0
	if first && !chunk.Done && len(chunk.Data) < pictureHeadBytes {
		return Picture{}, ErrBadInput
	}
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return Picture{}, err
	}
	if first {
		if err := os.Mkdir(filepath.Join(dir, notebookPagesDir), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return Picture{}, ErrUnsupportedLayout
		}
	}
	pagesDir, err := openPagesDir(dir)
	if errors.Is(err, ErrPictureMissing) {
		return Picture{}, ErrSourceUploadLost
	}
	if err != nil {
		return Picture{}, err
	}
	defer pagesDir.Close()
	dirFD := int(pagesDir.Fd())
	partial := pictureUploadFile(pictureUploadPrefix, chunk.Upload)
	fail := func(err error) (Picture, error) {
		_ = unix.Unlinkat(dirFD, partial, 0)
		return Picture{}, err
	}
	if chunk.Offset > MaxPictureBytes-int64(len(chunk.Data)) {
		return fail(ErrPictureTooLarge)
	}
	end := chunk.Offset + int64(len(chunk.Data))
	if first {
		if !PictureMatchesName(chunk.Data, chunk.File) {
			return fail(ErrPictureKind)
		}
		if active, err := otherUploads(pagesDir, pictureUploadPrefix, partial); err != nil {
			return Picture{}, err
		} else if active >= MaxPictureUploads {
			return Picture{}, ErrPictureUploadsBusy
		}
	}
	// The last piece can come again after its answer was lost. Then the picture is there, and needs no more room.
	if chunk.Done {
		if _, err := os.Lstat(filepath.Join(dir, notebookPagesDir, partial)); errors.Is(err, fs.ErrNotExist) {
			if added, ok := pictureAlreadyAdded(pagesDir, chunk); ok {
				return added, nil
			}
		}
	}
	if !f.roomForPicture(dir, int64(len(chunk.Data))) {
		return fail(ErrPicturesNoRoom)
	}
	file, err := writeUploadPiece(dirFD, partial, chunk.Offset, chunk.Data)
	if errors.Is(err, fs.ErrNotExist) {
		return Picture{}, ErrSourceUploadLost
	}
	if err != nil {
		return fail(err)
	}
	defer file.Close()
	if !chunk.Done {
		return Picture{File: chunk.File, Size: end}, nil
	}
	if _, err := checkOpenPicture(file, chunk.File); err != nil {
		return fail(err)
	}
	data := make([]byte, end)
	if _, err := file.ReadAt(data, 0); err != nil {
		return fail(ErrUnsupportedLayout)
	}
	// From here a refusal keeps the hidden file, so the last piece can be sent again.
	if err := commitOutsideEdits(ctx, dir); err != nil {
		return Picture{}, err
	}
	if err := requireNotebookClean(ctx, dir); err != nil {
		return Picture{}, err
	}
	final, same, pictures, err := newPictureName(pagesDir, chunk.File, data)
	if err != nil {
		return Picture{}, err
	}
	if !same {
		if pictures >= MaxNotebookPictures {
			return fail(ErrPicturesFull)
		}
		if err := file.Chmod(0o644); err != nil {
			return fail(ErrUnsupportedLayout)
		}
		if err := file.Sync(); err != nil {
			return fail(ErrUnsupportedLayout)
		}
		// A link to the new name fails when the name exists, so a file put there meanwhile is never replaced.
		if err := unix.Linkat(dirFD, partial, dirFD, final, 0); err != nil {
			return Picture{}, ErrUnsupportedLayout
		}
		picturePath := notebookPagesDir + "/" + final
		if _, err := git(ctx, dir, "add", "--", picturePath); err != nil {
			return Picture{}, ErrUnsupportedLayout
		}
		title := pictureTitle(final)
		if err := commitAs(ctx, dir, ActorYou, PageSubject(ActorYou, "Added "+title, title), "create", contributorTrailers(credits)...); err != nil {
			return Picture{}, err
		}
	}
	_ = unix.Unlinkat(dirFD, partial, 0)
	_ = pagesDir.Sync()
	return Picture{File: final, Size: end}, nil
}

// roomForPicture reports whether the notebook can take more bytes of pictures and stay well inside the project limits.
func (f *Folder) roomForPicture(dir string, more int64) bool {
	files, size, err := f.measure(dir)
	return err == nil && size+more <= f.limits.MaxBytes-min(pictureSpareBytes, f.limits.MaxBytes/10) && files < f.limits.MaxFiles-min(pictureSpareFiles, f.limits.MaxFiles/10)
}

// newPictureName finds the name for a new picture: the first of its name and its numbered names that no file in pages/
// has. A name counts as taken when some computers treat the two as one file, as for pages. When one of those names is
// already this very picture, same is true and that name is returned. pictures is how many pictures pages/ holds.
func newPictureName(pagesDir *os.File, file string, data []byte) (final string, same bool, pictures int, err error) {
	// The folder may have been read before through this handle, so it is read from the start again.
	if _, err := pagesDir.Seek(0, io.SeekStart); err != nil {
		return "", false, 0, ErrUnsupportedLayout
	}
	entries, err := pagesDir.ReadDir(-1)
	if err != nil {
		return "", false, 0, ErrUnsupportedLayout
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
		if ValidPictureName(entry.Name()) {
			pictures++
		}
	}
	final, same = ChoosePictureName(file, names, func(name string) bool {
		opened, size, err := openPicture(pagesDir, name)
		if err != nil {
			return false
		}
		_ = opened.Close()
		if size != int64(len(data)) {
			return false
		}
		there, err := readPicture(pagesDir, name)
		return err == nil && bytes.Equal(there, data)
	})
	return final, same, pictures, nil
}

// ChoosePictureName reuses an identical picture or picks the first free numbered name.
func ChoosePictureName(file string, names []string, identical func(string) bool) (string, bool) {
	taken := map[string][]string{}
	for _, name := range names {
		key := pageKey(name)
		taken[key] = append(taken[key], name)
	}
	var first string
	for candidate := range PictureNames(file, len(names)) {
		matches := taken[pageKey(candidate)]
		if len(matches) == 0 && first == "" {
			first = candidate
		}
		for _, name := range matches {
			if identical(name) {
				return name, true
			}
		}
	}
	return first, false
}

// pictureAlreadyAdded answers a last piece that is sent again because its answer was lost. The upload's picture is the
// one with its name or a numbered one, the same size, and the piece at its end.
func pictureAlreadyAdded(pagesDir *os.File, chunk PictureChunk) (Picture, bool) {
	if _, err := pagesDir.Seek(0, io.SeekStart); err != nil {
		return Picture{}, false
	}
	entries, err := pagesDir.ReadDir(-1)
	if err != nil {
		return Picture{}, false
	}
	end := chunk.Offset + int64(len(chunk.Data))
	names := map[string]bool{}
	for name := range PictureNames(chunk.File, len(entries)) {
		names[name] = true
	}
	for _, entry := range entries {
		if !names[entry.Name()] {
			continue
		}
		file, size, err := openPicture(pagesDir, entry.Name())
		if err != nil {
			continue
		}
		written := make([]byte, len(chunk.Data))
		_, err = file.ReadAt(written, chunk.Offset)
		_ = file.Close()
		if err == nil && size == end && bytes.Equal(written, chunk.Data) {
			return Picture{File: entry.Name(), Size: size}, true
		}
	}
	return Picture{}, false
}

// AbortPicture removes the hidden file of a picture whose adding stopped. One that is already gone is not an error.
func (f *Folder) AbortPicture(ctx context.Context, name, upload string) error {
	if !ValidSourceUploadID(upload) {
		return ErrBadInput
	}
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return err
	}
	pagesDir, err := openPagesDir(dir)
	if errors.Is(err, ErrPictureMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	defer pagesDir.Close()
	if err := unix.Unlinkat(int(pagesDir.Fd()), pictureUploadFile(pictureUploadPrefix, upload), 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return ErrUnsupportedLayout
	}
	return nil
}
