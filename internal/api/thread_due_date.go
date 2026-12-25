package restapi

import (
	"encoding/json"
	"errors"
	"net/http"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// threadDueDateFields are the start and due dates a Thread projection carries. Each is omitted while it is not set.
type threadDueDateFields struct {
	DueDate   string `json:"due_date,omitempty"`
	StartDate string `json:"start_date,omitempty"`
}

// threadDueDateInput requires the due_date key. Null or an empty string clears a date, and without the start_date key
// the start date stays.
type threadDueDateInput struct {
	DueDate   json.RawMessage `json:"due_date"`
	StartDate json.RawMessage `json:"start_date"`
}

type threadDueDateResponse struct {
	ID string `json:"id"`
	threadDueDateFields
}

func readDueDate(w http.ResponseWriter, raw json.RawMessage) (string, bool) {
	return readDate(w, raw, "Due date")
}

func readDate(w http.ResponseWriter, raw json.RawMessage, name string) (string, bool) {
	date := ""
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
				writeError(w, http.StatusBadRequest, "invalid_request", name+" must be a real calendar date in YYYY-MM-DD form, or null to clear it.")
				return "", false
			}
			date = parsed
		}
	}
	return date, true
}

// setThreadDueDate sets or clears a Thread's due date and start date, calendar days written as YYYY-MM-DD.
// The submitter, the current owner, or an operator may change it, as for the owner label; anyone else gets 404.
func (h *Handler) setThreadDueDate(w http.ResponseWriter, r *http.Request, threadID string, caller restserver.Principal) {
	threadStore, ok := h.threadWriter(w, h.viewer(r, caller))
	if !ok {
		return
	}
	var input threadDueDateInput
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"due_date", "start_date"}, &input) {
		return
	}
	dueDate, ok := readDueDate(w, input.DueDate)
	if !ok {
		return
	}
	var startDate *string
	if len(input.StartDate) > 0 {
		start, ok := readDate(w, input.StartDate, "Start date")
		if !ok {
			return
		}
		startDate = &start
	}
	snapshot, err := threadStore.AssignThreadDatesAs(threadID, caller.ID, caller.Role == "operator", dueDate, startDate)
	if errors.Is(err, restjobs.ErrStartAfterDue) {
		writeError(w, http.StatusBadRequest, "invalid_request", "The start date must not be after the due date.")
		return
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, threadDueDateResponse{ID: snapshot.Thread.ID, threadDueDateFields: threadDueDateFields{DueDate: snapshot.Thread.DueDate, StartDate: snapshot.Thread.StartDate}})
}
