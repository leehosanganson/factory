package restapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const (
	moveSlow       = "Reading these notes took too long."
	moveAway       = "The computer with these notes is not connected."
	moveDuplicate  = "Two computers have a folder with this name. Disconnect one first."
	moveChanged    = "The notes changed during the move. Nothing was moved. Try again."
	moveIncomplete = "The check stopped before it could finish. Try again."
	moveFailed     = "Factory cannot read these files."
)

type moveCheck struct {
	Complete       bool     `json:"complete"`
	Notes          int      `json:"notes"`
	Versions       int      `json:"versions"`
	Pictures       int      `json:"pictures"`
	Uploads        int      `json:"uploads"`
	Bytes          int64    `json:"bytes"`
	ReadMS         int64    `json:"read_ms"`
	Head           string   `json:"head,omitempty"`
	SHA256         string   `json:"sha256,omitempty"`
	Blockers       []string `json:"blockers"`
	OtherOmitted   int      `json:"other_omitted,omitempty"`
	SkippedOmitted int      `json:"skipped_omitted,omitempty"`
	Changed        []string `json:"changed,omitempty"`
	Other          []string `json:"other,omitempty"`
	Unreadable     []string `json:"unreadable,omitempty"`
	Skipped        []string `json:"skipped,omitempty"`
	Waiting        []string `json:"waiting,omitempty"`
	Reviews        []string `json:"reviews,omitempty"`
}

func moveNames(dst []string, omitted *int, names []string) []string {
	for _, name := range names {
		if len(dst) >= 100 || len(name) > 1100 {
			*omitted++
			continue
		}
		dst = append(dst, name)
	}
	return dst
}

func (m *moveCheck) block(reason string) {
	if !slices.Contains(m.Blockers, reason) {
		m.Blockers = append(m.Blockers, reason)
	}
}

type moveHolder struct{ worker, boot string }

// Remember even a brief second report between two pieces.
type moveWatch struct {
	name   string
	owner  moveHolder
	reason string
}

func (f *folderRegistry) checkHolderLocked(name string, owner moveHolder) string {
	if watch := f.transfer; watch != nil && watch.name == name && watch.reason != "" {
		return watch.reason
	}
	now, reason := f.moveHolderLocked(name)
	if reason != "" {
		return reason
	}
	if now != owner {
		return moveChanged
	}
	return ""
}

func (f *folderRegistry) moveHolder(name string) (moveHolder, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.moveHolderLocked(name)
}
func (f *folderRegistry) moveHolderLocked(name string) (moveHolder, string) {
	worker, _ := f.holderLocked(name)
	report, ok := f.workers[worker]
	if !ok {
		return moveHolder{}, moveAway
	}
	for id, other := range f.workers {
		if f.now().Sub(other.at) > folderReportTTL {
			continue
		}
		if id != worker && slices.Contains(other.reported, name) {
			return moveHolder{}, moveDuplicate
		}
		if other.truncated {
			return moveHolder{}, moveIncomplete
		}
	}
	return moveHolder{worker, report.bootID}, ""
}

func (h *Handler) checkNotebookMove(w http.ResponseWriter, r *http.Request, name string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if !projectsfolder.ValidName(name) || h.folders == nil || r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeNotFound(w)
		return
	}
	homes, err := notebookHomes(ctx, h.notes, name)
	if err != nil {
		writePageAnswer(w, nil, locationFailure(ctx, err))
		return
	}
	if len(homes) > 0 {
		writeNotFound(w)
		return
	}
	// The usual scan omits kind for a blocked folder. Let the Worker check its notebook metadata.
	projects, _ := h.folders.known(nil)
	if !slices.ContainsFunc(projects, func(p FolderProject) bool {
		return p.Name == name && (p.Kind == projectsfolder.NotebookKind || p.State != "ready")
	}) {
		writeNotFound(w)
		return
	}
	m := moveCheck{Blockers: []string{}}
	start := time.Now()
	if h.config.FileStore == nil {
		m.block(moveStorage)
	}
	if h.notes == nil {
		m.block("Moving notes requires PostgreSQL.")
	}
	jobs, err := h.manager.UnfinishedJobs(ctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			m.block(moveSlow)
		} else {
			m.block(moveIncomplete)
		}
		writeJSON(w, http.StatusOK, m)
		return
	}
	for _, job := range jobs {
		if job.Request.Repository != name {
			continue
		}
		if job.Request.Combine != nil {
			m.block(projectsfolder.MoveUnfinished)
		}
		if job.Status == restjobs.StatusRunning {
			m.block("An agent is working in this notebook. Move it when the agent is done.")
		}
	}
	holder, reason := h.folders.moveHolder(name)
	if reason != "" {
		m.block(reason)
	} else if !h.notebooks.move.TryLock() {
		m.block(notebookBusyMessage)
	} else {
		defer h.notebooks.move.Unlock()
		reason = m.read(ctx, h, holder, name, nil)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			reason = moveSlow
		}
		if reason == "not_found" {
			writeNotFound(w)
			return
		}
		if reason != "" {
			m.block(reason)
		} else {
			m.Complete = true
		}
	}
	m.ReadMS = time.Since(start).Milliseconds()
	if len(m.Waiting) > 0 {
		m.Reviews = moveReviewLinks(ctx, h.manager, name, m.Waiting)
	}
	if ctx.Err() != nil {
		m.Complete = false
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			m.block(moveSlow)
		} else {
			m.block(moveIncomplete)
		}
	}
	writeJSON(w, http.StatusOK, m)
}

// A branch can outlive its ticket. Keep all short IDs, but link only to a matching retained job.
func moveReviewLinks(ctx context.Context, jobs restjobs.Manager, name string, waiting []string) []string {
	pending := map[string]bool{}
	for _, id := range waiting {
		pending[id] = true
	}
	var after, snapshot uint64
	var links []string
	for len(pending) > 0 && ctx.Err() == nil {
		page, err := jobs.ListJobs(ctx, after, snapshot, restjobs.MaxJobListLimit)
		if err != nil {
			break
		}
		for _, summary := range page.Jobs {
			if summary.Status != restjobs.StatusSucceeded || len(summary.ID) < 8 || !pending[summary.ID[:8]] {
				continue
			}
			job, err := jobs.Get(summary.ID)
			if err == nil && job.Request.Repository == name {
				links = append(links, notebookReviewHash(name, summary.ID))
				delete(pending, summary.ID[:8])
			}
		}
		if !page.HasMore || page.NextSequence <= after {
			break
		}
		after, snapshot = page.NextSequence, page.SnapshotSequence
	}
	return links
}

func (owner moveHolder) call(ctx context.Context, h *Handler, name, kind string, q projectsfolder.MoveRequest, out any) string {
	data, err := (workerPages{h: h}).callWorker(ctx, owner.worker, kind, name, q)
	h.folders.mu.Lock()
	reason := h.folders.checkHolderLocked(name, owner)
	h.folders.mu.Unlock()
	if reason != "" {
		return reason
	}
	if err != nil {
		var failure *notebookCallError
		if errors.Is(err, errNotebookTimeout) || errors.Is(err, context.DeadlineExceeded) {
			return moveSlow
		}
		if errors.Is(err, errNoNotebookWorker) {
			return moveAway
		}
		if errors.As(err, &failure) {
			switch failure.code {
			case "worker_outdated":
				return moveUpdate
			case "not_notebook":
				return "not_found"
			case "page_changed":
				return moveChanged
			case "timeout":
				return moveSlow
			case "page_too_large", "notebook_too_large":
				return projectsfolder.MoveLarge
			case "failed", "unsupported":
				return moveFailed
			}
		}
		return moveIncomplete
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if !json.Valid(data) || decoder.Decode(out) != nil {
		return moveIncomplete
	}
	return ""
}

func (owner moveHolder) list(ctx context.Context, h *Handler, name string, q projectsfolder.MoveRequest) (projectsfolder.MoveList, string) {
	for {
		var list projectsfolder.MoveList
		if reason := owner.call(ctx, h, name, "move_list", q, &list); reason != "" {
			return list, reason
		}
		if !list.Pending {
			if q.Head != "" && list.Head != "" && q.Head != list.Head {
				return list, moveChanged
			}
			return list, ""
		}
		if !projectsfolder.ValidVersionID(list.Head) || q.Head != "" && q.Head != list.Head || len(list.Items) != 0 || len(list.Blockers) != 0 {
			return list, moveIncomplete
		}
		q.Head = list.Head
	}
}

func (m *moveCheck) read(ctx context.Context, h *Handler, owner moveHolder, name string, copyTo *notebookCopy) string {
	var q projectsfolder.MoveRequest
	notes, pictures := map[string]bool{}, map[string]bool{}
	sum := sha256.New()
	for {
		list, reason := owner.list(ctx, h, name, q)
		if reason != "" {
			return reason
		}
		if q.Index == 0 {
			m.Other = moveNames(nil, &m.OtherOmitted, list.Other)
			m.Changed, m.Waiting, m.Unreadable = list.Changed, list.Waiting, list.Unreadable
			if len(list.Blockers) > 16 {
				return moveIncomplete
			}
			for _, reason := range list.Blockers {
				m.block(reason)
			}
			if slices.Contains(list.Blockers, projectsfolder.MoveLarge) {
				return projectsfolder.MoveLarge
			}
			if list.Head == "" && len(list.Blockers) > 0 && list.Blockers[0] != "" {
				return list.Blockers[0]
			}
		}
		if !projectsfolder.ValidVersionID(list.Head) {
			return moveIncomplete
		}
		if list.Items == nil || len(list.Items) > projectsfolder.MovePageSize || list.More && len(list.Items) == 0 || len(list.Skipped) > len(list.Items) {
			return moveIncomplete
		}
		if copyTo != nil {
			if reason := copyTo.accept(list, q.Index); reason != "" {
				return reason
			}
		}
		m.Head, q.Head = list.Head, list.Head
		m.Skipped = moveNames(m.Skipped, &m.SkippedOmitted, list.Skipped)
		for i, item := range list.Items {
			if q.Index >= projectsfolder.MaxMoveItems {
				return projectsfolder.MoveLarge
			}
			if ctx.Err() != nil {
				return moveIncomplete
			}
			if item.Commit != "" && !projectsfolder.ValidVersionID(item.Commit) {
				return moveIncomplete
			}
			if item.Skipped {
				q.Index++
				continue
			}
			switch {
			case projectsfolder.ValidPagePath(item.Path):
				notes[item.Path] = true
				m.Versions++
			case projectsfolder.ValidPicturePath(item.Path):
				pictures[item.Path] = true
			case strings.HasPrefix(item.Path, "sources/") && projectsfolder.ValidSourceName(strings.TrimPrefix(item.Path, "sources/")):
				m.Uploads++
			default:
				return moveIncomplete
			}
			m.Notes, m.Pictures = len(notes), len(pictures)
			if !item.Removed {
				if item.Size < 0 || item.Size > projectsfolder.MaxSourceBytes || !sha256HexPattern.MatchString(item.SHA256) {
					return moveIncomplete
				}
				if reason := owner.verifyFile(ctx, h, name, q, &list.Items[i]); reason != "" {
					return reason
				}
				m.Bytes += int64(item.Size)
			}
			fmt.Fprintf(sum, "%s\x00%s\x00%t\x00%s\n", item.Path, item.Commit, item.Removed, item.SHA256)
			q.Index++
		}
		if copyTo != nil {
			if reason := copyTo.batch(ctx, h, name, list.Items); reason != "" {
				return reason
			}
		}
		if !list.More {
			break
		}
	}
	if copyTo != nil {
		if reason := copyTo.freeze(ctx, h, name); reason != "" {
			return reason
		}
	}
	q.Verify = true
	final, reason := owner.list(ctx, h, name, q)
	if reason != "" {
		return reason
	}
	if !final.Verified || final.Head != m.Head || ctx.Err() != nil || len(final.Blockers) > 16 {
		return moveIncomplete
	}
	if len(final.Changed) > 0 {
		m.Changed = final.Changed
	}
	if len(final.Waiting) > 0 {
		m.Waiting = final.Waiting
	}
	for _, reason := range final.Blockers {
		m.block(reason)
	}
	m.SHA256 = fmt.Sprintf("%x", sum.Sum(nil))
	return ""
}

func (owner moveHolder) verifyFile(ctx context.Context, h *Handler, name string, q projectsfolder.MoveRequest, item *projectsfolder.MoveItem) string {
	sum := sha256.New()
	if item.Data != nil {
		if len(item.Data) != item.Size || len(item.Data) > projectsfolder.MaxPictureReadBytes {
			return moveChanged
		}
		sum.Write(item.Data)
		q.Offset = len(item.Data)
	}
	for q.Offset < item.Size {
		var piece projectsfolder.MovePiece
		if reason := owner.call(ctx, h, name, "move_read", q, &piece); reason != "" {
			return reason
		}
		if len(piece.Data) != min(item.Size-q.Offset, projectsfolder.MaxPictureReadBytes) || fmt.Sprintf("%x", sha256.Sum256(piece.Data)) != piece.SHA256 {
			return moveChanged
		}
		item.Data = append(item.Data, piece.Data...)
		sum.Write(piece.Data)
		q.Offset += len(piece.Data)
	}
	if fmt.Sprintf("%x", sum.Sum(nil)) != item.SHA256 {
		return moveChanged
	}
	return ""
}
