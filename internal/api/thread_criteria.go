package restapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type criterionLine struct {
	ID        string      `json:"id"`
	Text      string      `json:"text"`
	Checked   bool        `json:"checked"`
	CheckedBy *assetAdder `json:"checked_by,omitempty"`
	CheckedAt *time.Time  `json:"checked_at,omitempty"`
	Revision  int64       `json:"revision"`
}

type criteriaFields struct {
	Criteria []criterionLine           `json:"criteria,omitempty"`
	Summary  *restjobs.CriteriaSummary `json:"criteria_summary,omitempty"`
}

func (h *Handler) criterionLine(c restjobs.Criterion) criterionLine {
	line := criterionLine{ID: c.ID, Text: c.Text, Checked: c.Checked, Revision: c.Revision}
	if c.Checked {
		by := assetAdder{ID: c.CheckedBy, Kind: c.CheckedByKind}
		if by.Kind == "agent" {
			by.ID, by.Name, _ = strings.Cut(c.CheckedBy, ":")
			if by.Name == "" {
				by.Name = agentLabel(by.ID, h.agentStatuses())
			}
		} else {
			by.Name = h.PersonName(by.ID)
		}
		line.CheckedBy = &by
		line.CheckedAt = &c.CheckedAt
	}
	return line
}

func (h *Handler) criteriaFields(lines []restjobs.Criterion) criteriaFields {
	fields := criteriaFields{Summary: restjobs.SummarizeCriteria(lines)}
	for _, line := range lines {
		fields.Criteria = append(fields.Criteria, h.criterionLine(line))
	}
	return fields
}

func (h *Handler) changeCriterion(c routeCall) {
	w, r, id := c.w, c.r, c.params["id"]
	person := h.viewer(r, c.caller)
	store, ok := h.threadWriter(w, person)
	if !ok {
		return
	}
	if ticket, err := person.OwnThread(id); err != nil {
		h.writeManagerError(w, err)
		return
	} else if ticket.Thread.GitHub != nil {
		writeError(w, 409, "github_owned", "Edit success criteria on GitHub.")
		return
	}
	change := restjobs.CriterionChange{ID: c.params["cid"]}
	if agent, ok := actingAgent(r); ok {
		// Keep the display name even if the connected key goes away.
		change.Agent = "connected-" + agent.ID + ":" + agent.Name
	}
	status := http.StatusOK
	if r.Method == http.MethodDelete {
		if !bodyless(r) {
			h.writeManagerError(w, restjobs.ErrInvalidInput)
			return
		}
		change.Delete = true
	} else {
		fields := []string{"above", "below"}
		move := strings.HasSuffix(r.URL.Path, "/position") && change.ID != ""
		if r.Method == http.MethodPost {
			fields = append(fields, "text")
			status = http.StatusCreated
		} else if !move {
			fields = []string{"text", "checked"}
			if change.Revision, ok = scheduleIfMatch(w, r); !ok {
				return
			}
		}
		var raw map[string]json.RawMessage
		if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, fields, &raw) {
			return
		}
		for name, value := range raw {
			var target any
			switch name {
			case "text":
				target = &change.Text
			case "checked":
				target = &change.Checked
			case "above":
				target = &change.Above
			case "below":
				target = &change.Below
			}
			if string(value) == "null" || json.Unmarshal(value, target) != nil || name == "above" && change.Above == "" || name == "below" && change.Below == "" {
				h.writeManagerError(w, restjobs.ErrInvalidInput)
				return
			}
		}
		if move && change.Above == "" && change.Below == "" {
			h.writeManagerError(w, restjobs.ErrInvalidInput)
			return
		}
	}
	line, err := store.ChangeCriterionAs(id, c.caller.ID, c.caller.Role == "operator", change)
	if errors.Is(err, restjobs.ErrCriterionConflict) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": errorDTO{Code: "revision_conflict", Message: "This criterion changed. Read it again."}, "current": h.criterionLine(line)})
		return
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if change.Delete || change.Checked != nil && *change.Checked {
		select {
		case h.reviewWake <- id:
		default:
		}
	}
	if change.Delete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, status, h.criterionLine(line))
}
