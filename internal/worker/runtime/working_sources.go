package runtime

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	"github.com/leehosanganson/factory/internal/webresearch"
)

// A Worker may not find more pages than the Controller keeps.
const _ = uint(projectsfolder.MaxWebSources - webresearch.MaxPagesLimit)

// workingSources puts copies of the ticket's documents and of the web pages found for it in dir, beside the notes the
// agent may change. Every document must be there. A page that cannot be read or kept is left out, as the person asked
// for a search and not for that page. The caller asks checkNotes afterwards, because a refusal can also mean that this
// attempt may no longer use the notes.
func (claim remoteWorkerClaim) workingSources(ctx context.Context, dir string) (web []string, err error) {
	if os.MkdirAll(dir, 0700) != nil {
		return nil, errWorkingDocument
	}
	for _, name := range claim.Job.Request.Sources {
		data, err := claim.document(ctx, name)
		if errors.Is(err, errWorkingStart) {
			return nil, err
		}
		if err == nil {
			data, err = projectsfolder.SourceCopy(name, data)
		}
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, projectsfolder.SourceCopyName(name)), data, 0600)
		}
		if err != nil {
			return nil, errWorkingDocument
		}
	}
	if !claim.Job.Request.WebResearch || claim.noteClient.research == nil {
		return nil, nil
	}
	pages, err := claim.noteClient.research(ctx, webresearch.RequestQuery(claim.Job.Request.Task))
	if err != nil {
		return nil, nil
	}
	for i, page := range pages {
		name, data := projectsfolder.WebSourceName(claim.Job.ID, i+1), webPageSource(page)
		// The page is kept with the notes first, so that what the agent cites is never only on this Worker.
		if claim.keepWebPage(ctx, i+1, data) == nil && os.WriteFile(filepath.Join(dir, name), data, 0600) == nil {
			web = append(web, name)
		}
	}
	return web, nil
}

// checkNotes asks the Controller whether this attempt may still use its notes.
func (claim remoteWorkerClaim) checkNotes(ctx context.Context) error {
	attempt := claim.Attempt
	status, err := claim.noteClient.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "notes"), struct {
		remoteWorkerAttemptRequest
		Working bool `json:"working"`
		Check   bool `json:"check"`
	}{liveAttemptRequest(attempt), true, true}, nil)
	if err == nil {
		return nil
	}
	if status != http.StatusNotFound {
		return errWorkingStart
	}
	// A person's stop is refused too. The regular heartbeat then ends ctx, and only after that can the run end as stopped.
	attempt.steps = nil
	for {
		stopped, err := claim.noteClient.heartbeat(ctx, attempt)
		if err == nil && !stopped {
			return errWorkingAccess
		}
		if err == nil {
			<-ctx.Done()
			return ctx.Err()
		}
		// Without an answer the reason is not known, and a wrong one would leave a stopped ticket unfinished.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (claim remoteWorkerClaim) document(ctx context.Context, name string) ([]byte, error) {
	request := struct {
		remoteWorkerAttemptRequest
		Working  bool   `json:"working"`
		Document bool   `json:"document"`
		File     string `json:"file"`
		Offset   int    `json:"offset"`
	}{liveAttemptRequest(claim.Attempt), true, true, name, 0}
	var data []byte
	for {
		var piece restapi.WorkerDocument
		request.Offset = len(data)
		if status, err := claim.noteClient.do(ctx, http.MethodPost, remoteAttemptPath(claim.Attempt.JobID, "note-file"), request, &piece); err != nil {
			if status != http.StatusNotFound {
				return nil, errWorkingStart
			}
			return nil, errWorkingDocument
		}
		left := piece.Size - int64(len(data))
		if piece.Size > projectsfolder.MaxSourceBytes || left < 0 || int64(len(piece.Data)) != min(projectsfolder.SourceReadBytes, left) {
			return nil, errWorkingDocument
		}
		if data = append(data, piece.Data...); int64(len(data)) < piece.Size {
			continue
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != piece.SHA256 {
			return nil, errWorkingDocument
		}
		return data, nil
	}
}

func (claim remoteWorkerClaim) keepWebPage(ctx context.Context, number int, data []byte) error {
	type page struct {
		Number int    `json:"number"`
		Data   []byte `json:"data"`
	}
	_, err := claim.noteClient.do(ctx, http.MethodPost, remoteAttemptPath(claim.Attempt.JobID, "note-result"), struct {
		remoteWorkerAttemptRequest
		WebPage page `json:"web_page"`
	}{liveAttemptRequest(claim.Attempt), page{number, data}}, nil)
	return err
}

func webPageSource(page webresearch.Page) []byte {
	title := strings.Join(strings.Fields(page.Title), " ")
	if title == "" {
		title = "Web page"
	}
	return []byte(fmt.Sprintf("# %s\n\nURL: %s\n\nRetrieved: %s\n\n%s\n", title, page.URL, page.Retrieved.UTC().Format(time.RFC3339), page.Text))
}
