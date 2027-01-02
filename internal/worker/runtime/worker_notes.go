package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"unicode/utf8"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

var errReadingCopy = errors.New("invalid reading copy")

func hasNoteName[V any](names map[string]V, name string) bool {
	for seen := range names {
		if projectsfolder.SamePageFile(name, seen) {
			return true
		}
	}
	return false
}

func (claim remoteWorkerClaim) databasePages(ctx context.Context, alias string) (projectsfolder.PageList, map[string]string, map[string]string, error) {
	return claim.fetchPages(ctx, alias, nil, "", false)
}

// Only working copies have stable page IDs. A reading copy always names another notebook.
func (claim remoteWorkerClaim) fetchPages(ctx context.Context, alias string, ids map[string]string, previous string, before bool) (projectsfolder.PageList, map[string]string, map[string]string, error) {
	a := claim.Attempt
	request := struct {
		remoteWorkerAttemptRequest
		Notebook string `json:"notebook,omitempty"`
		Working  bool   `json:"working,omitempty"`
		Cursor   string `json:"cursor,omitempty"`
		Previous string `json:"previous,omitempty"`
		Before   bool   `json:"before,omitempty"`
	}{liveAttemptRequest(a), alias, ids != nil || previous != "", "", previous, before}
	seen := map[string]bool{}
	var list projectsfolder.PageList
	contents := map[string]string{}
	checksums := map[string]string{}
	for {
		var batch restapi.WorkerNotes
		status, err := claim.noteClient.do(ctx, http.MethodPost, remoteAttemptPath(a.JobID, "notes"), request, &batch)
		if err != nil {
			return list, nil, nil, err
		}
		if batch.Settled && previous != "" {
			return list, nil, nil, projectsfolder.ErrResultMissing
		}
		if status != http.StatusOK || len(list.Pages)+len(batch.Pages) > projectsfolder.MaxNotebookPages || len(batch.Pictures) > projectsfolder.MaxNotebookPictures || request.Cursor != "" && len(batch.Pictures) > 0 {
			return list, nil, nil, errReadingCopy
		}
		for _, picture := range batch.Pictures {
			if !projectsfolder.ValidPictureName(picture.File) || hasNoteName(checksums, picture.File) || picture.Size <= 0 || picture.Size > projectsfolder.MaxPictureBytes || len(picture.SHA256) != 64 {
				return list, nil, nil, errReadingCopy
			}
			checksums[picture.File] = picture.SHA256
			list.Pictures = append(list.Pictures, picture.Picture)
		}
		last := request.Cursor
		for _, page := range batch.Pages {
			if !projectsfolder.ValidPagePath(page.Path) || page.Path <= last || hasNoteName(contents, page.Path) || page.Text == nil || len(page.Text) > projectsfolder.MaxPageBytes || !utf8.Valid(page.Text) {
				return list, nil, nil, errReadingCopy
			}
			if ids != nil {
				if page.ID == "" || seen[page.ID] || page.Version < 1 || bytes.IndexByte(page.Text, 0) >= 0 {
					return list, nil, nil, errReadingCopy
				}
				seen[page.ID] = true
				ids[page.Path] = page.ID
			}
			last = page.Path
			contents[last] = string(page.Text)
			list.Pages = append(list.Pages, projectsfolder.DescribePage(last, contents[last], page.UpdatedAt))
		}
		if batch.Next == "" {
			return list, contents, checksums, nil
		}
		if len(batch.Pages) == 0 || batch.Next != last {
			return list, nil, nil, errReadingCopy
		}
		request.Cursor = last
	}
}

func (claim remoteWorkerClaim) databasePicture(ctx context.Context, picture projectPicture, previous string) ([]byte, error) {
	a := claim.Attempt
	request := struct {
		remoteWorkerAttemptRequest
		Notebook string `json:"notebook,omitempty"`
		Working  bool   `json:"working,omitempty"`
		File     string `json:"file"`
		Offset   int    `json:"offset"`
		Previous string `json:"previous,omitempty"`
	}{liveAttemptRequest(a), picture.alias, picture.alias == "", picture.File, 0, previous}
	data := make([]byte, 0, picture.Size)
	for len(data) < int(picture.Size) {
		var piece struct {
			Data []byte `json:"data"`
		}
		request.Offset = len(data)
		_, err := claim.noteClient.do(ctx, http.MethodPost, remoteAttemptPath(a.JobID, "note-file"), request, &piece)
		if err != nil {
			return nil, err
		}
		if len(piece.Data) != min(projectsfolder.MaxPictureReadBytes, int(picture.Size)-len(data)) {
			return nil, errReadingCopy
		}
		data = append(data, piece.Data...)
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != picture.checksum || !projectsfolder.PictureMatchesName(data, picture.File) {
		return nil, errReadingCopy
	}
	return data, nil
}
