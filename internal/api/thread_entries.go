package restapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// threadEntriesPath is the only Thread sub-route that accepts a query string.
const threadEntriesPath = "/v1/threads/{id}/entries"

// IsEntriesPath reports whether path is a Thread's entries.
func IsEntriesPath(path string) bool {
	_, ok := matchPath(threadEntriesPath, path)
	return ok
}

type commentLimiter struct {
	mu    sync.Mutex
	times map[string][]time.Time
}

func (l *commentLimiter) allow(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.times == nil {
		l.times = make(map[string][]time.Time)
	}
	now := time.Now()
	times := l.times[id]
	for len(times) > 0 && now.Sub(times[0]) >= time.Minute {
		times = times[1:]
	}
	if len(times) >= 20 {
		return false
	}
	l.times[id] = append(times, now)
	return true
}

// mentionDirectory lists who a comment on a ticket can name. Someone who may not open the ticket is left out, also its
// submitter or owner, so their typed name stays text like one that does not exist.
func (h *Handler) mentionDirectory(r *http.Request, thread restjobs.ThreadSnapshot, policy *restjobs.ReplyPolicy) restjobs.MentionDirectory {
	directory, _ := h.mentionCandidates(r, thread, policy)
	return directory
}

func (h *Handler) mentionCandidates(r *http.Request, thread restjobs.ThreadSnapshot, policy *restjobs.ReplyPolicy) (restjobs.MentionDirectory, []restjobs.Mention) {
	var directory restjobs.MentionDirectory
	var unavailable []restjobs.Mention
	for _, p := range h.people() {
		if policy != nil {
			if policy.Names == nil {
				policy.Names = make(map[string]string)
			}
			policy.Names[p.ID] = h.PersonName(p.ID)
		}
		person := h.viewer(r, restserver.Principal{ID: p.ID, Role: p.Role})
		if p.Enabled && person.opensThread(thread) {
			directory = append(directory, restjobs.MentionCandidate{Mention: restjobs.Mention{Kind: "person", ID: p.ID, Name: h.PersonName(p.ID)}, RequiresMembership: !person.ReadsProject(restjobs.ThreadRepository(thread))})
		}
	}
	for _, a := range h.AgentChoices() {
		// Keep a manually typed mention if readiness changed after selection.
		if policy != nil && a.Ready && a.supportsReply {
			policy.ReadyAgents = append(policy.ReadyAgents, a.Name)
		}
		agent := restjobs.Mention{Kind: "agent", ID: a.Name, Name: a.Label}
		if a.Ready || policy != nil {
			directory = append(directory, restjobs.MentionCandidate{Mention: agent})
		} else {
			unavailable = append(unavailable, agent)
		}
	}
	return directory, unavailable
}

func (h *Handler) discussion(w http.ResponseWriter, r *http.Request, id, resource string, caller restserver.Principal, planComment string) {
	person := h.viewer(r, caller)
	store, ok := h.discussionWriter(w, person)
	if !ok {
		return
	}
	snapshot, err := person.Discussion(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	holds := restjobs.HoldsThread(caller.ID, snapshot.Thread.Submitter, snapshot.Thread.Owner)
	repository := restjobs.ThreadRepository(snapshot)
	requireHolder := !person.ReadsProject(repository)
	if resource == "entries" {
		comments, replies, err := person.Entries(r.Context(), snapshot)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		entries := timeline(snapshot, comments, replies, caller.ID)
		h.nameEntries(entries)
		var choices, unavailable []restjobs.Mention
		if r.URL.Query().Get("after") == "" {
			var directory restjobs.MentionDirectory
			directory, unavailable = h.mentionCandidates(r, snapshot, nil)
			choices = directory.Visible(snapshot.Thread)
		}
		var steerable string
		if holds && snapshot.Thread.CompletedAt == nil {
			for _, job := range snapshot.Jobs {
				if job.Status == restjobs.StatusRunning && seesWholeJob(snapshot.Thread, job, caller.ID) {
					steerable = job.ID
					break
				}
			}
		}
		var steerableNow bool
		if steerable != "" {
			if steerableNow, err = store.LiveSteerReady(r.Context(), steerable); err != nil {
				h.writeManagerError(w, err)
				return
			}
		}
		writeTimeline(w, r, entries, choices, unavailable, steerable, steerableNow)
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || reservedCommentKey(keys[0]) || r.URL.RawQuery != "" {
		writeError(w, 400, "invalid_request", "A single Idempotency-Key is required.")
		return
	}
	var input struct {
		Body         string          `json:"body"`
		SteerJobID   json.RawMessage `json:"steer_job_id"`
		Stop         json.RawMessage `json:"stop"`
		Start        *bool           `json:"start"`
		ReplyOnly    bool            `json:"reply_only"`
		IssueVersion string          `json:"issue_version"`
	}
	if resource == "plan" {
		input.Body = planComment
	} else if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"body", "steer_job_id", "stop", "start", "reply_only", "issue_version"}, &input) {
		return
	}
	comment := restjobs.Comment{ThreadID: id, Author: caller.ID, Key: keys[0], Body: input.Body, RequireHolder: requireHolder || resource == "plan", RequireRun: resource == "plan"}
	if agent, ok := actingAgent(r); ok {
		if input.SteerJobID != nil || input.Stop != nil {
			writeAgentRefusal(w, "A connected agent can comment, or stop a run, but not steer one.")
			return
		}
		comment.Via = agent.Name
		comment.NoStart = true // unless it says so
	}
	if input.ReplyOnly && (input.Start != nil || input.SteerJobID != nil || comment.Via != "") {
		writeError(w, 400, "invalid_request", "Only a person's ordinary comment can request just a reply.")
		return
	}
	if input.Start != nil {
		if input.SteerJobID != nil {
			writeError(w, 400, "invalid_request", "A note to a running Job cannot say start.")
			return
		}
		comment.NoStart = !*input.Start
	}
	if input.Stop != nil && (input.SteerJobID == nil || string(input.Stop) == "null" || json.Unmarshal(input.Stop, &comment.Stop) != nil) {
		writeError(w, 400, "invalid_request", "Specify a Job and a boolean stop value.")
		return
	}
	if input.SteerJobID != nil {
		if json.Unmarshal(input.SteerJobID, &comment.SteerJobID) != nil || comment.SteerJobID == "" {
			writeError(w, 400, "invalid_request", "Specify a running Job to steer.")
			return
		}
		if !holds {
			for _, job := range snapshot.Jobs {
				if job.ID == comment.SteerJobID && job.Submitter == caller.ID && caller.Role != "operator" {
					h.writeManagerError(w, restjobs.ErrNotFound)
					return
				}
			}
			writeError(w, 403, "forbidden", "Only the submitter or current owner can steer this request.")
			return
		}
		comment.RequireHolder = true
		for _, job := range snapshot.Jobs {
			if job.ID == comment.SteerJobID && !seesWholeJob(snapshot.Thread, job, caller.ID) {
				writeError(w, 403, "forbidden", "Only the person who started this run, or the submitter, can steer or stop it.")
				return
			}
		}
	}
	if !h.commentRate.allow(caller.ID) {
		w.Header().Set("Retry-After", "60")
		writeError(w, 429, "rate_limited", "Try again in a minute.")
		return
	}
	accepts := h.AcceptsWork()
	ready := (comment.SteerJobID == "" || comment.Stop) && accepts
	if ready {
		allowed, _, err := h.repositoryAdmission(r.Context(), repository)
		if errors.Is(err, errLocationUnknown) {
			writePageAnswer(w, nil, err)
			return
		}
		ready = allowed
	}
	if strings.Contains(input.Body, "@") {
		if ready && !comment.Stop && !comment.NoStart {
			comment.Reply = &restjobs.ReplyPolicy{Repository: repository}
		}
		comment.Directory = h.mentionDirectory(r, snapshot, comment.Reply)
	}
	// Keep the reply policy above, but never fall back to a run if the mention no longer resolves.
	if input.ReplyOnly {
		comment.NoStart = true
	}
	if holds && (comment.SteerJobID == "" || comment.Stop) {
		comment.Agent = h.inheritedAgent(id, person)
		comment.CanStart = ready
	}
	if snapshot.Thread.GitHub != nil && comment.ReachesAgent(snapshot) {
		version, ok := h.issueReview(w, r, person, snapshot, input.IssueVersion)
		if !ok {
			return
		}
		comment.IssueVersion = version
	}
	entry, err := store.AddComment(r.Context(), comment)
	if errors.Is(err, restjobs.ErrInvalidTransition) && comment.SteerJobID != "" {
		writeError(w, 409, "not_running", "This run has ended. Refresh the request.")
		return
	}
	if comment.RequireRun && errors.Is(err, restjobs.ErrInvalidTransition) {
		writeError(w, 409, "cannot_start", "This plan is already running or no longer open.")
		return
	}
	if errors.Is(err, restjobs.ErrCannotStart) && !accepts {
		writeError(w, http.StatusServiceUnavailable, "agent_unavailable", "No agent is available right now. Nothing was sent. Try again in a minute.")
		return
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	entry.AuthorName = h.PersonName(entry.Author)
	writeJSON(w, 200, struct {
		Entry           restjobs.ThreadEntry `json:"entry"`
		StartedJobID    string               `json:"started_job_id,omitempty"`
		AlreadyFinished bool                 `json:"already_finished,omitempty"`
	}{entry, entry.JobID, entry.AlreadyFinished})
}

// Only echo the dashboard's random identifier to its author. Never publish arbitrary admission keys.
var commentClientID = regexp.MustCompile(`^comment:([0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})$`)

func canReadReply(thread restjobs.Thread, job restjobs.Snapshot, callerID string) bool {
	return job.Status == restjobs.StatusSucceeded || job.Status == restjobs.StatusFailed && seesWholeJob(thread, job, callerID)
}

// timeline is the Thread's discussion for callerID. Only holders see the first request's text, and only whoever sees
// a whole Job sees its agent's name. ThreadLinks in the stores follows the same rules for its texts.
func timeline(snapshot restjobs.ThreadSnapshot, comments []restjobs.ThreadEntry, replies []restjobs.ThreadReply, callerID string) []restjobs.ThreadEntry {
	holds := restjobs.HoldsThread(callerID, snapshot.Thread.Submitter, snapshot.Thread.Owner)
	entries := make([]restjobs.ThreadEntry, 0, len(comments)+len(replies)+3*len(snapshot.Jobs))
	entries = append(entries, comments...)
	linked := make(map[string]bool)
	for i, entry := range comments {
		linked[entry.JobID] = true
		if entry.Author == callerID {
			if match := commentClientID.FindStringSubmatch(entry.Key); match != nil {
				entries[i].ClientID = match[1]
			}
		}
	}
	// The ID survives state changes so cursors remain valid. A finished reply
	// moves to when it finished.
	for _, reply := range replies {
		entry := restjobs.ThreadEntry{
			ID: "reply:" + reply.JobID, Kind: "agent_reply", CreatedAt: reply.At,
			AuthorKind: "agent", Author: reply.Agent, AuthorName: reply.AgentName,
			ReplyState: reply.State, ReplyTo: reply.TriggerEntryID, RequestedBy: reply.RequestedBy,
			Delivery: "none", Mentions: []restjobs.Mention{},
		}
		switch reply.State {
		case restjobs.ReplyDone:
			entry.Body = reply.Text
		case restjobs.ReplyFailed:
			entry.Body = "Couldn't reply."
		}
		entries = append(entries, entry)
	}
	// Memory replies can come from a map. Give simultaneous replies a stable tie order.
	replyRows := entries[len(comments):]
	sort.Slice(replyRows, func(i, j int) bool { return replyRows[i].ID < replyRows[j].ID })
	for index, job := range snapshot.Jobs {
		agent := job.ClaimedAgent
		if agent == "" {
			agent = job.Request.Agent
		}
		if !seesWholeJob(snapshot.Thread, job, callerID) {
			agent = ""
		}
		add := func(kind, body string, at time.Time) {
			entry := restjobs.ThreadEntry{ID: job.ID + ":" + kind, Kind: kind, JobID: job.ID, Body: body, AuthorKind: "agent", Author: agent, CreatedAt: at, Delivery: "none", Mentions: []restjobs.Mention{}}
			if kind == "request" {
				entry.AuthorKind = "person"
				if holds || job.Submitter == snapshot.Thread.Submitter {
					entry.Author = job.Submitter
				}
			}
			if kind == "status" {
				entry.ID += ":" + body
			}
			entries = append(entries, entry)
		}
		if job.TaskRun() {
			// Nobody wrote these instructions: the run's details keep them. The first run still brings the ticket's own text.
			if holds && index == 0 && snapshot.Thread.Task != "" {
				add("request", snapshot.Thread.Task, job.CreatedAt)
				entries[len(entries)-1].Author = snapshot.Thread.Submitter
			}
		} else if (holds || index > 0) && !linked[job.ID] {
			add("request", job.Request.Task, job.CreatedAt)
		}
		add("status", "queued", job.CreatedAt)
		if job.Status == restjobs.StatusQueued {
			continue
		}
		if job.Status.Terminal() && job.Verification != nil {
			reply, report := ticketReply(job), job.Verification.Report
			if !canReadReply(snapshot.Thread, job, callerID) {
				reply, report = "", nil
			}
			asks := job.Asked() && report != nil && report.State == restjobs.ReportNeedsYou
			if reply == "" && report != nil && !asks {
				reply = report.Words()
			}
			if reply != "" {
				add("result", reply, job.UpdatedAt)
				if !asks {
					entries[len(entries)-1].Report = report
				}
			}
			if job.Asked() {
				asked := job.Verification.AwaitingAnswer
				add("question", asked.Question, job.UpdatedAt)
				entries[len(entries)-1].Factory = asked.Factory
				if asks {
					entries[len(entries)-1].Report = report
				}
			}
		}
		status := string(job.Status)
		switch job.Status {
		case restjobs.StatusSucceeded:
			status = "done"
		case restjobs.StatusCanceled:
			status = "stopped"
		}
		add("status", status, job.UpdatedAt)
	}
	// Ties retain comment sequence, then replies, then Job position and event order.
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].CreatedAt.Before(entries[j].CreatedAt) })
	return entries
}

func (h *Handler) nameEntries(entries []restjobs.ThreadEntry) {
	statuses := h.agentStatuses()
	for i := range entries {
		if entries[i].Kind == "agent_reply" {
			entries[i].RequestedByName = h.PersonName(entries[i].RequestedBy)
		} else if entries[i].AuthorKind == "agent" {
			entries[i].AuthorName = agentLabel(entries[i].Author, statuses)
		} else if entries[i].AuthorKind == "person" {
			entries[i].AuthorName = h.PersonName(entries[i].Author)
		}
	}
}

func writeTimeline(w http.ResponseWriter, r *http.Request, entries []restjobs.ThreadEntry, choices, unavailable []restjobs.Mention, steerable string, steerableNow bool) {
	invalid := func() { writeError(w, 400, "invalid_request", "Invalid timeline cursor or limit.") }
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		invalid()
		return
	}
	limit := 50
	for key, values := range query {
		if len(values) != 1 || values[0] == "" {
			invalid()
			return
		}
		switch key {
		case "limit":
			limit, err = strconv.Atoi(values[0])
			if err != nil || limit < 1 || limit > 100 {
				invalid()
				return
			}
		case "after":
			for len(entries) > 0 && entries[0].ID != values[0] {
				entries = entries[1:]
			}
			if len(entries) == 0 {
				invalid()
				return
			}
			entries = entries[1:]
		default:
			invalid()
			return
		}
	}
	more := len(entries) > limit
	next := ""
	if more {
		entries = entries[:limit]
		next = entries[limit-1].ID
	}
	writeJSON(w, 200, struct {
		Entries           []restjobs.ThreadEntry `json:"entries"`
		HasMore           bool                   `json:"has_more"`
		NextCursor        string                 `json:"next_cursor"`
		MentionChoices    []restjobs.Mention     `json:"mention_choices,omitempty"`
		UnavailableAgents []restjobs.Mention     `json:"unavailable_agents,omitempty"`
		SteerableJobID    string                 `json:"steerable_job_id,omitempty"`
		SteerableNow      bool                   `json:"steerable_now,omitempty"`
	}{entries, more, next, choices, unavailable, steerable, steerableNow})
}
