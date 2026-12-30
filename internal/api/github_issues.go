package restapi

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/issue/poller"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type issueChoice struct {
	restjobs.GitHubIssue
	Ticket string `json:"ticket,omitempty"`
}

func (h *Handler) githubIssues(c routeCall) {
	w, r, alias := c.w, c.r, c.params["alias"]
	person := h.viewer(r, c.caller)
	if !person.ReadsProject(alias) || r.Method == http.MethodPost && !person.CanStartIn(alias) {
		writeError(w, 404, "not_found", "Resource not found.")
		return
	}
	project, token, connected := h.githubProject(alias)
	if !connected {
		writeError(w, 409, "github_not_connected", "Connection needed")
		return
	}
	if !person.canOpenIssueSource(project.Repository) {
		writeError(w, 404, "not_found", "Resource not found.")
		return
	}
	client, err := poller.NewGitHubAt(h.github.apiBase, token)
	if err != nil {
		h.issueError(w, err)
		return
	}
	ctx := r.Context()
	store := h.issueStore()
	if store != nil {
		now := h.now()
		key, until := "issue-picker:"+strings.ToLower(project.Repository), now.Add(45*time.Second)
		allowed, err := store.ClaimReview(ctx, "github", key, now, until)
		// Queue behind the current reader, but never wait through a provider pause.
		for !allowed && err == nil {
			var paused bool
			paused, err = store.IssueReadsPaused(ctx, now)
			if err != nil || paused {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(50 * time.Millisecond):
			}
			now = h.now()
			until = now.Add(45 * time.Second)
			allowed, err = store.ClaimReview(ctx, "github", key, now, until)
		}
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		if !allowed {
			writeError(w, 429, "github_rate_limit", "GitHub is busy. Try again later.")
			return
		}
		defer store.ReleaseIssueRead(context.WithoutCancel(ctx), key, until)
	}
	if r.Method == http.MethodPost {
		var input struct {
			Number     int    `json:"number"`
			Repository string `json:"repository"`
			ID         int64  `json:"id"`
		}
		if !decodeRemoteWorkerJSON(w, r, &input, 1024) {
			return
		}
		if !strings.EqualFold(input.Repository, project.Repository) || input.Number <= 0 || input.ID <= 0 {
			h.writeManagerError(w, restjobs.ErrInvalidInput)
			return
		}
		report, task, err := client.ReadReport(ctx, project.Repository, input.Number)
		if err != nil {
			h.issueError(w, err)
			return
		}
		if report.State != "open" || report.ID != input.ID {
			writeError(w, 409, "issue_changed", "Issue closed or unavailable")
			return
		}
		if len(task) > h.intakeTaskBytes() {
			writeError(w, 400, "issue_too_large", "Issue too long for a ticket.")
			return
		}
		// Keep the connection stable through creation, not during network I/O.
		h.projectAddMu.Lock()
		defer h.projectAddMu.Unlock()
		current, _, ok := h.githubProject(alias)
		if !ok || current != project || !h.viewerOf(c.caller).CanStartIn(alias) {
			writeError(w, 404, "not_found", "Resource not found.")
			return
		}
		writer, ok := h.threadWriter(w, person)
		if !ok {
			return
		}
		snap, replayed, err := writer.CreateTicketAs(rand.Text(), c.caller.ID, restjobs.Ticket{GitHub: &report, Repository: alias, Task: task, Backlog: true, Sessions: h.config.RemoteWorkerAPI != nil})
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ticket": snap.Thread.ID, "replayed": replayed})
		return
	}
	page := 1
	if value := r.URL.Query().Get("page"); value != "" {
		page, err = strconv.Atoi(value)
		if err != nil || page < 1 {
			h.writeManagerError(w, restjobs.ErrInvalidInput)
			return
		}
	}
	issues, more, err := client.OpenIssues(ctx, project.Repository, page)
	if err != nil {
		h.issueError(w, err)
		return
	}
	if current, _, ok := h.githubProject(alias); !ok || current != project || !h.viewerOf(c.caller).ReadsProject(alias) {
		writeError(w, 404, "not_found", "Resource not found.")
		return
	}
	choices := make([]issueChoice, 0, len(issues))
	for _, i := range issues {
		choice := issueChoice{GitHubIssue: i}
		if store != nil {
			id, err := store.GitHubTicket(ctx, i.Key())
			if err != nil {
				h.writeManagerError(w, err)
				return
			}
			if id != "" {
				if _, _, err := person.Thread(id); err == nil {
					choice.Ticket = id
				}
			}
		}
		choices = append(choices, choice)
	}
	writeJSON(w, 200, map[string]any{"repository": project.Repository, "issues": choices, "has_more": more})
}

func (h *Handler) pauseIssueReads(err error) {
	if store := h.issueStore(); store != nil {
		now := h.now()
		_, _ = store.ClaimReview(context.Background(), "github", "", now, poller.RetryAt(err, now))
	}
}

func (h *Handler) issueError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, poller.ErrGitHubUnauthorized):
		writeError(w, 502, "github_token_refused", "GitHub refused the token.")
	case errors.Is(err, poller.ErrIssuesForbidden):
		writeError(w, 403, "issues_forbidden", "No access to issues.")
	case errors.Is(err, poller.ErrIssueUnavailable):
		writeError(w, 409, "issue_unavailable", "Unavailable")
	case errors.Is(err, poller.ErrGitHubRateLimited):
		h.pauseIssueReads(err)
		writeError(w, 429, "github_rate_limit", "GitHub is busy. Try again later.")
	default:
		writeError(w, 502, "github_unreachable", "Could not reach GitHub.")
	}
}

func (h *Handler) checkGitHubIssues(ctx context.Context, threads restjobs.ThreadStore) {
	store, ok := threads.(restjobs.GitHubTicketStore)
	if !ok || h.github == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ids, err := store.DueGitHubTickets(ctx, h.now().Add(-5*time.Minute))
	if err != nil {
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if s, err := threads.GetThread(id); err == nil && s.Thread.GitHub != nil {
			if !h.refreshIssue(ctx, s, false) {
				// Rotate failed reads behind other due tickets without losing the saved report.
				old := *s.Thread.GitHub
				_ = store.RefreshGitHubTicket(ctx, id, old, old, s.Thread.Task)
			}
		}
	}
}

// A version supplied by a connected agent never counts as a person's review.
func (h *Handler) issueReview(w http.ResponseWriter, r *http.Request, person viewer, s restjobs.ThreadSnapshot, version string) (string, bool) {
	if _, agent := actingAgent(r); agent || version == "" || s.Thread.GitHub == nil {
		return "", true
	}
	if !h.refreshIssue(r.Context(), s, true) {
		writeError(w, 409, "issue_unavailable", "Check the issue on GitHub before continuing.")
		return "", false
	}
	// Check before a provider merge as well as under the store lock.
	current, err := person.OwnThread(s.Thread.ID)
	if err != nil {
		h.writeManagerError(w, err)
		return "", false
	}
	if i := current.Thread.GitHub; i == nil || i.State != "open" || i.Version != version {
		h.writeManagerError(w, restjobs.ErrIssueChanged)
		return "", false
	}
	return version, true
}

func (h *Handler) refreshIssue(ctx context.Context, s restjobs.ThreadSnapshot, force bool) bool {
	old := s.Thread.GitHub
	store := h.issueStore()
	if old == nil || store == nil {
		return false
	}
	project, token, connected := h.githubProject(s.Thread.Repository)
	if !connected || !strings.EqualFold(project.Repository, old.Repository) {
		return false
	}
	now := h.now()
	// Reserve refreshes across Controllers. An explicit review always needs a fresh read,
	// but still observes the provider's pause.
	link, until := old.URL, now.Add(30*time.Second)
	if force {
		link, until = "issue-start:"+s.Thread.ID, now.Add(10*time.Second)
	}
	if ok, err := store.ClaimReview(ctx, "github", link, now, until); err != nil || !ok {
		return false
	}
	if force {
		defer store.ReleaseIssueRead(ctx, link, until)
	}
	client, err := poller.NewGitHubAt(h.github.apiBase, token)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	next, task, err := client.ReadReport(ctx, old.Repository, old.Number)
	switch {
	case errors.Is(err, poller.ErrGitHubRateLimited):
		h.pauseIssueReads(err)
		return false
	case errors.Is(err, poller.ErrIssueUnavailable) || err == nil && old.ID != next.ID:
		next = *old
		next.State = "unavailable"
		task = s.Thread.Task
	case err != nil:
		return false
	case len(task) > h.intakeTaskBytes():
		// Keep the confirmed state and link, but never let an old task stand in for this edit.
		next.Title, next.Body, next.Version, task = old.Title, old.Body, "", s.Thread.Task
	}
	next.Changed = old.Changed || len(s.Jobs) > 0 && (old.Version != next.Version || old.Title != next.Title || old.Body != next.Body || old.State != next.State || !slices.Equal(old.Labels, next.Labels))
	return store.RefreshGitHubTicket(ctx, s.Thread.ID, *old, next, task) == nil
}
