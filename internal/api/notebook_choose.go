package restapi

import (
	"encoding/json"
	"net/http"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// chooseReplay is the answer a hand choice gave under its idempotency key, and the result and
// choice it was for, so a retry with the same key gets the same answer.
type chooseReplay struct {
	result string
	choice string
	data   json.RawMessage
}

// chooseResult settles an agent result by hand with one of the choices: mine, factory or both.
// It needs one Idempotency-Key. A retry with the same key, result and choice answers the same
// result again without changing the notebook, and a key reused for another result or choice is
// refused as a conflict. The Worker does the change under the notebook's lock.
func (h *Handler) chooseResult(w http.ResponseWriter, r *http.Request, name string, result restjobs.Snapshot, args map[string]string) {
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
	h.combineMu.Lock()
	defer h.combineMu.Unlock()
	identity := combineKey{principal: h.config.DashboardOperatorID, key: strings.TrimSpace(keys[0])}
	if replay, ok := h.notebooks.chooseReplay(identity); ok {
		if replay.result != result.ID || replay.choice != input.Choice {
			writeError(w, http.StatusConflict, "idempotency_conflict", "Idempotency key conflicts with an existing request.")
			return
		}
		writeNotebookAnswer(w, replay.data)
		return
	}
	keepArgs(result, args)
	args["choice"] = input.Choice
	data, ok := h.awaitNotebookCall(w, r, "choose", name, args)
	if !ok {
		return
	}
	h.notebooks.rememberChoose(identity, chooseReplay{result: result.ID, choice: input.Choice, data: data})
	writeNotebookAnswer(w, data)
}

// reviewResult answers the review of an agent result. A combine result also says what it combined:
// its review carries "combined" with the original request, so the review can say that it combines
// the person's changes with Factory's. The Worker's review is otherwise passed on as it is.
func (h *Handler) reviewResult(w http.ResponseWriter, r *http.Request, name string, job restjobs.Snapshot, args map[string]string) {
	data, ok := h.awaitNotebookCall(w, r, "review", name, args)
	if !ok {
		return
	}
	if combine := job.Request.Combine; combine != nil {
		data = withCombinedRequest(data, combine.Request)
	}
	writeNotebookAnswer(w, data)
}

// withCombinedRequest adds the original request of a combine result to its review. Data that is
// not a JSON object is returned unchanged.
func withCombinedRequest(data json.RawMessage, request string) json.RawMessage {
	var review map[string]json.RawMessage
	if json.Unmarshal(data, &review) != nil {
		return data
	}
	combined, err := json.Marshal(map[string]string{"request": request})
	if err != nil {
		return data
	}
	review["combined"] = combined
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
	replay, ok := n.chooses[identity]
	return replay, ok
}

// rememberChoose records the answer a hand choice gave under its key.
func (n *notebookRegistry) rememberChoose(identity combineKey, replay chooseReplay) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.chooses == nil {
		n.chooses = make(map[combineKey]chooseReplay)
	}
	n.chooses[identity] = replay
}
