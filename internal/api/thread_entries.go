package restapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// DiscussionRoute keeps the REST and browser allowlists in sync.
func DiscussionRoute(parts []string, method string) bool {
	return len(parts) == 2 && parts[0] != "" && (parts[1] == "entries" && method == http.MethodGet || parts[1] == "comments" && method == http.MethodPost)
}

// IsEntriesPath reports whether path is /v1/threads/{id}/entries, the only Thread
// sub-route that accepts a query string.
func IsEntriesPath(path string) bool {
	parts := strings.Split(strings.TrimPrefix(path, "/v1/threads/"), "/")
	return strings.HasPrefix(path, "/v1/threads/") && DiscussionRoute(parts, http.MethodGet)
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

func (h *Handler) mentionDirectory(repository string, policy *restjobs.ReplyPolicy) restjobs.MentionDirectory {
	var directory restjobs.MentionDirectory
	shared := h.canReadProject(restserver.Principal{Role: "submitter"}, repository)
	for _, p := range h.people() {
		if policy != nil {
			if policy.Names == nil {
				policy.Names = make(map[string]string)
			}
			policy.Names[p.ID] = h.PersonName(p.ID)
		}
		if p.Enabled && (p.Role == "submitter" || p.Role == "operator") {
			directory = append(directory, restjobs.MentionCandidate{Mention: restjobs.Mention{Kind: "person", ID: p.ID, Name: h.PersonName(p.ID)}, RequiresMembership: p.Role != "operator" && !shared})
		}
	}
	for _, a := range h.AgentChoices() {
		// Keep a manually typed mention if readiness changed after selection.
		if policy != nil && a.Ready && a.supportsReply {
			policy.ReadyAgents = append(policy.ReadyAgents, a.Name)
		}
		if a.Ready || policy != nil {
			directory = append(directory, restjobs.MentionCandidate{Mention: restjobs.Mention{Kind: "agent", ID: a.Name, Name: a.Label}})
		}
	}
	return directory
}

func (h *Handler) discussion(w http.ResponseWriter, r *http.Request, id, resource string, caller restserver.Principal) {
	method := http.MethodGet
	if resource == "comments" {
		method = http.MethodPost
	}
	if r.Method != method {
		methodNotAllowed(w, method)
		return
	}
	store, ok := h.manager.(interface {
		restjobs.ThreadStore
		restjobs.EntryStore
	})
	if !ok {
		writeError(w, 503, "thread_unavailable", "Thread operations are unavailable.")
		return
	}
	snapshot, err := store.GetThread(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	holds := restjobs.HoldsThread(caller.ID, snapshot.Thread.Submitter, snapshot.Thread.Owner)
	repository := restjobs.ThreadRepository(snapshot)
	requireHolder := caller.Role != "operator" && !h.canReadProject(caller, repository)
	if !holds && requireHolder {
		h.writeManagerError(w, restjobs.ErrNotFound)
		return
	}
	if resource == "entries" {
		comments, err := store.ThreadComments(r.Context(), id)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		replies, err := store.ThreadReplies(r.Context(), id)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		entries := timeline(snapshot, comments, replies, caller.ID)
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
		var choices []restjobs.Mention
		if r.URL.Query().Get("after") == "" {
			choices = h.mentionDirectory(repository, nil).Visible(snapshot.Thread)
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
		writeTimeline(w, r, entries, choices, steerable, steerableNow)
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || reservedCommentKey(keys[0]) || r.URL.RawQuery != "" {
		writeError(w, 400, "invalid_request", "A single Idempotency-Key is required.")
		return
	}
	var input struct {
		Body       string          `json:"body"`
		SteerJobID json.RawMessage `json:"steer_job_id"`
		Stop       json.RawMessage `json:"stop"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"body", "steer_job_id", "stop"}, &input) {
		return
	}
	comment := restjobs.Comment{ThreadID: id, Author: caller.ID, Key: keys[0], Body: input.Body, RequireHolder: requireHolder}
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
				writeError(w, 403, "forbidden", "Only the person who started this run, or the submitter, can steer it.")
				return
			}
			// Stopping follows the Stop action: the person who started the run, or an operator.
			if job.ID == comment.SteerJobID && comment.Stop && caller.Role != "operator" && job.Submitter != caller.ID {
				writeError(w, 403, "forbidden", "Only the person who started this run, or an admin, can stop it.")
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
	ready := (comment.SteerJobID == "" || comment.Stop) && accepts && h.repositoryAllowed(repository)
	if strings.Contains(input.Body, "@") {
		if ready && !comment.Stop {
			comment.Reply = &restjobs.ReplyPolicy{Repository: repository}
		}
		comment.Directory = h.mentionDirectory(repository, comment.Reply)
	}
	if holds && (comment.SteerJobID == "" || comment.Stop) {
		comment.Agent = h.inheritedAgent(store, id, caller)
		comment.CanStart = ready
	}
	entry, err := store.AddComment(r.Context(), comment)
	if errors.Is(err, restjobs.ErrInvalidTransition) && comment.SteerJobID != "" {
		writeError(w, 409, "not_running", "This run has ended. Refresh the request.")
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

// timeline is the Thread's discussion for callerID. Only holders see the first request's text, and only whoever sees
// a whole Job sees its agent's name.
func timeline(snapshot restjobs.ThreadSnapshot, comments []restjobs.ThreadEntry, replies []restjobs.ThreadReply, callerID string) []restjobs.ThreadEntry {
	holds := restjobs.HoldsThread(callerID, snapshot.Thread.Submitter, snapshot.Thread.Owner)
	entries := make([]restjobs.ThreadEntry, 0, len(comments)+len(replies)+3*len(snapshot.Jobs))
	entries = append(entries, comments...)
	linked := make(map[string]bool)
	for _, entry := range comments {
		linked[entry.JobID] = true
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
		if (holds || index > 0) && !linked[job.ID] {
			add("request", job.Request.Task, job.CreatedAt)
		}
		add("status", "queued", job.CreatedAt)
		if job.Status == restjobs.StatusQueued {
			continue
		}
		if job.Status.Terminal() && job.Verification != nil {
			if reply := shownReply(job.Verification); reply != "" && (job.Status == restjobs.StatusSucceeded || job.Status == restjobs.StatusFailed && seesWholeJob(snapshot.Thread, job, callerID)) {
				add("result", reply, job.UpdatedAt)
			}
			if job.AwaitingAnswer() {
				add("question", job.Verification.AwaitingAnswer.Question, job.UpdatedAt)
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

func writeTimeline(w http.ResponseWriter, r *http.Request, entries []restjobs.ThreadEntry, choices []restjobs.Mention, steerable string, steerableNow bool) {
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
		Entries        []restjobs.ThreadEntry `json:"entries"`
		HasMore        bool                   `json:"has_more"`
		NextCursor     string                 `json:"next_cursor"`
		MentionChoices []restjobs.Mention     `json:"mention_choices,omitempty"`
		SteerableJobID string                 `json:"steerable_job_id,omitempty"`
		SteerableNow   bool                   `json:"steerable_now,omitempty"`
	}{entries, more, next, choices, steerable, steerableNow})
}
