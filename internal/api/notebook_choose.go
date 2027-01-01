package restapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// chooseReplay is the answer a hand choice gave under its idempotency key, and the result and
// choice it was for, so a retry with the same key gets the same answer.
type chooseReplay struct {
	result string
	choice string
	data   json.RawMessage
	// owed says that the pages were kept and the ticket could not be finished, so a retry tries that again.
	owed bool
	// at is when the answer was recorded; it is kept for notebookReplayTTL.
	at time.Time
}

// chooseResult settles an agent result by hand with one of the choices: mine, factory or both.
// It needs one Idempotency-Key. A retry with the same key, result and choice answers the same
// result again without changing the notebook, and a key reused for another result or choice is
// refused as a conflict. The Worker does the change under the notebook's lock.
func (h *Handler) chooseResult(w http.ResponseWriter, r *http.Request, name string, result restjobs.Snapshot, args map[string]any, person viewer) {
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	var input struct {
		Choice string `json:"choice"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, maxNotebookRequestBytes) {
		return
	}
	if !projectsfolder.ValidChoice(input.Choice) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	unlock, ok := h.lockResult(w, r, result.ID)
	if !ok {
		return
	}
	defer unlock()
	identity := combineKey{principal: person.caller.ID, key: strings.TrimSpace(keys[0])}
	keepArgs(result, args)
	args["choice"] = input.Choice
	replay, ok := h.chooseOnce(w, r, identity, chooseReplay{result: result.ID, choice: input.Choice}, name, args)
	if !ok {
		return
	}
	if replay.owed && h.finishKept(r.Context(), person, result) == nil {
		replay.owed = false
		h.notebooks.rememberChoose(identity, replay)
	}
	if input.Choice != projectsfolder.ChooseMine {
		h.linkKept(r.Context(), result, replay.data)
	}
	h.live.refreshNotebook(r.Context(), h.pages, name)
	writeNotebookAnswer(w, replay.data)
}

// chooseOnce asks the Worker for a choice, or returns the answer the same key got before. It writes the response when
// it returns false.
func (h *Handler) chooseOnce(w http.ResponseWriter, r *http.Request, identity combineKey, wanted chooseReplay, name string, args map[string]any) (chooseReplay, bool) {
	h.combineMu.Lock()
	defer h.combineMu.Unlock()
	if replay, ok := h.notebooks.chooseReplay(identity); ok {
		if replay.result != wanted.result || replay.choice != wanted.choice {
			writeError(w, http.StatusConflict, "idempotency_conflict", "Idempotency key conflicts with an existing request.")
			return chooseReplay{}, false
		}
		if replay.owed {
			// The pages may have gone back since then. The Worker refuses a kept result and changes nothing.
			_, err := h.backend.callNotebook(r.Context(), "choose", name, args)
			replay.owed = refusedAs(err, "result_kept")
		}
		return replay, true
	}
	data, ok := h.awaitNotebookCall(w, r, "choose", name, args)
	if !ok {
		return chooseReplay{}, false
	}
	h.moveAssetIDs(name, wanted.result, data)
	wanted.data, wanted.owed = data, wanted.choice != projectsfolder.ChooseMine
	h.notebooks.rememberChoose(identity, wanted)
	return wanted, true
}

// reviewResult answers the review of an agent result. A combine result also says what it combined:
// its review carries "combined" with the original request, so the review can say that it combines
// the person's changes with Factory's. A result whose combine job is still queued or running also
// names that job as "combine_job", so a reloaded review can show the combine in progress.
func (h *Handler) reviewResult(w http.ResponseWriter, r *http.Request, name string, job restjobs.Snapshot, args map[string]any) {
	data, ok := h.awaitNotebookCall(w, r, "review", name, args)
	if !ok {
		return
	}
	var review struct {
		projectsfolder.ReviewResult
		reviewDetails
		Combined   map[string]string `json:"combined,omitempty"`
		Sources    []string          `json:"sources,omitempty"`
		CombineJob string            `json:"combine_job,omitempty"`
	}
	// Only the saved Job supplies run details, never the Worker's review payload.
	if err := json.Unmarshal(data, &review.ReviewResult); err != nil {
		writeError(w, http.StatusInternalServerError, "notebook_failed", notebookFailedMessage)
		return
	}
	review.reviewDetails = h.reviewDetails(job)
	if combine := job.Request.Combine; combine != nil {
		review.Combined = map[string]string{"request": combine.Request}
	}
	review.Sources = job.Request.Sources
	pending, err := h.pendingCombine(r.Context(), name, job)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	review.CombineJob = pending
	writeJSON(w, http.StatusOK, review)
}

type reviewDetails struct {
	Agent         string    `json:"agent,omitempty"`
	Run           *ownerRun `json:"run,omitempty"`
	ChecksSkipped bool      `json:"checks_skipped,omitempty"`
}

func (h *Handler) reviewDetails(job restjobs.Snapshot) reviewDetails {
	review := reviewDetails{Agent: agentLabel(job.ClaimedAgent, h.agentStatuses())}
	if evidence := job.Verification; evidence != nil {
		review.Run = projectRun(evidence.Run)
		review.ChecksSkipped = slices.Contains(evidence.Limitations, restjobs.LimitationNotebookChecksSkipped)
	}
	return review
}

// withReviewField adds one field to a review. Data that is not a JSON object is returned unchanged.
func withReviewField(data json.RawMessage, key string, value any) json.RawMessage {
	var review map[string]json.RawMessage
	if json.Unmarshal(data, &review) != nil || review == nil {
		return data
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return data
	}
	review[key] = encoded
	out, err := json.Marshal(review)
	if err != nil {
		return data
	}
	return out
}

// writeNotebookAnswer writes the Worker's answer to a hand choice.
func writeNotebookAnswer(w http.ResponseWriter, data json.RawMessage) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(data, '\n'))
}

// chooseReplay returns the answer an earlier hand choice with this key gave, if one did.
func (n *notebookRegistry) chooseReplay(identity combineKey) (chooseReplay, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.purgeReplaysLocked(n.now())
	replay, ok := n.chooses[identity]
	return replay, ok
}

// rememberChoose records the answer a hand choice gave under its key.
func (n *notebookRegistry) rememberChoose(identity combineKey, replay chooseReplay) {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.now()
	n.purgeReplaysLocked(now)
	if n.chooses == nil {
		n.chooses = make(map[combineKey]chooseReplay)
	}
	replay.at = now
	n.chooses[identity] = replay
}
