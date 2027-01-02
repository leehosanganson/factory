package restapi

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const (
	moveUpdate    = "Update Factory's helper to move these notes."
	moveStorage   = "Factory has no place for pictures and files yet."
	moveFileError = "Factory could not store and check the files. Check file storage."
	moveLate      = "The notes moved. Check the folder for later changes before you put it away."
	moveStopped   = "Factory could not finish moving these notes. It tries again by itself."
	moveUnsaved   = "Factory could not save the last words of an open note yet."
	moveTyping    = "Somebody is writing in this notebook."
	moveRunning   = "An agent is working in this notebook. It moves when the agent is done."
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

// showMove answers whether a notebook is in a folder or in the database, and why it still waits in the folder.
func (h *Handler) showMove(w http.ResponseWriter, r *http.Request, name string) {
	if !projectsfolder.ValidName(name) || r.URL.RawQuery != "" || r.URL.ForceQuery || h.folders == nil {
		writeNotFound(w)
		return
	}
	// The status first: a move that ends in between then shows its new home.
	n := h.notebooks
	n.mu.Lock()
	status, known := n.transfers[name]
	n.mu.Unlock()
	homes, err := notebookHomes(r.Context(), h.notes, name)
	if err != nil {
		writePageAnswer(w, nil, err)
		return
	}
	projects, _ := h.folders.known(nil)
	if len(homes) == 0 && !known && !slices.ContainsFunc(projects, func(p FolderProject) bool {
		return p.Name == name && (p.Kind == projectsfolder.NotebookKind || p.State != string(projectsfolder.StateReady))
	}) {
		writeNotFound(w)
		return
	}
	switch {
	case len(homes) > 0 && !homes[0].Copying:
		// Another server may have moved it after this one saw it wait.
		if status.State != "database" {
			status = transferStatus{State: "database"}
		}
	case status.State == "checking" || status.State == "copying":
	case len(homes) > 0:
		status.State = "copying"
		if status.Message != moveStopped {
			status.Message = "" // Another server copies it, so an old reason to wait no longer holds.
		}
	default:
		status.State = "folder"
	}
	writeJSON(w, 200, status)
}

func transferError(err error) string {
	switch err.Error() {
	case projectsfolder.MoveUnfinished, moveRunning, "Review the waiting changes first.":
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

// transfer copies a notebook from its folder, compares the copy and switches to it. The folder stays as it is.
func (h *Handler) transfer(ctx context.Context, name, title string) (status transferStatus) {
	status.State = "folder"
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
	if h.config.FileStore == nil {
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
	for _, page := range h.live.openPages(name) {
		if _, err := h.checkpointLive(ctx, page, false); err != nil {
			return fail(moveUnsaved)
		}
	}
	// Reading the folder can take minutes, and somebody may have started to write since.
	if h.live.typing(name) {
		return fail(moveTyping)
	}
	if reason := h.pendingUpload(name); reason != "" {
		return fail(reason)
	}
	h.live.delegations.createMu.Lock()
	err := h.notes.BeginNotebookImport(ctx, name, title, first)
	h.live.delegations.createMu.Unlock()
	if err != nil {
		// Also when the name is taken: an earlier copy can have left files that are still to be deleted.
		h.retryTransfers()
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
	files := list.Fingerprint
	// The commit alone names neither the files that are not committed nor the compute.
	list.Fingerprint += ":" + owner.worker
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
		origin, readErr := h.notes.ImportOrigin(readCtx, name)
		if readErr != nil {
			h.retryTransfers()
			return transferStatus{State: "unknown", Message: moveStopped}
		}
		if origin != list.Head+":"+list.Fingerprint {
			h.abortTransfer(name)
			return fail(transferError(err))
		}
	}
	h.retirePages(name)
	status.State = "database"
	status.Skipped = len(report.Skipped) + report.SkippedOmitted
	log.Printf("notebook: %q moved from its folder into the database: %d notes, %d versions, %d files, %d older versions skipped", name, report.Notes, report.Versions, report.Pictures+report.Uploads, status.Skipped)
	// A long copy leaves little of its own time.
	lastCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	last, reason := owner.list(lastCtx, h, name, projectsfolder.MoveRequest{})
	if reason != "" || moveBlock(last) != "" || last.Head != list.Head || last.Fingerprint != files {
		status.Message = moveLate
		log.Printf("notebook: %q: %q", name, moveLate)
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

func (h *Handler) retirePages(name string) {
	for _, page := range h.live.openPages(name) {
		if !strings.HasPrefix(page.page, liveNotePrefix) {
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

// recoverTransfers cleans up after copies that stopped halfway. While another server moves a notebook it waits: that copy
// is at work, not left behind.
func (h *Handler) recoverTransfers() {
	if !h.notebooks.move.TryLock() {
		h.retryTransfers()
		return
	}
	defer h.notebooks.move.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), notebookWaitTimeout)
	defer cancel()
	names, err := h.notes.UnfinishedNotebookImports(ctx)
	if err == nil && len(names) == 0 {
		return
	}
	release, free, err := h.notes.LockNotebookMoves(ctx)
	if err != nil || !free {
		h.retryTransfers()
		return
	}
	defer release()
	// A move of another server may have ended since the first look.
	if names, err = h.notes.UnfinishedNotebookImports(ctx); err != nil {
		h.retryTransfers()
		return
	}
	for _, name := range names {
		h.abortTransfer(name)
	}
}
