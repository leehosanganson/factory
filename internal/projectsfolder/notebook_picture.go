package projectsfolder

import (
	"bytes"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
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

// PicturePiece is a piece of a picture, with the size and hash of the whole file it was cut from. Pieces with the same
// hash belong to one picture.
type PicturePiece struct {
	Size int64
	Hash string
	Data []byte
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
