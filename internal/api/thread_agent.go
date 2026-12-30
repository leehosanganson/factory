package restapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// ticketInput is what POST /v1/threads adds for a Thread created without a run.
type ticketInput struct {
	backlog bool
	owner   string
}

// ticketFields reads "start", "backlog" and "owner" from a Thread creation body. It returns nil for a
// Thread created with a run, the default, and writes the error itself when the body is invalid.
// A ticket takes a task, a repository and an optional owner; it never names an agent, since
// assigning one is what starts the first Job.
func (h *Handler) ticketFields(w http.ResponseWriter, r *http.Request, person viewer, fields map[string]json.RawMessage) (*ticketInput, bool) {
	start := true
	if raw, ok := fields["start"]; ok {
		if string(raw) == "null" || json.Unmarshal(raw, &start) != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "Start must be true or false.")
			return nil, false
		}
	}
	var backlog bool
	if raw, ok := fields["backlog"]; ok && (start || string(raw) == "null" || json.Unmarshal(raw, &backlog) != nil) {
		writeError(w, 400, "invalid_request", "Backlog must be true or false with start false.")
		return nil, false
	}
	_, hasOwner := fields["owner"]
	if start {
		if hasOwner {
			writeError(w, http.StatusBadRequest, "invalid_request", "Owner can be set only on a Thread created with start false.")
			return nil, false
		}
		return nil, true
	}
	if raw, ok := fields["agent"]; ok {
		var agent string
		if json.Unmarshal(raw, &agent) != nil || agent != "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "A Thread created with start false cannot name an agent; assign one with PUT /v1/threads/{id}/agent.")
			return nil, false
		}
	}
	if _, ok := fields["sources"]; ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "A Thread created with start false takes only repository, task, criteria, backlog and owner.")
		return nil, false
	}
	if _, ok := fields["web_research"]; ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "A Thread created with start false takes only repository, task, criteria, backlog and owner.")
		return nil, false
	}
	input := &ticketInput{backlog: backlog}
	var alias string
	_ = json.Unmarshal(fields["repository"], &alias) // The caller refuses a bad project after the owner.
	if alias = strings.TrimSpace(alias); !person.CanOpen(alias) {
		alias = "" // The answer about the owner must not tell that the project exists.
	}
	if hasOwner {
		if json.Unmarshal(fields["owner"], &input.owner) != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return nil, false
		}
		if input.owner != "" && !h.assignableOwner(r, input.owner, alias) {
			writeError(w, http.StatusBadRequest, "invalid_owner", "Owner must be an active person on this server, or empty to clear the owner.")
			return nil, false
		}
	}
	return input, true
}

type ticketLinksDTO struct {
	Self string `json:"self"`
}

// createTicket creates a todo Thread with no Job. The response has the shape of a Thread
// created with a run, with a null job.
func (h *Handler) createTicket(w http.ResponseWriter, r *http.Request, store threadWriter, key string, caller restserver.Principal, ticket restjobs.Ticket) {
	snapshot, replayed, err := store.CreateTicketAs(key, caller.ID, ticket)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if isDashboardOperator(r) || isDashboardSubmitter(r) {
		writeJSON(w, http.StatusAccepted, dashboardThreadCreateResponse{Thread: h.projectDashboardThread(snapshot, caller.ID), Replayed: replayed})
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		Thread   restjobs.Thread    `json:"thread"`
		Job      *restjobs.Snapshot `json:"job"`
		Replayed bool               `json:"replayed"`
		Links    ticketLinksDTO     `json:"links"`
	}{snapshot.Thread, nil, replayed, ticketLinksDTO{Self: "/v1/threads/" + snapshot.Thread.ID}})
}

// threadAgentInput requires the agent key; an empty string clears the agent.
type threadAgentInput struct {
	Agent        *string         `json:"agent"`
	Start        json.RawMessage `json:"start"`
	IssueVersion string          `json:"issue_version,omitempty"`
}

type threadAgentResponse struct {
	StartPending bool                    `json:"start_pending"`
	Thread       dashboardThreadResponse `json:"thread"`
	// Job is the run this assignment started, or null when it only set the agent.
	Job      *dashboardThreadJobResponse `json:"job"`
	Replayed bool                        `json:"replayed"`
}

// An assignment can wait for an offline Worker's last reported project.
func (h *Handler) assignmentAllowed(alias string) bool {
	allowed, _ := h.assignmentProject(alias)
	return allowed
}

// assignmentProject also says whether that answer is certain. Folder reports are not saved, so after a restart a project
// that nobody named yet may be on a computer that has not reported. It is gone only when it was there since the restart
// and no report has it any more.
func (h *Handler) assignmentProject(alias string) (allowed, certain bool) {
	return h.assignmentIn(context.Background(), alias)
}

func (h *Handler) assignmentIn(ctx context.Context, alias string) (allowed, certain bool) {
	allowed, folder, err := h.repositoryAdmission(ctx, alias)
	if err != nil {
		return false, !errors.Is(err, errLocationUnknown)
	}
	if allowed {
		h.folders.met(alias)
		return true, true
	}
	if !folder {
		return false, true
	}
	return h.folders.find(h.folderWorkers(), alias)
}

// assignThreadAgent sets a Thread's agent: a configured agent name, "automatic", or empty to
// clear it. The submitter, the current owner, or an operator may set it; anyone else gets 404.
// Unless start is false, on an idle open Thread setting an agent starts work as the caller with the original task.
// During work or a question this selects the next agent. Clearing it never stops a Job.
func (h *Handler) assignThreadAgent(w http.ResponseWriter, r *http.Request, threadID string, caller restserver.Principal) {
	threadStore, ok := h.threadWriter(w, h.viewer(r, caller))
	if !ok {
		return
	}
	keyValues := r.Header.Values("Idempotency-Key")
	if len(keyValues) > 1 || len(keyValues) == 1 && strings.TrimSpace(keyValues[0]) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	key := ""
	if len(keyValues) == 1 {
		key = keyValues[0]
	}
	contentTypes := r.Header.Values("Content-Type")
	if len(contentTypes) != 1 {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return
	}
	if mediaType, _, err := mime.ParseMediaType(contentTypes[0]); err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(h.config.MaxRequestBodyBytes)))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Request body is too large.")
		} else {
			writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		}
		return
	}
	if !utf8.Valid(body) || validateJSONShape(body) != nil {
		writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		return
	}
	var input threadAgentInput
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || input.Agent == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	start := true
	if input.Start != nil {
		if _, byAgent := actingAgent(r); byAgent {
			writeAgentRefusal(w, "Only a person can choose whether to start work.")
			return
		}
		if string(input.Start) == "null" || json.Unmarshal(input.Start, &start) != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "Start must be true or false.")
			return
		}
	}
	agent := *input.Agent
	if agent != "" && agent != restjobs.AgentAutomatic {
		if !restjobs.ValidAgentName(agent) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		if message := h.agentChoiceError(agent); message != "" {
			writeError(w, http.StatusBadRequest, "invalid_request", message)
			return
		}
	}
	if agent != "" {
		current, err := h.viewer(r, caller).OwnThread(threadID)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		if old := current.Thread.GitHub; start && old != nil {
			if input.IssueVersion != old.Version {
				writeError(w, 409, "issue_changed", "Open the latest report before starting.")
				return
			}
			if _, agentCall := actingAgent(r); agentCall || !h.refreshIssue(r.Context(), current, true) {
				writeError(w, 409, "issue_unavailable", "Check the issue on GitHub before starting.")
				return
			}
			fresh, err := h.viewer(r, caller).OwnThread(threadID)
			if err != nil {
				h.writeManagerError(w, err)
				return
			}
			if fresh.Thread.GitHub.State != "open" || fresh.Thread.GitHub.Version != old.Version {
				writeError(w, 409, "issue_changed", "Issue changed. Open the ticket again.")
				return
			}
		}
		if current.Thread.CompletedAt == nil {
			if allowed, _ := h.assignmentIn(r.Context(), restjobs.ThreadRepository(current)); !allowed {
				writeError(w, http.StatusBadRequest, "invalid_request", "You cannot start an agent in this project.")
				return
			}
		}
	}
	result, err := threadStore.AssignThreadAgentAs(threadID, key, caller.ID, caller.Role == "operator", agent, start, input.IssueVersion)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	fields, err := h.viewer(r, caller).blockerFields(r.Context(), []string{threadID})
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	result.Thread.Thread.BlockerFields = fields[threadID]
	response := threadAgentResponse{StartPending: fields[threadID].StartPending, Thread: h.projectDashboardThread(result.Thread, caller.ID), Replayed: result.Replayed}
	if result.Job != nil {
		job := projectDashboardThreadJob(*result.Job)
		response.Job = &job
	}
	writeJSON(w, http.StatusOK, response)
}
