package restapi

import (
	"bytes"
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
	owner string
}

// ticketFields reads "start" and "owner" from a Thread creation body. It returns nil for a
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
		writeError(w, http.StatusBadRequest, "invalid_request", "A Thread created with start false takes only repository, task and owner.")
		return nil, false
	}
	if _, ok := fields["web_research"]; ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "A Thread created with start false takes only repository, task and owner.")
		return nil, false
	}
	input := &ticketInput{}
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
			writeError(w, http.StatusBadRequest, "invalid_owner", "Owner must be an enabled teammate or admin on this server, or empty to clear the owner.")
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
	Agent *string `json:"agent"`
}

type threadAgentResponse struct {
	Thread dashboardThreadResponse `json:"thread"`
	// Job is the first Job this assignment started, or null when it only set the agent.
	Job      *dashboardThreadJobResponse `json:"job"`
	Replayed bool                        `json:"replayed"`
}

// assignThreadAgent sets a Thread's agent: a configured agent name, "automatic", or empty to
// clear it. The submitter, the current owner, or an operator may set it; anyone else gets 404.
// On a todo Thread, setting an agent starts the first Job, as the caller, with the ticket's task. On a Thread
// with Jobs it only pins the agent that later follow-ups use, and clearing it never stops a Job.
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
		if status := h.agentStatuses()[agent]; !status.Ready && !(status.Returning && h.AcceptsWork()) {
			writeError(w, http.StatusConflict, "agent_not_ready", "That agent is not ready. Check it in Settings, or choose another agent.")
			return
		}
	}
	if agent != "" {
		// Only a todo Thread starts a Job; pinning or clearing an agent needs no Worker or project.
		current, err := h.viewer(r, caller).OwnThread(threadID)
		starts := err == nil && len(current.Jobs) == 0 && current.Thread.CompletedAt == nil
		if starts && !h.repositoryAllowed(current.Thread.Repository) {
			writeError(w, http.StatusBadRequest, "invalid_request", "You cannot start an agent in this project.")
			return
		}
		if starts && !h.AcceptsWork() {
			writeError(w, http.StatusConflict, "agent_not_ready", "No agent is ready to start this request. Configure and validate Worker credentials first.")
			return
		}
	}
	result, err := threadStore.AssignThreadAgentAs(threadID, key, caller.ID, caller.Role == "operator", agent)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	response := threadAgentResponse{Thread: h.projectDashboardThread(result.Thread, caller.ID), Replayed: result.Replayed}
	if result.Job != nil {
		job := projectDashboardThreadJob(*result.Job)
		response.Job = &job
	}
	writeJSON(w, http.StatusOK, response)
}
