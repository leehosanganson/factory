package restapi

import (
	"encoding/json"
	"net/http"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// threadBoardFields are the board fields every Thread projection carries. Priority and labels are omitted
// while unset. Position is always there; higher sorts first.
type threadBoardFields struct {
	Backlog         bool                      `json:"backlog"`
	CriteriaSummary *restjobs.CriteriaSummary `json:"criteria_summary,omitempty"`
	Priority        string                    `json:"priority,omitempty"`
	Labels          []string                  `json:"labels,omitempty"`
	Position        int64                     `json:"position"`
}

func boardFields(thread restjobs.Thread) threadBoardFields {
	return threadBoardFields{Priority: thread.Priority, Labels: thread.Labels, Backlog: thread.Backlog, Position: thread.Position}
}

func summaryBoardFields(thread restjobs.ThreadSummary) threadBoardFields {
	return threadBoardFields{CriteriaSummary: thread.CriteriaSummary, Priority: thread.Priority, Labels: thread.Labels, Backlog: thread.Backlog, Position: thread.Position}
}

type threadBoardResponse struct {
	ID string `json:"id"`
	threadBoardFields
}

// threadBoardSetting is one Thread field with its own PUT route, /v1/threads/{id}/{name}.
type threadBoardSetting func(h *Handler, w http.ResponseWriter, r *http.Request, store threadWriter, threadID string, caller restserver.Principal) (restjobs.ThreadSnapshot, bool)

// setThreadBoardField serves the priority, labels and position routes. The submitter, the current owner,
// or an operator may change them, as for the owner label; anyone else gets 404. The answer holds the
// Thread's board fields.
func (h *Handler) setThreadBoardField(w http.ResponseWriter, r *http.Request, threadID string, caller restserver.Principal, set threadBoardSetting) {
	store, ok := h.threadWriter(w, h.viewer(r, caller))
	if !ok {
		return
	}
	if snapshot, ok := set(h, w, r, store, threadID, caller); ok {
		writeJSON(w, http.StatusOK, threadBoardResponse{ID: snapshot.Thread.ID, threadBoardFields: boardFields(snapshot.Thread)})
	}
}

func (h *Handler) boardSettingResult(w http.ResponseWriter, snapshot restjobs.ThreadSnapshot, err error) (restjobs.ThreadSnapshot, bool) {
	if err != nil {
		h.writeManagerError(w, err)
		return restjobs.ThreadSnapshot{}, false
	}
	return snapshot, true
}

// setThreadPriority reads {"priority": "urgent"|"high"|"medium"|"low"|null}; null or "" clears it.
func (h *Handler) setThreadPriority(w http.ResponseWriter, r *http.Request, store threadWriter, threadID string, caller restserver.Principal) (restjobs.ThreadSnapshot, bool) {
	var input struct {
		Priority json.RawMessage `json:"priority"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"priority"}, &input) {
		return restjobs.ThreadSnapshot{}, false
	}
	priority, ok := nullableString(input.Priority)
	if ok && priority != "" {
		_, err := restjobs.ParseThreadPriority(priority)
		ok = err == nil
	}
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "Priority must be urgent, high, medium or low, or null to clear it.")
		return restjobs.ThreadSnapshot{}, false
	}
	snapshot, err := store.SetThreadPriorityAs(threadID, caller.ID, caller.Role == "operator", priority)
	return h.boardSettingResult(w, snapshot, err)
}

// setThreadLabels reads {"labels": ["Design"]}; an empty list clears them.
func (h *Handler) setThreadLabels(w http.ResponseWriter, r *http.Request, store threadWriter, threadID string, caller restserver.Principal) (restjobs.ThreadSnapshot, bool) {
	var input struct {
		Labels []*string `json:"labels"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"labels"}, &input) {
		return restjobs.ThreadSnapshot{}, false
	}
	labels, ok := make([]string, 0, len(input.Labels)), input.Labels != nil
	for _, label := range input.Labels {
		if label == nil {
			ok = false
			break
		}
		labels = append(labels, *label)
	}
	if ok {
		_, err := restjobs.ParseThreadLabels(labels)
		ok = err == nil
	}
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "Send a list of at most 5 different labels, each 1 to 24 characters.")
		return restjobs.ThreadSnapshot{}, false
	}
	snapshot, err := store.SetThreadLabelsAs(threadID, caller.ID, caller.Role == "operator", labels)
	return h.boardSettingResult(w, snapshot, err)
}

// moveThread reads {"above": id|null, "below": id|null} and places the Thread directly under above and
// directly over below. Without a backlog change at least one is set, and the caller must see both, or the answer is the same 404
// as for a neighbour that does not exist.
func (h *Handler) moveThread(w http.ResponseWriter, r *http.Request, store threadWriter, threadID string, caller restserver.Principal) (restjobs.ThreadSnapshot, bool) {
	var input struct {
		Backlog json.RawMessage `json:"backlog"`
		Above   json.RawMessage `json:"above"`
		Below   json.RawMessage `json:"below"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"above", "below", "backlog"}, &input) {
		return restjobs.ThreadSnapshot{}, false
	}
	above, aboveOK := optionalThreadID(input.Above)
	below, belowOK := optionalThreadID(input.Below)
	if !aboveOK || !belowOK || above == "" && below == "" && input.Backlog == nil || above != "" && above == below || above == threadID || below == threadID {
		writeError(w, http.StatusBadRequest, "invalid_request", "Name the request above, the request below, or both. They must be two other requests.")
		return restjobs.ThreadSnapshot{}, false
	}
	for _, neighbour := range []string{above, below} {
		if neighbour == "" {
			continue
		}
		if _, _, err := h.viewer(r, caller).Thread(neighbour); err != nil {
			h.writeManagerError(w, err)
			return restjobs.ThreadSnapshot{}, false
		}
	}
	var backlog *bool
	if input.Backlog != nil {
		if json.Unmarshal(input.Backlog, &backlog) != nil || backlog == nil {
			writeError(w, 400, "invalid_request", "Backlog must be true or false.")
			return restjobs.ThreadSnapshot{}, false
		}
		thread, teammate, err := h.viewer(r, caller).Thread(threadID)
		if err != nil {
			return h.boardSettingResult(w, restjobs.ThreadSnapshot{}, err)
		}
		if teammate || !h.assignableOwner(r, caller.ID, restjobs.ThreadRepository(thread)) {
			return h.boardSettingResult(w, restjobs.ThreadSnapshot{}, restjobs.ErrNotFound)
		}
	}
	snapshot, err := store.MoveThreadAs(threadID, caller.ID, caller.Role == "operator", above, below, backlog)
	if err == restjobs.ErrNotPlain || err == restjobs.ErrOwnedByOther {
		writeError(w, 409, "cannot_move", "Only your own or unassigned Todo tickets can move in or out of Backlog.")
		return restjobs.ThreadSnapshot{}, false
	}
	return h.boardSettingResult(w, snapshot, err)
}

// nullableString reads a required JSON string or null; null is empty.
func nullableString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var value *string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	if value == nil {
		return "", true
	}
	return *value, true
}

// optionalThreadID reads a Thread id that may be missing or null. An empty string is refused.
func optionalThreadID(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", true
	}
	id, ok := nullableString(raw)
	return id, ok && strings.TrimSpace(id) != ""
}
