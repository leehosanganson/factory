package restapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const (
	moveUpdate      = "Update Factory's helper to move these notes."
	moveStorage     = "Factory has no place for pictures and files yet."
	moveFileError   = "Factory could not store and check the files. Check file storage and try again."
	moveUndoRefused = "Factory cannot undo this move. Keep using the notes in the database."
	moveLate        = "The notes moved. Check the folder for later changes before you put it away."
	moveStopped     = "Factory could not finish moving these notes. Try again."
)

type transferStatus struct {
	State      string   `json:"state"`
	Message    string   `json:"message,omitempty"`
	Reviews    []string `json:"reviews,omitempty"`
	Changed    []string `json:"changed,omitempty"`
	Unreadable []string `json:"unreadable,omitempty"`
	// Older versions that stayed in the folder; move-check names them.
	Skipped int `json:"skipped,omitempty"`
}

func (n *notebookRegistry) setTransfer(name string, status transferStatus) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.transfers == nil {
		n.transfers = map[string]transferStatus{}
	}
	n.transfers[name] = status
}

func (h *Handler) notebookTransfer(w http.ResponseWriter, r *http.Request, name string, undo bool) {
	if !projectsfolder.ValidName(name) || r.URL.RawQuery != "" || r.URL.ForceQuery || h.folders == nil {
		writeNotFound(w)
		return
	}
	// The status first: a move that ends in between then shows its new home.
	n := h.notebooks
	n.mu.Lock()
	status, known := n.transfers[name]
	n.mu.Unlock()
	var homes []restjobs.NotebookHome
	var err error
	if h.notes != nil {
		homes, err = readHomes(r.Context(), h.notes, name)
	}
	if err != nil {
		writePageAnswer(w, nil, locationFailure(r.Context(), err))
		return
	}
	projects, _ := h.folders.known(nil)
	i := slices.IndexFunc(projects, func(p FolderProject) bool {
		return p.Name == name && (p.Kind == projectsfolder.NotebookKind || p.State != "ready")
	})
	if len(homes) == 0 && i < 0 && !known {
		writeNotFound(w)
		return
	}
	database := len(homes) > 0 && !homes[0].Copying
	if r.Method == http.MethodGet {
		if status.State != "checking" && status.State != "undoing" && status.State != "copying" {
			status.State = "folder"
			if database {
				status.State = "database"
			} else if len(homes) > 0 {
				status.State = "copying"
			}
		}
		writeJSON(w, 200, status)
		return
	}
	if h.notes == nil {
		writeError(w, 409, "not_available", "Moving notes requires PostgreSQL.")
		return
	}
	if !n.move.TryLock() {
		errNotebookMoving.respond(w)
		return
	}
	// A move that just ended may have changed the home since the first look.
	if homes, err = readHomes(r.Context(), h.notes, name); err != nil {
		n.move.Unlock()
		writePageAnswer(w, nil, locationFailure(r.Context(), err))
		return
	}
	database = len(homes) > 0 && !homes[0].Copying
	if database != undo || len(homes) > 0 && !database {
		n.move.Unlock()
		writeError(w, 409, "not_available", notebookNotAvailableMessage)
		return
	}
	title := name
	if i >= 0 && projectsfolder.ValidNotebookTitle(projects[i].Title) {
		title = projects[i].Title
	}
	status = transferStatus{State: "checking"}
	if undo {
		status.State = "undoing"
	}
	n.setTransfer(name, status)
	go func() {
		defer n.move.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		result := h.transfer(ctx, name, title, undo)
		n.setTransfer(name, result)
	}()
	writeJSON(w, 202, status)
}

func transferError(err error) string {
	switch err.Error() {
	case projectsfolder.MoveUnfinished, "An agent is working in this notebook. Move it when the agent is done.", "Review the waiting changes first.":
		return err.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return moveSlow
	}
	return moveStopped
}

func moveBlock(list projectsfolder.MoveList) string {
	if len(list.Waiting) > 0 {
		return "Review the waiting changes first."
	}
	if len(list.Blockers) > 0 {
		return list.Blockers[0]
	}
	if !sha256HexPattern.MatchString(list.Fingerprint) {
		return moveUpdate
	}
	if len(list.Unreadable) > 0 || len(list.Changed) > 0 || !projectsfolder.ValidVersionID(list.Head) {
		return moveFailed
	}
	return ""
}

func (owner moveHolder) proof(list projectsfolder.MoveList) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(owner.worker+"\x00"+list.Fingerprint)))
}

func (h *Handler) transfer(ctx context.Context, name, title string, undo bool) (status transferStatus) {
	status.State = "folder"
	if undo {
		status.State = "database"
	}
	fail := func(reason string) transferStatus {
		if reason == "not_found" {
			reason = moveFailed
		}
		status.Message = reason
		return status
	}
	f := h.folders
	f.mu.Lock()
	owner, reason := f.moveHolderLocked(name)
	f.transfer = &moveWatch{name: name, owner: owner}
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.transfer = nil; f.mu.Unlock() }()
	if reason != "" {
		return fail(reason)
	}
	if h.config.FileStore == nil && !undo {
		return fail(moveStorage)
	}
	first, reason := owner.list(ctx, h, name, projectsfolder.MoveRequest{})
	if reason != "" {
		return fail(reason)
	}
	if reason = moveBlock(first); reason != "" {
		status.Changed, status.Unreadable = first.Changed, first.Unreadable
		status.Reviews = moveReviewLinks(ctx, h.manager, name, first.Waiting)
		return fail(reason)
	}
	if undo {
		origin, allowed, err := h.notes.ImportOrigin(ctx, name)
		if err != nil || !allowed || origin != first.Head+":"+owner.proof(first) {
			return fail(moveUndoRefused)
		}
		if reason := h.pendingUpload(name); reason != "" {
			return fail(reason)
		}
		h.live.delegations.createMu.Lock()
		f.reports.Lock()
		f.mu.Lock()
		reason = f.checkHolderLocked(name, owner)
		f.mu.Unlock()
		var keys []string
		if reason == "" {
			keys, err = h.notes.UndoNotebookImport(ctx, name)
		}
		f.reports.Unlock()
		h.live.delegations.createMu.Unlock()
		if reason != "" {
			return fail(reason)
		}
		if errors.Is(err, restjobs.ErrNotebookImport) {
			return fail(moveUndoRefused)
		}
		if err != nil {
			// A lost COMMIT reply may hide an undo that took place, also one that
			// the database still has to finish: the cleanup looks again later.
			h.retryTransfers()
			readCtx, cancel := context.WithTimeout(context.Background(), notebookWaitTimeout)
			defer cancel()
			origin, _, readErr := h.notes.ImportOrigin(readCtx, name)
			if readErr == nil && origin != "" {
				return fail(transferError(err))
			}
			if readErr != nil {
				return transferStatus{State: "unknown", Message: moveStopped}
			}
			h.retirePages(name, true)
			return transferStatus{State: "folder"}
		}
		h.retirePages(name, true)
		if !h.cleanTransfer(ctx, name, keys) {
			h.retryTransfers()
		}
		return transferStatus{State: "folder"}
	}
	for _, page := range h.live.openPages(name) {
		if _, err := h.checkpointLive(ctx, page, false); err != nil {
			return fail(moveStopped)
		}
	}
	if reason := h.pendingUpload(name); reason != "" {
		return fail(reason)
	}
	h.live.delegations.createMu.Lock()
	err := h.notes.BeginNotebookImport(ctx, name, title, first)
	h.live.delegations.createMu.Unlock()
	if err != nil {
		if !errors.Is(err, restjobs.ErrNotebookExists) {
			h.retryTransfers()
		}
		return fail(transferError(err))
	}
	n := h.notebooks
	n.setTransfer(name, transferStatus{State: "copying"})
	// Only a fresh list after admission is a barrier for earlier Worker writes.
	copyTo := &notebookCopy{keys: map[int]string{}}
	var report moveCheck
	reason = report.read(ctx, h, owner, name, copyTo)
	if reason == "" && len(report.Blockers) > 0 {
		reason = report.Blockers[0]
	}
	if reason != "" {
		status.Changed, status.Unreadable = report.Changed, report.Unreadable
		status.Reviews = moveReviewLinks(ctx, h.manager, name, report.Waiting)
		h.abortTransfer(name)
		return fail(reason)
	}
	list := copyTo.list
	proof := owner.proof(list)
	list.Fingerprint = proof
	// Serialize new reports with the switch, not folder lookups or the Worker queue.
	f.reports.Lock()
	f.mu.Lock()
	reason = f.checkHolderLocked(name, owner)
	f.mu.Unlock()
	if reason == "" {
		err = h.notes.SwitchNotebookImport(ctx, name, list, copyTo.keys)
	}
	f.reports.Unlock()
	if reason != "" {
		h.abortTransfer(name)
		return fail(reason)
	}
	if err != nil {
		// A lost COMMIT reply is not evidence of rollback. Abort only a Worker home.
		readCtx, cancel := context.WithTimeout(context.Background(), notebookWaitTimeout)
		defer cancel()
		origin, _, readErr := h.notes.ImportOrigin(readCtx, name)
		if readErr != nil {
			h.retryTransfers()
			return transferStatus{State: "unknown", Message: moveStopped}
		}
		if origin != list.Head+":"+proof {
			h.abortTransfer(name)
			return fail(transferError(err))
		}
	}
	h.retirePages(name, false)
	status.State = "database"
	status.Skipped = len(report.Skipped) + report.SkippedOmitted
	last, reason := owner.list(ctx, h, name, projectsfolder.MoveRequest{})
	if reason != "" || moveBlock(last) != "" || last.Head != list.Head || owner.proof(last) != proof {
		status.Message = moveLate
	}
	return status
}

func (h *Handler) pendingUpload(name string) string {
	h.noteUploads.mu.Lock()
	defer h.noteUploads.mu.Unlock()
	for id := range h.noteUploads.active {
		if id.notebook == name {
			return projectsfolder.MoveUnfinished
		}
	}
	return ""
}

func (h *Handler) retirePages(name string, undo bool) {
	for _, page := range h.live.openPages(name) {
		if strings.HasPrefix(page.page, liveNotePrefix) == undo {
			h.live.forget(page)
		}
	}
	h.threadEvents.notesChanged(name)
}

type notebookCopy struct {
	list projectsfolder.MoveList
	keys map[int]string
}

func (c *notebookCopy) accept(page projectsfolder.MoveList, start int) string {
	if start == 0 {
		if reason := moveBlock(page); reason != "" {
			return reason
		}
		c.list.Head, c.list.Fingerprint = page.Head, page.Fingerprint
	}
	for _, item := range page.Items {
		if !item.Skipped && item.Commit != "" && projectsfolder.ValidPagePath(item.Path) && (item.Version == nil || item.Version.Time.IsZero()) {
			return moveUpdate
		}
	}
	return ""
}
func (c *notebookCopy) batch(ctx context.Context, h *Handler, name string, items []projectsfolder.MoveItem) string {
	start := len(c.list.Items)
	for i, item := range items {
		if item.Removed || item.Skipped || projectsfolder.ValidPagePath(item.Path) {
			continue
		}
		key := filestore.NewKey()
		if err := h.notes.ReserveImportFile(ctx, name, key, item); err != nil {
			return moveFileError
		}
		if err := h.config.FileStore.Put(ctx, key, bytes.NewReader(item.Data), int64(item.Size), item.SHA256); err != nil {
			return moveFileError
		}
		if _, err := readStoredFile(ctx, h.config.FileStore, key, int64(item.Size), item.SHA256); err != nil {
			return moveFileError
		}
		c.keys[start+i] = key
		items[i].Data = nil
	}
	c.list.Items = append(c.list.Items, items...)
	if err := h.notes.ImportNotebookBatch(ctx, name, c.list, start, c.keys); err != nil {
		return transferError(err)
	}
	for i := range c.list.Items[start:] {
		c.list.Items[start+i].Data = nil
	}
	return ""
}
func (c *notebookCopy) freeze(ctx context.Context, h *Handler, name string) string {
	if err := h.notes.FreezeNotebookImport(ctx, name); err != nil {
		return transferError(err)
	}
	for i, key := range c.keys {
		item := c.list.Items[i]
		if _, err := readStoredFile(ctx, h.config.FileStore, key, int64(item.Size), item.SHA256); err != nil {
			return moveFileError
		}
	}
	return ""
}

func (h *Handler) cleanTransfer(ctx context.Context, name string, keys []string) bool {
	if len(keys) == 0 {
		return true
	}
	for _, key := range keys {
		if h.config.FileStore == nil || h.config.FileStore.Delete(ctx, key) != nil {
			return false
		}
	}
	return h.notes.FinishImportCleanup(ctx, name) == nil
}
func (h *Handler) abortTransfer(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	keys, err := h.notes.AbortNotebookImport(ctx, name)
	if err != nil || !h.cleanTransfer(ctx, name, keys) {
		h.retryTransfers()
	}
}
func (h *Handler) retryTransfers() {
	n := h.notebooks
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.retry == nil {
		n.retry = time.AfterFunc(time.Minute, func() { n.mu.Lock(); n.retry = nil; n.mu.Unlock(); h.recoverTransfers() })
	}
}
func (h *Handler) recoverTransfers() {
	if !h.notebooks.move.TryLock() {
		h.retryTransfers()
		return
	}
	defer h.notebooks.move.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), notebookWaitTimeout)
	defer cancel()
	names, err := h.notes.UnfinishedNotebookImports(ctx)
	if err != nil {
		h.retryTransfers()
		return
	}
	for _, name := range names {
		h.abortTransfer(name)
	}
}
