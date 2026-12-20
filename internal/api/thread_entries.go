package restapi

import (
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
	mine := snapshot.Thread.Submitter == caller.ID
	repository := restjobs.ThreadRepository(snapshot)
	if !mine && caller.ID != snapshot.Thread.Owner && caller.Role != "operator" && !h.canReadProject(caller, repository) {
		h.writeManagerError(w, restjobs.ErrNotFound)
		return
	}
	if resource == "entries" {
		comments, err := store.ThreadComments(r.Context(), id)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		entries := timeline(snapshot, comments, mine)
		names := make(map[string]string)
		for _, person := range h.people() {
			names[person.ID] = person.label()
		}
		for i := range entries {
			if entries[i].AuthorKind == "person" {
				entries[i].AuthorName = names[entries[i].Author]
			}
		}
		writeTimeline(w, r, entries)
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || r.URL.RawQuery != "" {
		writeError(w, 400, "invalid_request", "A single Idempotency-Key is required.")
		return
	}
	var input struct {
		Body string `json:"body"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"body"}, &input) {
		return
	}
	if !h.commentRate.allow(caller.ID) {
		w.Header().Set("Retry-After", "60")
		writeError(w, 429, "rate_limited", "Try again in a minute.")
		return
	}
	comment := restjobs.Comment{ThreadID: id, Author: caller.ID, Key: keys[0], Body: input.Body}
	if mine {
		comment.Agent = h.inheritedAgent(store, id, caller)
		comment.CanStart = h.executionReady() && h.repositoryAllowed(repository)
	}
	entry, err := store.AddComment(r.Context(), comment)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	entry.AuthorName = h.personName(entry.Author)
	writeJSON(w, 200, struct {
		Entry        restjobs.ThreadEntry `json:"entry"`
		StartedJobID string               `json:"started_job_id,omitempty"`
	}{entry, entry.JobID})
}

func timeline(snapshot restjobs.ThreadSnapshot, comments []restjobs.ThreadEntry, mine bool) []restjobs.ThreadEntry {
	entries := make([]restjobs.ThreadEntry, 0, len(comments)+3*len(snapshot.Jobs))
	entries = append(entries, comments...)
	linked := make(map[string]bool)
	for _, entry := range comments {
		linked[entry.JobID] = true
	}
	for index, job := range snapshot.Jobs {
		agent := job.ClaimedAgent
		if agent == "" {
			agent = job.Request.Agent
		}
		if !mine {
			agent = ""
		}
		add := func(kind, body string, at time.Time) {
			entry := restjobs.ThreadEntry{ID: job.ID + ":" + kind, Kind: kind, JobID: job.ID, Body: body, AuthorKind: "agent", Author: agent, CreatedAt: at, Delivery: "none", Mentions: []string{}}
			if kind == "request" {
				entry.AuthorKind = "person"
				entry.Author = snapshot.Thread.Submitter
			}
			if kind == "status" {
				entry.ID += ":" + body
			}
			entries = append(entries, entry)
		}
		if (mine || index > 0) && !linked[job.ID] {
			add("request", job.Request.Task, job.CreatedAt)
		}
		add("status", "queued", job.CreatedAt)
		if job.Status == restjobs.StatusQueued {
			continue
		}
		if job.Status.Terminal() && job.Verification != nil {
			if reply := job.Verification.Reply; reply != "" {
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
	// Ties retain comment sequence, then Job position and event order within each Job.
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].CreatedAt.Before(entries[j].CreatedAt) })
	return entries
}

func writeTimeline(w http.ResponseWriter, r *http.Request, entries []restjobs.ThreadEntry) {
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
		Entries    []restjobs.ThreadEntry `json:"entries"`
		HasMore    bool                   `json:"has_more"`
		NextCursor string                 `json:"next_cursor"`
	}{entries, more, next})
}
