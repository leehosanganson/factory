package restapi

import "bytes"

const (
	pngHead      = "\x89PNG\r\n\x1a\n"
	planPictures = "/v1/folder/notebooks/plan/pictures"
)

// testPicture is a file that starts as a PNG does, filled with mark.
func testPicture(size int, mark byte) []byte {
	return append([]byte(pngHead), bytes.Repeat([]byte{mark}, size-len(pngHead))...)
}
