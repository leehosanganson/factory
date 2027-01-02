package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// Intervals are variables so tests can shorten them.
var (
	// notebookSyncInterval is how often an idle Worker asks the Controller for notebook calls.
	// A new call waits up to one idle interval, so this keeps a create on an idle Worker inside
	// the 3 second target. The poll is a cheap in-memory request.
	notebookSyncInterval = 2 * time.Second
	// notebookHotInterval is the faster interval the Controller asks for after a browser call.
	notebookHotInterval = time.Second
	// notebookPieceInterval follows a piece of a picture, for notebookPieceTime: the browser sends the next piece as soon
	// as it has the answer, and a photo has many.
	notebookPieceInterval = 50 * time.Millisecond
	notebookPieceTime     = 2 * time.Second
)

const (
	// notebookCallMaxQueued is the oldest a delivered call may be. An older call is dropped
	// unrun, so a late request never changes a notebook.
	notebookCallMaxQueued = 15 * time.Second
	// notebookCallTimeout bounds one call's work in the folder.
	notebookCallTimeout = 10 * time.Second
	// notebookSearchTimeout is shorter, because calls run one at a time and a search is asked for while someone
	// types. A search that takes longer answers with what it has found. The list of links to a page has the same
	// limit, because it is asked for each time a page opens.
	notebookSearchTimeout = 2 * time.Second
)

var errNotebookKindUnknown = errors.New("that notebook action is not known")

// notebookSyncRequest is what the Worker sends to the Controller's notebook endpoint.
type notebookSyncRequest struct {
	WorkerID string           `json:"worker_id"`
	BootID   string           `json:"boot_id"`
	Results  []notebookResult `json:"results"`
}

// notebookResult answers one call. Code is a short machine word the Controller maps to a status;
// Message is plain words for the person.
type notebookResult struct {
	ID      string          `json:"id"`
	OK      bool            `json:"ok"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type notebookSyncResponse struct {
	Hot bool           `json:"hot"`
	Ops []notebookCall `json:"ops"`
}

// notebookCall is one call the Controller hands to the Worker.
type notebookCall struct {
	move     *projectsfolder.MoveReader
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Notebook string          `json:"notebook"`
	Args     json.RawMessage `json:"args"`
	QueuedMS int64           `json:"queued_ms"`
}

// runNotebookSync posts the Worker's answers and runs the calls the Controller hands back.
// It polls every few seconds, every second while the Controller is hot, and returns when ctx ends.
// Answers that did not reach the Controller are sent again on the next sync.
func runNotebookSync(ctx context.Context, config restserver.RemoteWorkerConfig, client *remoteWorkerClient) {
	var move projectsfolder.MoveReader
	var pending []notebookResult
	var pieceAt time.Time // when the last piece of a picture was here
	for {
		// One result goes per request, so a single refused result never holds back the others.
		var send []notebookResult
		if len(pending) > 0 {
			send = pending[:1]
		}
		response, err := client.notebookSync(ctx, notebookSyncRequest{WorkerID: client.workerID, BootID: client.bootID, Results: send})
		received := time.Now()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			var retryable remoteWorkerRetryableError
			if len(send) > 0 && !errors.As(err, &retryable) {
				log.Printf("notebook result %s was refused and dropped", send[0].ID)
				pending = pending[1:]
				continue
			}
			log.Printf("notebook sync not sent")
			if !sleepNotebook(ctx, notebookSyncInterval) {
				return
			}
			continue
		}
		if len(send) > 0 {
			pending = pending[1:]
		}
		for _, call := range response.Ops {
			call.move = &move
			pending = append(pending, runNotebookDelivery(ctx, config.ProjectsFolder, call, received))
			if call.Kind == "add_picture" || call.Kind == "move_read" || call.Kind == "move_list" {
				pieceAt = time.Now()
			}
		}
		if len(pending) > 0 {
			continue
		}
		wait := notebookSyncInterval
		if response.Hot {
			wait = notebookHotInterval
		}
		if time.Since(pieceAt) < notebookPieceTime {
			wait = min(wait, notebookPieceInterval)
		}
		if !sleepNotebook(ctx, wait) {
			return
		}
	}
}

func sleepNotebook(ctx context.Context, wait time.Duration) bool {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// notebookResultMaxBytes keeps one encoded result under the Controller's result data limit
// and its sync body limit. A page can grow past both once JSON escapes it, so a result that
// would be too large is replaced by a page_too_large answer.
const notebookResultMaxBytes = 900 << 10

// notebookResultOverheadBytes is room for a result's id, status and message around its data.
const notebookResultOverheadBytes = 4 << 10

// runNotebookDelivery runs one delivered call. The call is refused as timed out when it waited
// too long on the Controller or on this Worker, measured from when this Worker received it.
func runNotebookDelivery(ctx context.Context, root string, call notebookCall, received time.Time) notebookResult {
	result := notebookResult{ID: call.ID}
	if time.Duration(call.QueuedMS)*time.Millisecond > notebookCallMaxQueued || time.Since(received) > notebookCallMaxQueued {
		result.Code = "timeout"
		result.Message = notebookTimeoutMessage
		return result
	}
	callCtx, cancel := context.WithTimeout(ctx, notebookCallTimeout)
	defer cancel()
	data, err := runNotebookCall(callCtx, root, call)
	if err != nil {
		if (call.Kind == "move_list" || call.Kind == "move_read") && errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return notebookResult{ID: call.ID, Code: "timeout", Message: notebookTimeoutMessage}
		}
		result.Code, result.Message = notebookMessage(err)
		result.Data = notebookFailureData(err)
		return result
	}
	result.OK = true
	result.Data = data
	if encoded, err := json.Marshal(result); err != nil || len(encoded) > notebookResultMaxBytes {
		return notebookResult{ID: call.ID, Code: "page_too_large", Message: projectsfolder.ErrPageTooLarge.Error()}
	}
	return result
}

const notebookTimeoutMessage = "Factory couldn't reach your notebook folder in time. Try again."

// notebookPageDTO describes one page in the answers the Controller passes to the browser.
type notebookPageDTO struct {
	File      string    `json:"file"`
	Title     string    `json:"title"`
	Type      string    `json:"type"`
	Hash      string    `json:"hash"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updated_at"`
	// Links are the files of the notebook the page links to or shows. They are sent only when asked for.
	Links []string `json:"links,omitempty"`
}

func notebookPageFor(page projectsfolder.Page) notebookPageDTO {
	return notebookPageDTO{File: strings.TrimPrefix(page.Path, "pages/"), Title: page.Title, Type: page.Type, Hash: page.Hash, Size: page.Size, UpdatedAt: page.UpdatedAt}
}

// runNotebookCall runs one notebook operation against the projects folder and returns its data.
// Saves are made as You, since the person asked for them.
func runNotebookCall(ctx context.Context, root string, call notebookCall) (json.RawMessage, error) {
	folder, err := openProjectsFolder(root)
	if err != nil {
		return nil, err
	}
	// Older servers forward history unchanged. Send private IDs only on explicit request.
	var names struct {
		Credits        string
		IncludeCredits string `json:"include_credits"`
	}
	_ = json.Unmarshal(call.Args, &names)
	switch call.Kind {
	case "move_list", "move_read":
		var q projectsfolder.MoveRequest
		if call.move == nil || json.Unmarshal(call.Args, &q) != nil {
			return nil, projectsfolder.ErrBadInput
		}
		var result any
		if call.Kind == "move_list" {
			result, err = call.move.List(ctx, folder, call.Notebook, q)
		} else {
			result, err = call.move.Read(ctx, folder, call.Notebook, q)
		}
		if err != nil {
			if errors.Is(err, projectsfolder.ErrTooLarge) {
				return nil, projectsfolder.ErrNotebookTooLarge
			}
			return nil, err
		}
		return json.Marshal(result)
	case "create", "create_named":
		var args struct {
			Title    string `json:"title"`
			Template string `json:"template"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		name := call.Notebook
		if call.Kind == "create" {
			name, err = folder.NewNotebook(ctx, args.Title, args.Template)
		} else {
			err = folder.NewNotebookNamed(ctx, name, args.Title, args.Template)
		}
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"name": name, "title": strings.TrimSpace(args.Title)})
	case "search_pages":
		var args struct {
			Q string `json:"q"`
			// Notebooks are the only ones to search. An older Controller sends none, which searches them all.
			Notebooks []string `json:"notebooks"`
		}
		if json.Unmarshal(call.Args, &args) != nil {
			return nil, projectsfolder.ErrBadInput
		}
		searchCtx, cancel := context.WithTimeout(ctx, notebookSearchTimeout)
		defer cancel()
		answer, err := folder.SearchPages(searchCtx, args.Q, args.Notebooks)
		if err != nil {
			return nil, err
		}
		return json.Marshal(answer)
	case "page_links":
		var args struct{ Path string }
		if json.Unmarshal(call.Args, &args) != nil {
			return nil, projectsfolder.ErrBadInput
		}
		linksCtx, cancel := context.WithTimeout(ctx, notebookSearchTimeout)
		defer cancel()
		links, err := folder.PageLinks(linksCtx, call.Notebook, args.Path)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"links": links})
	case "list_pages":
		var args struct {
			// Links also asks which files each page links to. An older Controller does not send it.
			Links string `json:"links"`
			File  string `json:"file"`
		}
		if json.Unmarshal(call.Args, &args) != nil {
			return nil, projectsfolder.ErrBadInput
		}
		var list projectsfolder.PageList
		var links map[string][]string
		// Only the Controller asks for asset numbers. Never pass unfiltered IDs to a browser.
		var assets map[string][]int64
		if id, ok := strings.CutPrefix(args.Links, "A-"); ok {
			target, parseErr := strconv.ParseInt(id, 10, 64)
			if parseErr != nil || target <= 0 {
				return nil, projectsfolder.ErrBadInput
			}
			list, err = folder.IncomingPages(ctx, call.Notebook, args.File, restjobs.LinksToAsset(target))
			assets = make(map[string][]int64)
			for _, page := range list.Pages {
				assets[notebookPageFor(page).File] = []int64{target}
			}
		} else if args.Links == "assets" {
			var contents map[string]string
			list, contents, err = folder.PagesWithText(ctx, call.Notebook)
			if err != nil {
				return nil, err
			}
			links, err = list.FileLinks(ctx, contents)
			if err != nil {
				return nil, err
			}
			assets, err = restjobs.PageAssetLinks(ctx, &list, contents)
		} else if args.Links == "true" {
			list, links, err = folder.PagesWithLinks(ctx, call.Notebook)
		} else {
			list, err = folder.ListPages(ctx, call.Notebook)
		}
		if err != nil {
			return nil, err
		}
		dtos := make([]notebookPageDTO, 0, len(list.Pages))
		for _, page := range list.Pages {
			dto := notebookPageFor(page)
			dto.Links = links[page.Path]
			dtos = append(dtos, dto)
		}
		answer := map[string]any{"pages": dtos, "pictures": list.Pictures, "truncated": list.Truncated, "skipped": list.Skipped}
		if assets != nil {
			answer["asset_links"] = assets
		}
		return json.Marshal(answer)
	case "add_picture":
		var args struct {
			Upload string `json:"upload"`
			File   string `json:"file"`
			Offset int64  `json:"offset"`
			Data   []byte `json:"data"`
			Done   bool   `json:"done"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		picture, err := folder.AddPicture(ctx, call.Notebook, projectsfolder.PictureChunk{Upload: args.Upload, File: args.File, Offset: args.Offset, Data: args.Data, Done: args.Done}, names.Credits)
		if err != nil {
			return nil, err
		}
		return json.Marshal(picture)
	case "abort_picture":
		var args struct {
			Upload string `json:"upload"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		if err := folder.AbortPicture(ctx, call.Notebook, args.Upload); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]bool{"aborted": true})
	case "read_picture":
		var args struct {
			File    string `json:"file"`
			Offset  int64  `json:"offset"`
			Limit   int    `json:"limit"`
			ShortID string `json:"short_id"`
			Before  bool   `json:"before"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		var piece projectsfolder.PicturePiece
		var err error
		if args.ShortID == "" {
			piece, err = folder.ReadPicture(ctx, call.Notebook, args.File, args.Offset, args.Limit)
		} else {
			piece, err = folder.ReadResultPicture(ctx, call.Notebook, args.ShortID, args.File, args.Before, args.Offset, args.Limit)
		}
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"size": piece.Size, "hash": piece.Hash, "data": piece.Data})
	case "list_sources":
		list, err := folder.ListSources(ctx, call.Notebook)
		if err != nil {
			return nil, err
		}
		// uploads tells the browser this Worker takes files added from the dashboard.
		return json.Marshal(map[string]any{"sources": list.Sources, "truncated": list.Truncated, "skipped": list.Skipped, "uploads": true})
	case "add_source":
		var args struct {
			Upload string `json:"upload"`
			File   string `json:"file"`
			Offset int64  `json:"offset"`
			Data   []byte `json:"data"`
			Done   bool   `json:"done"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		source, err := folder.AddSource(ctx, call.Notebook, projectsfolder.SourceChunk{Upload: args.Upload, File: args.File, Offset: args.Offset, Data: args.Data, Done: args.Done})
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"file": source.File, "size": source.Size, "done": args.Done})
	case "abort_source":
		var args struct {
			Upload string `json:"upload"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		if err := folder.AbortSource(ctx, call.Notebook, args.Upload); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]bool{"aborted": true})
	case "read_page":
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		page, content, err := folder.ReadPage(ctx, call.Notebook, args.Path)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"page": notebookPageFor(page), "content": content})
	case "export_pages":
		pages, err := folder.ExportPages(ctx, call.Notebook)
		if err != nil {
			return nil, err
		}
		files := make([]map[string]string, 0, len(pages))
		for _, page := range pages {
			files = append(files, map[string]string{"file": page.File, "content": page.Content})
		}
		data, err := json.Marshal(map[string]any{"pages": files})
		if err != nil {
			return nil, err
		}
		// The result also carries its id and status, so the page text must leave room for them.
		if len(data) > notebookResultMaxBytes-notebookResultOverheadBytes {
			return nil, projectsfolder.ErrNotebookTooLarge
		}
		return data, nil
	case "save_page":
		var args struct {
			Path     string `json:"path"`
			Content  string `json:"content"`
			BaseHash string `json:"base_hash"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		page, err := folder.SavePage(ctx, call.Notebook, args.Path, args.Content, args.BaseHash, projectsfolder.ActorYou, "", names.Credits)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"page": notebookPageFor(page)})
	case "history":
		var args struct {
			Latest string `json:"latest"`
			Path   string `json:"path"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		read := folder.PageHistory
		if args.Latest == "yes" {
			read = folder.LatestPageVersion
		}
		list, err := read(ctx, call.Notebook, args.Path)
		if err != nil {
			return nil, err
		}
		if names.IncludeCredits != "yes" {
			for i := range list.Versions {
				list.Versions[i].Credits = ""
			}
		}
		return json.Marshal(map[string]any{"versions": list.Versions, "truncated": list.Truncated})
	case "read_version":
		var args struct {
			Path    string `json:"path"`
			Version string `json:"version"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		version, content, err := folder.ReadVersion(ctx, call.Notebook, args.Path, args.Version)
		if err != nil {
			return nil, err
		}
		if names.IncludeCredits != "yes" {
			version.Credits = ""
		}
		return json.Marshal(map[string]any{"version": version, "content": content})
	case "restore_page":
		var args struct {
			Path     string `json:"path"`
			Version  string `json:"version"`
			BaseHash string `json:"base_hash"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		page, err := folder.RestoreVersion(ctx, call.Notebook, args.Path, args.Version, args.BaseHash, names.Credits)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"page": notebookPageFor(page)})
	case "review":
		var args struct {
			ShortID string `json:"short_id"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		review, err := folder.ReviewResult(ctx, call.Notebook, args.ShortID)
		if err != nil {
			return nil, err
		}
		return json.Marshal(review)
	case "result_page":
		var args struct {
			ShortID string `json:"short_id"`
			Path    string `json:"path"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		page, err := folder.ResultPage(ctx, call.Notebook, args.ShortID, args.Path)
		if err != nil {
			return nil, err
		}
		return json.Marshal(page)
	case "working":
		shortIDs, err := folder.WaitingResults(ctx, call.Notebook)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string][]string{"short_ids": shortIDs})
	case "reminders":
		reminders, err := folder.PageReminders(ctx, call.Notebook)
		if err != nil {
			return nil, err
		}
		return json.Marshal(reminders)
	case "combine_check":
		var args struct {
			ShortID string `json:"short_id"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		if err := folder.CheckCombine(ctx, call.Notebook, args.ShortID); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]bool{"ok": true})
	case "choose":
		var args struct {
			ShortID    string `json:"short_id"`
			Choice     string `json:"choice"`
			Request    string `json:"request"`
			Supersedes string `json:"supersedes"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		if err := folder.ChooseResult(ctx, call.Notebook, args.ShortID, args.Choice, args.Request, args.Supersedes, names.Credits); err != nil {
			return nil, err
		}
		if args.Choice == projectsfolder.ChooseMine {
			return json.Marshal(settledAnswer{Done: true})
		}
		return json.Marshal(keptAnswer(ctx, folder, call.Notebook, args.ShortID))
	case "keep", "keep_supported", "keep_reviewed", "discard", "restore_before":
		var args struct {
			ShortID       string   `json:"short_id"`
			Request       string   `json:"request"`
			Supersedes    string   `json:"supersedes"`
			ExpectedPaths []string `json:"expected_paths"`
		}
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, projectsfolder.ErrBadInput
		}
		switch call.Kind {
		case "keep":
			err = folder.KeepCombinedResult(ctx, call.Notebook, args.ShortID, args.Request, args.Supersedes, names.Credits)
		case "keep_reviewed":
			err = folder.KeepReviewedPages(ctx, call.Notebook, args.ShortID, args.Request, args.Supersedes, args.ExpectedPaths, names.Credits)
		case "keep_supported":
			err = folder.KeepSupportedPages(ctx, call.Notebook, args.ShortID, args.Request, args.Supersedes, names.Credits)
		case "discard":
			err = folder.DiscardResult(ctx, call.Notebook, args.ShortID)
		default:
			err = folder.RestoreBeforeResult(ctx, call.Notebook, args.ShortID, names.Credits)
		}
		if errors.Is(err, projectsfolder.ErrResultKept) && call.Kind != "discard" {
			return nil, &keptBeforeError{keptAnswer(ctx, folder, call.Notebook, args.ShortID).Changed}
		}
		if err != nil {
			return nil, err
		}
		answer := settledAnswer{Done: true}
		if call.Kind != "discard" {
			answer = keptAnswer(ctx, folder, call.Notebook, args.ShortID)
		}
		if call.Kind == "restore_before" { // The files have their earlier names again, and the added pages are gone.
			answer.Changed = nil
			answer.Added, answer.Removed = answer.Removed, answer.Added
			for i, file := range answer.Renamed {
				answer.Renamed[i] = projectsfolder.Rename{From: file.To, To: file.From}
			}
		}
		return json.Marshal(answer)
	}
	return nil, errNotebookKindUnknown
}

// settledAnswer answers a call that settled a result. The API moves the asset IDs of the renamed files, takes those of
// the removed pages from their names, and puts the changed pages on the ticket of the run.
type settledAnswer struct {
	Done    bool                    `json:"done"`
	Renamed []projectsfolder.Rename `json:"renamed,omitempty"`
	Changed []string                `json:"changed,omitzero"`
	Added   []string                `json:"added,omitempty"`
	Removed []string                `json:"removed,omitempty"`
}

// keptAnswer is best effort: the pages are settled already, so a failure must not refuse the call.
func keptAnswer(ctx context.Context, folder *projectsfolder.Folder, notebook, shortID string) settledAnswer {
	kept, err := folder.KeptFiles(ctx, notebook, shortID)
	if err != nil {
		log.Printf("notebook: the files of a kept result are not known: %v", err)
	}
	if err == nil && kept.Changed == nil {
		kept.Changed = []string{}
	}
	return settledAnswer{Done: true, Renamed: kept.Renamed, Changed: kept.Changed, Added: kept.Added, Removed: kept.Removed}
}

// keptBeforeError refuses to keep a result again and names the pages it changed, because the first answer may be lost.
type keptBeforeError struct{ changed []string }

func (e *keptBeforeError) Error() string { return projectsfolder.ErrResultKept.Error() }
func (e *keptBeforeError) Unwrap() error { return projectsfolder.ErrResultKept }

// notebookFailureData carries the details a refusal needs to show: the clashing pages and the
// commits a later combine step uses, the pages that changed since a Keep, or the pages that an
// earlier Keep changed. It is nil for other failures.
func notebookFailureData(err error) json.RawMessage {
	var clash *projectsfolder.ClashError
	var changed *projectsfolder.ChangedSinceKeepError
	var kept *keptBeforeError
	var data []byte
	var encodeErr error
	switch {
	case errors.As(err, &kept):
		data, encodeErr = json.Marshal(map[string][]string{"changed": kept.changed})
	case errors.As(err, &clash):
		data, encodeErr = json.Marshal(clash)
	case errors.As(err, &changed):
		data, encodeErr = json.Marshal(changed)
	default:
		return nil
	}
	if encodeErr != nil {
		return nil
	}
	return data
}

// notebookMessage maps an error to a short failure code and the plain words shown to the person.
// Messages avoid developer terms such as repository, branch, commit and version control.
func notebookMessage(err error) (string, string) {
	switch {
	case errors.Is(err, projectsfolder.ErrBadPageName):
		return "invalid", projectsfolder.ErrBadPageName.Error()
	case errors.Is(err, projectsfolder.ErrBadTitle):
		return "invalid", projectsfolder.ErrBadTitle.Error()
	case errors.Is(err, projectsfolder.ErrUnknownTemplate):
		return "invalid", projectsfolder.ErrUnknownTemplate.Error()
	case errors.Is(err, errNotebookKindUnknown):
		return "invalid", errNotebookKindUnknown.Error()
	case errors.Is(err, projectsfolder.ErrBadInput):
		return "invalid", "That request is not valid."
	case errors.Is(err, projectsfolder.ErrBadName):
		return "invalid", "This name cannot be used. Use lowercase letters, numbers and dashes."
	case errors.Is(err, projectsfolder.ErrNotNotebook):
		return "not_notebook", "This folder is not a notebook."
	case errors.Is(err, projectsfolder.ErrPageChanged):
		return "page_changed", projectsfolder.ErrPageChanged.Error()
	case errors.Is(err, projectsfolder.ErrPageExists):
		return "page_exists", projectsfolder.ErrPageExists.Error()
	case errors.Is(err, projectsfolder.ErrPageNotFound):
		return "not_found", projectsfolder.ErrPageNotFound.Error()
	case errors.Is(err, projectsfolder.ErrVersionNotFound):
		return "not_found", projectsfolder.ErrVersionNotFound.Error()
	case errors.Is(err, projectsfolder.ErrBadPictureName):
		return "invalid", projectsfolder.ErrBadPictureName.Error()
	case errors.Is(err, projectsfolder.ErrPictureKind):
		return "invalid", projectsfolder.ErrPictureKind.Error()
	case errors.Is(err, projectsfolder.ErrPictureTooLarge):
		return "picture_too_large", projectsfolder.ErrPictureTooLarge.Error()
	case errors.Is(err, projectsfolder.ErrPictureMissing):
		return "not_found", projectsfolder.ErrPictureMissing.Error()
	case errors.Is(err, projectsfolder.ErrPictureUnsupported):
		return "unsupported", projectsfolder.ErrPictureUnsupported.Error()
	case errors.Is(err, projectsfolder.ErrPicturesFull):
		return "notebook_full", projectsfolder.ErrPicturesFull.Error()
	case errors.Is(err, projectsfolder.ErrPicturesNoRoom):
		return "notebook_full", projectsfolder.ErrPicturesNoRoom.Error()
	case errors.Is(err, projectsfolder.ErrPictureUploadsBusy):
		return "uploads_busy", projectsfolder.ErrPictureUploadsBusy.Error()
	case errors.Is(err, projectsfolder.ErrPageTooLarge):
		return "page_too_large", projectsfolder.ErrPageTooLarge.Error()
	case errors.Is(err, projectsfolder.ErrPageUnsupported):
		return "unsupported", projectsfolder.ErrPageUnsupported.Error()
	case errors.Is(err, projectsfolder.ErrNotebookTooLarge):
		return "notebook_too_large", projectsfolder.ErrNotebookTooLarge.Error()
	case errors.Is(err, projectsfolder.ErrNotebookFull):
		return "notebook_full", projectsfolder.ErrNotebookFull.Error()
	case errors.Is(err, projectsfolder.ErrResultKept):
		return "result_kept", projectsfolder.ErrResultKept.Error()
	case errors.Is(err, projectsfolder.ErrResultSuperseded):
		return "result_superseded", projectsfolder.ErrResultSuperseded.Error()
	case errors.Is(err, projectsfolder.ErrResultReleased):
		return "result_released", projectsfolder.ErrResultReleased.Error()
	case errors.Is(err, projectsfolder.ErrResultHandled):
		return "result_handled", projectsfolder.ErrResultHandled.Error()
	case errors.Is(err, projectsfolder.ErrKeepBothTooLong):
		return "keep_both_too_long", err.Error()
	case errors.Is(err, projectsfolder.ErrSettledElsewhere):
		return "result_settled_elsewhere", projectsfolder.ErrSettledElsewhere.Error()
	case errors.Is(err, projectsfolder.ErrNoClash):
		return "no_clash", projectsfolder.ErrNoClash.Error()
	case errors.Is(err, projectsfolder.ErrResultNotKept):
		return "result_not_kept", projectsfolder.ErrResultNotKept.Error()
	case errors.Is(err, projectsfolder.ErrResultMissing):
		return "not_found", projectsfolder.ErrResultMissing.Error()
	case errors.Is(err, projectsfolder.ErrResultRestored):
		return "result_restored", projectsfolder.ErrResultRestored.Error()
	case errors.Is(err, projectsfolder.ErrKeepPathsChanged):
		return "result_paths_changed", projectsfolder.ErrKeepPathsChanged.Error()
	case errors.Is(err, projectsfolder.ErrResultUnsupported):
		return "result_unsupported", projectsfolder.ErrResultUnsupported.Error()
	case errors.Is(err, projectsfolder.ErrChangesClash):
		return "changes_clash", projectsfolder.ErrChangesClash.Error()
	case errors.Is(err, projectsfolder.ErrPagesChangedSince):
		return "pages_changed", projectsfolder.ErrPagesChangedSince.Error()
	case errors.Is(err, projectsfolder.ErrSourceWordLocked), errors.Is(err, projectsfolder.ErrSourceWordUnreadable), errors.Is(err, projectsfolder.ErrSourceWordTooLarge):
		return "unsupported", err.Error()
	case errors.Is(err, projectsfolder.ErrSourceUnsupported):
		return "unsupported", projectsfolder.ErrSourceUnsupported.Error()
	case errors.Is(err, projectsfolder.ErrSourceKindMismatch):
		return "unsupported", projectsfolder.ErrSourceKindMismatch.Error()
	case errors.Is(err, projectsfolder.ErrBadSourceName):
		return "invalid", projectsfolder.ErrBadSourceName.Error()
	case errors.Is(err, projectsfolder.ErrSourceExists):
		return "source_exists", err.Error()
	case errors.Is(err, projectsfolder.ErrSourceUploadTooLarge):
		return "source_too_large", projectsfolder.ErrSourceUploadTooLarge.Error()
	case errors.Is(err, projectsfolder.ErrSourceUploadLost):
		return "upload_lost", projectsfolder.ErrSourceUploadLost.Error()
	case errors.Is(err, projectsfolder.ErrSourceUploadsBusy):
		return "uploads_busy", projectsfolder.ErrSourceUploadsBusy.Error()
	case errors.Is(err, projectsfolder.ErrNotFound):
		return "not_found", "This notebook was not found."
	case errors.Is(err, projectsfolder.ErrDirty):
		return "failed", "This notebook has changes that are not saved yet. Save or discard them, then try again."
	case errors.Is(err, projectsfolder.ErrTooLarge):
		return "unsupported", "This notebook is larger than 200 MB or 5000 files, so Factory cannot open it."
	case errors.Is(err, projectsfolder.ErrSecretsTracked):
		return "unsupported", "This notebook holds secret-looking files, so Factory will not open it until they are removed."
	case errors.Is(err, projectsfolder.ErrUnsafeGitConfig):
		return "unsupported", "This notebook has settings that could run other programs, so Factory will not open it."
	case errors.Is(err, projectsfolder.ErrRootInvalid):
		return "failed", "Factory cannot reach its notebooks now. Ask an admin to check that Factory's helper is running."
	}
	return "failed", "Factory couldn't finish this. Try again."
}

// notebookSync posts one notebook sync and returns the Controller's answer.
func (c *remoteWorkerClient) notebookSync(ctx context.Context, request notebookSyncRequest) (notebookSyncResponse, error) {
	var response notebookSyncResponse
	status, err := c.do(ctx, http.MethodPost, "/v1/worker/notebook/sync", request, &response)
	if err != nil {
		return notebookSyncResponse{}, err
	}
	if status != http.StatusOK {
		return notebookSyncResponse{}, errors.New("notebook sync was refused")
	}
	return response, nil
}
