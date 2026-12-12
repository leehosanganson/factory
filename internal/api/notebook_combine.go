package restapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const (
	// notebookCombineLimit is how many combine runs one original result may have.
	notebookCombineLimit = 2
	// notebookCombinePageSize is the page size used when counting a notebook's combine runs.
	notebookCombinePageSize = restjobs.MaxJobListLimit
	// notebookReplayTTL is how long a combine or choose answer is kept for a retry with the same key.
	// It matches the submitter cursor TTL, so a retry within that window gets the same answer.
	notebookReplayTTL       = 15 * time.Minute
	notebookCombineTask     = "Combine these changes with the notebook's current pages."
	notebookCombineLimitMsg = "Factory has already combined these changes twice. Keep one of the results, or discard them."
)

// combineKey identifies one combine request by its operator and idempotency key.
type combineKey struct {
	principal string
	key       string
}

// combineReplay is the job a combine request admitted, and the result it was asked about.
type combineReplay struct {
	result string
	job    string
	// at is when the job was admitted; it is kept for notebookReplayTTL.
	at time.Time
}

// combineResult admits a combine job for an agent result that clashes with the notebook. The
// Worker checks first that Keep would clash and that the result is still pending. The job is then
// admitted as a standalone job, because the hand-off that made the result is standalone too, and
// it carries the original result in its request, so the Worker can prepare its helper files.
func (h *Handler) combineResult(w http.ResponseWriter, r *http.Request, name string, result restjobs.Snapshot) {
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	h.combineMu.Lock()
	defer h.combineMu.Unlock()
	principal := h.config.DashboardOperatorID
	identity := combineKey{principal: principal, key: strings.TrimSpace(keys[0])}
	if replay, ok := h.notebooks.combineReplay(identity); ok {
		if replay.result != result.ID {
			writeError(w, http.StatusConflict, "idempotency_conflict", "Idempotency key conflicts with an existing request.")
			return
		}
		h.writeCombineJob(w, replay.job, true)
		return
	}
	original, since, requestText := result.ID, result.CreatedAt, result.Request.Task
	if combine := result.Request.Combine; combine != nil {
		root, err := h.manager.Get(combine.Original)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		original, since, requestText = combine.Original, root.CreatedAt, combine.Request
	}
	runs, err := h.combineRuns(r.Context(), name, original, since)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if runs >= notebookCombineLimit {
		writeError(w, http.StatusConflict, "combine_limit", notebookCombineLimitMsg)
		return
	}
	if _, ok := h.awaitNotebookCall(w, r, "combine_check", name, map[string]string{"short_id": result.ID[:8]}); !ok {
		return
	}
	request := restjobs.Request{
		Repository: name,
		Task:       notebookCombineTask,
		Agent:      result.Request.Agent,
		Combine:    &restjobs.Combine{Result: result.ID, Original: original, Request: requestText},
	}
	snapshot, replayed, err := h.manager.AdmitAs(identity.key, principal, request)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	h.notebooks.rememberCombine(identity, combineReplay{result: result.ID, job: snapshot.ID})
	if replayed {
		h.writeCombineJob(w, snapshot.ID, true)
		return
	}
	h.writeCombineJob(w, snapshot.ID, false)
}

// writeCombineJob answers an admitted combine job in the same shape as a job admission.
func (h *Handler) writeCombineJob(w http.ResponseWriter, id string, replayed bool) {
	snapshot, err := h.manager.Get(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		Job      restjobs.Snapshot `json:"job"`
		Replayed bool              `json:"replayed"`
		Links    linksDTO          `json:"links"`
	}{snapshot, replayed, linksDTO{Self: "/v1/jobs/" + id, History: "/v1/jobs/" + id + "/history"}})
}

// combineRuns counts the combine jobs of one notebook that were admitted for an original result.
// Only jobs admitted at or after the original result are read.
func (h *Handler) combineRuns(ctx context.Context, name, original string, since time.Time) (int, error) {
	runs := 0
	var after, snapshot uint64
	for {
		page, err := h.manager.ListJobs(ctx, after, snapshot, notebookCombinePageSize)
		if err != nil {
			return 0, err
		}
		for _, summary := range page.Jobs {
			if summary.CreatedAt.Before(since) {
				continue
			}
			job, err := h.manager.Get(summary.ID)
			if errors.Is(err, restjobs.ErrNotFound) {
				continue
			}
			if err != nil {
				return 0, err
			}
			if combine := job.Request.Combine; combine != nil && combine.Original == original && job.Request.Repository == name {
				runs++
			}
		}
		if !page.HasMore {
			return runs, nil
		}
		after, snapshot = page.NextSequence, page.SnapshotSequence
	}
}

// pendingCombine returns the newest combine job of one notebook that combines this result and is
// still queued or running, or "" when there is none. Only jobs admitted at or after the result are
// read, and only the pending ones are read in full, because a summary does not name the result.
func (h *Handler) pendingCombine(ctx context.Context, name string, result restjobs.Snapshot) (string, error) {
	pending := ""
	var after, snapshot uint64
	for {
		page, err := h.manager.ListJobs(ctx, after, snapshot, notebookCombinePageSize)
		if err != nil {
			return "", err
		}
		for _, summary := range page.Jobs {
			if summary.CreatedAt.Before(result.CreatedAt) || (summary.Status != restjobs.StatusQueued && summary.Status != restjobs.StatusRunning) {
				continue
			}
			job, err := h.manager.Get(summary.ID)
			if errors.Is(err, restjobs.ErrNotFound) {
				continue
			}
			if err != nil {
				return "", err
			}
			if combine := job.Request.Combine; combine != nil && combine.Result == result.ID && job.Request.Repository == name {
				pending = job.ID
			}
		}
		if !page.HasMore {
			return pending, nil
		}
		after, snapshot = page.NextSequence, page.SnapshotSequence
	}
}

// combineReplay returns the job an earlier request with this key admitted, if one did.
func (n *notebookRegistry) combineReplay(identity combineKey) (combineReplay, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.purgeReplaysLocked(n.now())
	replay, ok := n.combines[identity]
	return replay, ok
}

// rememberCombine records the job a combine request admitted under its key.
func (n *notebookRegistry) rememberCombine(identity combineKey, replay combineReplay) {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.now()
	n.purgeReplaysLocked(now)
	if n.combines == nil {
		n.combines = make(map[combineKey]combineReplay)
	}
	replay.at = now
	n.combines[identity] = replay
}

// purgeReplaysLocked drops the combine and choose replays recorded more than notebookReplayTTL
// ago. Both maps are purged on every write, so neither grows past the requests of one TTL window.
func (n *notebookRegistry) purgeReplaysLocked(now time.Time) {
	for identity, replay := range n.combines {
		if now.Sub(replay.at) > notebookReplayTTL {
			delete(n.combines, identity)
		}
	}
	for identity, replay := range n.chooses {
		if now.Sub(replay.at) > notebookReplayTTL {
			delete(n.chooses, identity)
		}
	}
}
