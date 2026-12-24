package restapi

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"image"
	_ "image/jpeg" // reads the size of a JPEG picture
	_ "image/png"  // reads the size of a PNG picture
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// A Word file of a page holds its PNG and JPEG pictures, which every version of Word shows. Any other picture, and one
// past these limits, shows its words instead.
const (
	maxDocxPictures     = 40
	maxDocxPictureBytes = 20 << 20
	// The room for a picture on the page, and the size of a pixel, in the units of a Word drawing.
	docxPictureMaxWidth  = 5731510
	docxPictureMaxHeight = 8000000
	docxPixel            = 9525
)

const docxPictureNamespaces = ` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"`

// docxPicture is a picture the Word file holds. Its id numbers its part and its relationship.
type docxPicture struct {
	id            int
	part          string
	data          []byte
	width, height int
}

// pagePicture returns the file a picture's address names beside the page, such as Kitchen%20plan.png. A web address or
// a path names none.
func pagePicture(address string) (string, bool) {
	file, err := url.PathUnescape(address)
	return file, err == nil && projectsfolder.ValidPictureName(file)
}

// docxPictures numbers the pictures a Word file can show, in the order the page shows them.
func docxPictures(files []string, data map[string][]byte) map[string]docxPicture {
	pictures := map[string]docxPicture{}
	for _, file := range files {
		content, loaded := data[file]
		config, _, err := image.DecodeConfig(bytes.NewReader(content))
		if !loaded || err != nil || config.Width < 1 || config.Height < 1 {
			continue
		}
		id := len(pictures) + 1
		pictures[file] = docxPicture{id: id, part: fmt.Sprintf("media/picture%d%s", id, strings.ToLower(path.Ext(file))), data: content, width: config.Width, height: config.Height}
	}
	return pictures
}

// picture writes a picture in the text, no larger than the room there is, with its words for people who can't see it.
func (d *docxBuilder) picture(picture docxPicture, words string) {
	d.drawings++
	scale := min(1, float64(docxPictureMaxWidth/max(1, d.columns))/float64(picture.width*docxPixel), docxPictureMaxHeight/float64(picture.height*docxPixel))
	width, height := max(1, int(float64(picture.width*docxPixel)*scale)), max(1, int(float64(picture.height*docxPixel)*scale))
	var description bytes.Buffer
	_ = xml.EscapeText(&description, []byte(words))
	fmt.Fprintf(&d.body, `<w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0"><wp:extent cx="%d" cy="%d"/><wp:docPr id="%d" name="Picture %[3]d" descr="%s"/><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:pic><pic:nvPicPr><pic:cNvPr id="%[3]d" name="Picture %[3]d"/><pic:cNvPicPr/></pic:nvPicPr><pic:blipFill><a:blip r:embed="picture%[5]d"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill><pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%[1]d" cy="%[2]d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r>`,
		width, height, d.drawings, description.String(), picture.id)
}

// docxPictureData reads the pictures a Word file can hold, a few at a time and up to its limits. One that can't be read
// is left out.
func (h *Handler) docxPictureData(ctx context.Context, notebook string, files []string) map[string][]byte {
	ctx, cancel := context.WithTimeout(ctx, pictureReadTimeout)
	defer cancel()
	files = slices.DeleteFunc(slices.Clone(files), func(file string) bool {
		kind := projectsfolder.PictureContentType(file)
		return kind != "image/png" && kind != "image/jpeg"
	})
	loaded, size := map[string][]byte{}, 0
	for few := range slices.Chunk(files[:min(len(files), maxDocxPictures)], maxPictureReads) {
		read := make([][]byte, len(few))
		var reading sync.WaitGroup
		for i, file := range few {
			reading.Go(func() { read[i], _ = h.pictures.get(ctx, pictureKey{notebook: notebook, file: file}) })
		}
		reading.Wait()
		for i, data := range read {
			if len(data) == 0 {
				continue
			}
			if size += len(data); size > maxDocxPictureBytes {
				return loaded
			}
			loaded[few[i]] = data
		}
	}
	return loaded
}
