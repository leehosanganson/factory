package runtime

import (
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

func (claim remoteWorkerClaim) databasePages(ctx context.Context, alias string) (projectsfolder.PageList, map[string]string, map[string]string, error) {
	a := claim.Attempt
	request := struct {
		remoteWorkerAttemptRequest
		Notebook string `json:"notebook"`
		Cursor   string `json:"cursor,omitempty"`
	}{remoteWorkerAttemptRequest{a.Generation, a.OwnerToken, a.WorkerID, a.BootID}, alias, ""}
	var list projectsfolder.PageList
	contents := map[string]string{}
	checksums := map[string]string{}
	unique := func(names map[string]string, name string) bool {
		for seen := range names {
			if projectsfolder.SamePageFile(name, seen) {
				return false
			}
		}
		return true
	}
	for {
		var batch restapi.WorkerNotes
		status, err := claim.noteClient.do(ctx, http.MethodPost, remoteAttemptPath(a.JobID, "notes"), request, &batch)
		if err != nil {
			return list, nil, nil, err
		}
		if status != http.StatusOK || len(list.Pages)+len(batch.Pages) > projectsfolder.MaxNotebookPages || len(batch.Pictures) > projectsfolder.MaxNotebookPictures || request.Cursor != "" && len(batch.Pictures) > 0 {
			return list, nil, nil, errReadingCopy
		}
		for _, picture := range batch.Pictures {
			if !projectsfolder.ValidPictureName(picture.File) || !unique(checksums, picture.File) || picture.Size <= 0 || picture.Size > projectsfolder.MaxPictureBytes || len(picture.SHA256) != 64 {
				return list, nil, nil, errReadingCopy
			}
			checksums[picture.File] = picture.SHA256
			list.Pictures = append(list.Pictures, picture.Picture)
		}
		last := request.Cursor
		for _, page := range batch.Pages {
			if !projectsfolder.ValidPagePath(page.Path) || page.Path <= last || !unique(contents, page.Path) || page.Text == nil || len(page.Text) > projectsfolder.MaxPageBytes || !utf8.Valid(page.Text) {
				return list, nil, nil, errReadingCopy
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

func (claim remoteWorkerClaim) databasePicture(ctx context.Context, picture projectPicture) ([]byte, error) {
	a := claim.Attempt
	request := struct {
		remoteWorkerAttemptRequest
		Notebook string `json:"notebook"`
		File     string `json:"file"`
		Offset   int    `json:"offset"`
	}{remoteWorkerAttemptRequest{a.Generation, a.OwnerToken, a.WorkerID, a.BootID}, picture.alias, picture.File, 0}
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
