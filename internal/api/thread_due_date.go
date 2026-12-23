package restapi

import (
	"encoding/json"
	"net/http"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// threadDueDateFields is the due date a Thread projection carries. It is omitted while no date is set.
type threadDueDateFields struct {
	DueDate string `json:"due_date,omitempty"`
}

// threadDueDateInput requires the due_date key; null or an empty string clears the due date.
type threadDueDateInput struct {
	DueDate json.RawMessage `json:"due_date"`
}

type threadDueDateResponse struct {
	ID string `json:"id"`
	threadDueDateFields
}

func readDueDate(w http.ResponseWriter, raw json.RawMessage) (string, bool) {
	dueDate := ""
	if len(raw) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return "", false
	}
	if string(raw) != "null" {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return "", false
		}
		if text != "" {
			parsed, err := restjobs.ParseThreadDueDate(text)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", "Due date must be a real calendar date in YYYY-MM-DD form, or null to clear it.")
				return "", false
			}
			dueDate = parsed
		}
	}
	return dueDate, true
}

// setThreadDueDate sets or clears a Thread's due date, a calendar day written as YYYY-MM-DD.
// The submitter, the current owner, or an operator may change it, as for the owner label; anyone else gets 404.
func (h *Handler) setThreadDueDate(w http.ResponseWriter, r *http.Request, threadID string, caller restserver.Principal) {
	threadStore, ok := h.manager.(restjobs.ThreadStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "thread_unavailable", "Thread operations are unavailable.")
		return
	}
	var input threadDueDateInput
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"due_date"}, &input) {
		return
	}
	dueDate, ok := readDueDate(w, input.DueDate)
	if !ok {
		return
	}
	snapshot, err := threadStore.AssignThreadDueDateAs(threadID, caller.ID, caller.Role == "operator", dueDate)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, threadDueDateResponse{ID: snapshot.Thread.ID, threadDueDateFields: threadDueDateFields{DueDate: snapshot.Thread.DueDate}})
}
