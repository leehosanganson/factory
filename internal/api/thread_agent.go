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

// ticketInput describes a ticket created without a direct run.
type ticketInput struct {
	tasks      []restjobs.InitialTask
	startTasks bool
	backlog    bool
	owner      string
}

// ticketFields returns nil for a direct run. A list starts through the ticket store instead.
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
	rawTasks, planned := fields["tasks"]
	if planned && (hasOwner || fields["agent"] != nil || fields["start"] == nil || fields["no_publish"] != nil || fields["sources"] != nil || fields["web_research"] != nil || person.connectedAgent) {
		h.writeManagerError(w, restjobs.ErrInvalidInput)
		return nil, false
	}
	if start && !planned {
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
	if planned {
		var ok bool
		input.tasks, ok = h.initialTasks(w, r, rawTasks, restjobs.Thread{Repository: alias, Submitter: person.caller.ID})
		if !ok {
			return nil, false
		}
		input.startTasks = start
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

// A task run belongs to its task, not the direct job field of this response.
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

func (h *Handler) noPublishUnavailable(r *http.Request, project string) bool {
	inDB, err := h.isDatabaseNotebook(r.Context(), project)
	return inDB || err != nil || h.notebookResult(restjobs.Snapshot{Request: restjobs.Request{Repository: project}})
}

// threadAgentInput requires the agent key; an empty string clears the agent.
type threadAgentInput struct {
	NoPublish json.RawMessage           `json:"no_publish"`
	Shown     *restjobs.ShownAssignment `json:"shown"`
	Chosen    *bool                     `json:"chosen"`
	Step      *struct {
		Job      string `json:"job_id"`
		Kind     string `json:"kind"`
		Previous string `json:"previous"`
		Action   string `json:"action"`
	} `json:"step"`
	Owner        json.RawMessage `json:"owner"`
	Checker      json.RawMessage `json:"checker"`
	Feedback     string          `json:"feedback"`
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
// that nobody named yet may be on compute that has not reported. It is gone only when it was there since the restart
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
// A person may replace or skip a queued turn only by identifying it. Ordinary
// choices can set the agent and owner together without starting a run.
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
	if err := decoder.Decode(&input); err != nil || input.Agent == nil || input.Feedback != "" && input.Checker == nil || input.Chosen != nil && (input.Owner == nil || input.Shown == nil || string(input.Start) != "false") {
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
	var noPublish bool
	if input.NoPublish != nil && (string(input.NoPublish) == "null" || json.Unmarshal(input.NoPublish, &noPublish) != nil || noPublish && (!start || *input.Agent == "" || input.Checker != nil || input.Step != nil || input.Owner != nil)) {
		writeError(w, 400, "invalid_request", "Use no_publish only to start one agent without a check.")
		return
	}
	var review []string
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
	// Ending a GitHub wait does not start work, even if the project is offline.
	if agent != "" || input.Step != nil && input.Step.Kind != "github" {
		current, err := h.viewer(r, caller).OwnThread(threadID)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		if noPublish && h.noPublishUnavailable(r, restjobs.ThreadRepository(current)) {
			writeError(w, 400, "invalid_request", "Use no_publish only on a code project.")
			return
		}
		if current.Thread.CompletedAt == nil {
			if allowed, _ := h.assignmentIn(r.Context(), restjobs.ThreadRepository(current)); !allowed {
				writeError(w, http.StatusBadRequest, "invalid_request", "You cannot start an agent in this project.")
				return
			}
		}
		if start {
			version, ok := h.issueReview(w, r, h.viewer(r, caller), current, input.IssueVersion)
			if !ok {
				return
			}
			if version != "" {
				review = []string{version}
			}
		}
	}
	input.Shown = input.Shown.WithIssueReview(review...)
	var result restjobs.AgentAssignment
	_, byAgent := actingAgent(r)
	if byAgent && (input.Owner != nil || input.Step != nil || input.Shown != nil && input.Shown.Step != "") {
		err = restjobs.ErrStepActive
	} else if input.Owner != nil {
		current, readErr := h.viewer(r, caller).OwnThread(threadID)
		if readErr != nil {
			h.writeManagerError(w, readErr)
			return
		}
		var owner string
		if input.Checker != nil || input.Step != nil || string(input.Owner) == "null" || json.Unmarshal(input.Owner, &owner) != nil || agent != "" && start || input.Chosen != nil && !*input.Chosen && owner != "" {
			writeError(w, 400, "invalid_request", "Choose a person for this ticket.")
			return
		}
		if owner != "" {
			person, enabled := h.enabledPerson(owner)
			if !enabled || !h.viewer(r, person).opensThread(current) {
				writeError(w, 400, "invalid_request", "Choose a person who can open this ticket.")
				return
			}
		}
		if input.Shown == nil {
			err = restjobs.ErrInvalidTransition
		} else {
			choice := restjobs.OwnerChoice{Owner: owner, Chosen: input.Chosen == nil || *input.Chosen}
			result, err = threadStore.AssignTicketAs(threadID, key, caller.ID, caller.Role == "operator", agent, start, restjobs.AssignmentChange{Shown: input.Shown, Owner: &choice, Restore: input.Chosen != nil})
		}
	} else if step := input.Step; step != nil {
		assign := step.Action == "assign"
		if input.Checker != nil || input.Start != nil || key != "" || step.Job == "" || step.Kind != "build" && step.Kind != "check" && step.Kind != "github" || !assign && step.Action != "skip" && step.Action != "take" || assign != (agent != "") || agent == restjobs.AgentAutomatic {
			writeError(w, http.StatusBadRequest, "invalid_request", "Choose an agent, skip the step or take it yourself.")
			return
		}
		if step.Action == "take" {
			agent = restjobs.OwnerStep
		} else if step.Action == "skip" {
			agent = restjobs.SkipStep
		}
		result, err = threadStore.ChangeTicketStep(r.Context(), threadID, caller.ID, caller.Role == "operator", step.Job, step.Kind, step.Previous, agent, input.Shown)
	} else if input.Checker != nil {
		if byAgent {
			writeAgentRefusal(w, "Only a person can start ticket steps.")
			return
		}
		if key == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Starting a pair requires an Idempotency-Key header.")
			return
		}
		var checker string
		if !start || json.Unmarshal(input.Checker, &checker) != nil || checker == "" || !restjobs.ValidAgentName(checker) || checker == agent || agent == "" || checker == restjobs.AgentAutomatic || agent == restjobs.AgentAutomatic || h.agentChoiceError(checker) != "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Choose two different agents.")
			return
		}
		result, err = threadStore.StartTicketSteps(threadID, key, caller.ID, caller.Role == "operator", agent, checker, input.Feedback, input.Shown)
		if errors.Is(err, restjobs.ErrCheckCriteria) {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	} else {
		result, err = threadStore.AssignTicketAs(threadID, key, caller.ID, caller.Role == "operator", agent, start, restjobs.AssignmentChange{Shown: input.Shown, NoPublish: noPublish})
	}
	switch {
	case errors.Is(err, restjobs.ErrStepActive) && byAgent:
		writeAgentRefusal(w, "Only a person can change ticket steps.")
		return
	case errors.Is(err, restjobs.ErrStepRunning):
		writeError(w, http.StatusConflict, "step_running", err.Error())
		return
	case errors.Is(err, restjobs.ErrStepPartner):
		writeError(w, http.StatusConflict, "step_partner", err.Error())
		return
	case errors.Is(err, restjobs.ErrStepActive), errors.Is(err, restjobs.ErrInvalidTransition):
		writeError(w, http.StatusConflict, "step_changed", "The step changed. Refresh the ticket.")
		return
	case err != nil:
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
