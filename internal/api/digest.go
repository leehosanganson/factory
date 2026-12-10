package restapi

import (
	"context"
	"net/http"
	"net/url"
	"time"
	_ "time/tzdata"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// digestWindow is one calendar week in the viewer's time zone: start is inclusive and end is exclusive.
type digestWindow struct {
	start, end time.Time
	location   *time.Location
}

// digestPullRequest is the published pull request of a finished request. Owners only. Factory records
// only that a pull request was opened, not its later state, so the digest never states one.
type digestPullRequest struct {
	URL    string `json:"url"`
	Number int    `json:"number"`
}

// digestItem is one request in the weekly digest. Title, project and pull request are owner-only;
// other viewers get the ID, status and times that the board already shows them.
type digestItem struct {
	ID          string                `json:"id"`
	Status      restjobs.ThreadStatus `json:"status"`
	CreatedAt   time.Time             `json:"created_at"`
	FinishedAt  *time.Time            `json:"finished_at,omitempty"`
	Title       string                `json:"title,omitempty"`
	Project     string                `json:"project,omitempty"`
	PullRequest *digestPullRequest    `json:"pull_request,omitempty"`
	// NeedsAnswer is true when the agent is waiting for the owner's answer.
	NeedsAnswer bool `json:"needs_answer,omitempty"`
}

type digestCounts struct {
	Finished       int `json:"finished"`
	NeedsAttention int `json:"needs_attention"`
	InProgress     int `json:"in_progress"`
	Waiting        int `json:"waiting"`
}

type digestResponse struct {
	// Truncated is true when the Thread scan stopped at digestMaxThreadPages, so older Threads may be missing.
	Truncated      bool         `json:"truncated"`
	WeekStart      string       `json:"week_start"`
	WeekEnd        string       `json:"week_end"`
	PreviousWeek   string       `json:"previous_week_start"`
	NextWeek       string       `json:"next_week_start"`
	CurrentWeek    string       `json:"current_week_start"`
	Timezone       string       `json:"timezone"`
	Counts         digestCounts `json:"counts"`
	Finished       []digestItem `json:"finished"`
	NeedsAttention []digestItem `json:"needs_attention"`
	InProgress     []digestItem `json:"in_progress"`
	Waiting        []digestItem `json:"waiting"`
}

const digestDateLayout = "2006-01-02"

// digestMaxThreadPages bounds the Thread scan per request: 50 pages of MaxThreadListLimit Threads.
// Threads are listed by admission order, not by update time, so the week cannot end the scan early.
const digestMaxThreadPages = 50

// parseDigestWindow resolves week_start (YYYY-MM-DD, or empty for the current week) and tz (an IANA name, default UTC).
// Weeks start on Monday, at midnight in the viewer's zone.
func parseDigestWindow(query url.Values, now time.Time) (digestWindow, error) {
	name := "UTC"
	if values, exists := query["tz"]; exists {
		if len(values) != 1 || values[0] == "" {
			return digestWindow{}, restjobs.ErrInvalidInput
		}
		name = values[0]
	}
	// Local depends on the server's zone, not the viewer's, so only named IANA zones are accepted.
	if name == "Local" {
		return digestWindow{}, restjobs.ErrInvalidInput
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		return digestWindow{}, restjobs.ErrInvalidInput
	}
	var start time.Time
	if values, exists := query["week_start"]; exists {
		if len(values) != 1 {
			return digestWindow{}, restjobs.ErrInvalidInput
		}
		parsed, err := time.ParseInLocation(digestDateLayout, values[0], location)
		if err != nil || parsed.Format(digestDateLayout) != values[0] {
			return digestWindow{}, restjobs.ErrInvalidInput
		}
		if parsed.Weekday() != time.Monday {
			return digestWindow{}, restjobs.ErrInvalidInput
		}
		start = parsed
	} else {
		start = startOfDigestWeek(now, location)
	}
	end := time.Date(start.Year(), start.Month(), start.Day()+7, 0, 0, 0, 0, location)
	return digestWindow{start: start, end: end, location: location}, nil
}

// startOfDigestWeek is the Monday at midnight, in location, of the week that contains now.
func startOfDigestWeek(now time.Time, location *time.Location) time.Time {
	local := now.In(location)
	back := (int(local.Weekday()) + 6) % 7
	return time.Date(local.Year(), local.Month(), local.Day()-back, 0, 0, 0, 0, location)
}

func (w digestWindow) contains(at time.Time) bool {
	return !at.Before(w.start) && at.Before(w.end)
}

// buildDigest groups the Threads visible to caller. Summaries are the caller's listing, so visibility
// is already applied; snapshot loads a Thread's Jobs and is called only for Threads finished in the window.
func buildDigest(caller restserver.Principal, window digestWindow, summaries []restjobs.ThreadSummary, snapshot func(id string) (restjobs.ThreadSnapshot, error)) (digestResponse, error) {
	response := digestResponse{
		WeekStart:      window.start.Format(digestDateLayout),
		WeekEnd:        window.end.Format(digestDateLayout),
		PreviousWeek:   window.start.AddDate(0, 0, -7).Format(digestDateLayout),
		NextWeek:       window.start.AddDate(0, 0, 7).Format(digestDateLayout),
		Timezone:       window.location.String(),
		Finished:       []digestItem{},
		NeedsAttention: []digestItem{},
		InProgress:     []digestItem{},
		Waiting:        []digestItem{},
	}
	for _, summary := range summaries {
		owner := caller.ID != "" && summary.Submitter == caller.ID
		switch summary.Status {
		case restjobs.ThreadStatusDone:
			finishedAt := summary.UpdatedAt
			if summary.CompletedAt != nil {
				finishedAt = *summary.CompletedAt
			}
			if !window.contains(finishedAt) {
				continue
			}
			item := digestItemFor(summary, owner, &finishedAt)
			if owner {
				thread, err := snapshot(summary.ID)
				if err != nil {
					return digestResponse{}, err
				}
				item.Project, item.PullRequest = digestProjectAndPullRequest(thread.Jobs, caller.ID)
			}
			response.Finished = append(response.Finished, item)
		case restjobs.ThreadStatusNeedAttention, restjobs.ThreadStatusNeedsAnswer:
			if summary.CreatedAt.Before(window.end) {
				item := digestItemFor(summary, owner, nil)
				item.NeedsAnswer = summary.Status == restjobs.ThreadStatusNeedsAnswer
				response.NeedsAttention = append(response.NeedsAttention, item)
			}
		case restjobs.ThreadStatusInProgress:
			if summary.CreatedAt.Before(window.end) {
				item := digestItemFor(summary, owner, nil)
				// Queued is shown only to the owner, as on the board.
				if owner && summary.Queued {
					response.Waiting = append(response.Waiting, item)
				} else {
					response.InProgress = append(response.InProgress, item)
				}
			}
		}
	}
	response.Counts = digestCounts{Finished: len(response.Finished), NeedsAttention: len(response.NeedsAttention), InProgress: len(response.InProgress), Waiting: len(response.Waiting)}
	return response, nil
}

// digestItemFor returns the fields every viewer may see. The title is added only for the owner.
func digestItemFor(summary restjobs.ThreadSummary, owner bool, finishedAt *time.Time) digestItem {
	item := digestItem{ID: summary.ID, Status: summary.Status, CreatedAt: summary.CreatedAt, FinishedAt: finishedAt}
	if owner {
		item.Title = summary.Title
	}
	return item
}

// digestProjectAndPullRequest returns the owner's repository alias and the latest pull request a succeeded Job of theirs published.
func digestProjectAndPullRequest(jobs []restjobs.Snapshot, ownerID string) (string, *digestPullRequest) {
	project := ""
	var pullRequest *digestPullRequest
	for _, job := range jobs {
		if job.Submitter != ownerID {
			continue
		}
		if project == "" {
			project = job.Request.Repository
		}
		if job.Status == restjobs.StatusSucceeded && job.Provider != nil && job.Provider.URL != "" {
			pullRequest = &digestPullRequest{URL: job.Provider.URL, Number: job.Provider.Number}
		}
	}
	return project, pullRequest
}

// listAllThreadSummaries pages through the caller's Thread listing, up to digestMaxThreadPages. The listing
// already applies visibility. truncated reports that more Threads existed than the scan read.
func listAllThreadSummaries(ctx context.Context, store restjobs.ThreadStore, caller restserver.Principal) (all []restjobs.ThreadSummary, truncated bool, err error) {
	var before, snapshot uint64
	for pages := 1; ; pages++ {
		var page restjobs.ThreadPage
		var err error
		if caller.Role == "submitter" {
			page, err = store.ListThreadsForPrincipal(ctx, caller.ID, before, snapshot, restjobs.MaxThreadListLimit)
		} else {
			page, err = store.ListThreads(ctx, before, snapshot, restjobs.MaxThreadListLimit)
		}
		if err != nil {
			return nil, false, err
		}
		all = append(all, page.Threads...)
		if !page.HasMore {
			return all, false, nil
		}
		if pages == digestMaxThreadPages {
			return all, true, nil
		}
		before, snapshot = page.NextSequence, page.SnapshotSequence
	}
}

func (h *Handler) getDigest(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	for key := range r.URL.Query() {
		if key != "week_start" && key != "tz" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	now := time.Now()
	window, err := parseDigestWindow(r.URL.Query(), now)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	threadStore, ok := h.manager.(restjobs.ThreadStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "thread_unavailable", "Thread operations are unavailable.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	summaries, truncated, err := listAllThreadSummaries(ctx, threadStore, caller)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	digest, err := buildDigest(caller, window, summaries, func(id string) (restjobs.ThreadSnapshot, error) {
		if caller.Role == "submitter" {
			return threadStore.GetThreadForPrincipal(id, caller.ID)
		}
		return threadStore.GetThread(id)
	})
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	digest.Truncated = truncated
	digest.CurrentWeek = startOfDigestWeek(now, window.location).Format(digestDateLayout)
	writeJSON(w, http.StatusOK, digest)
}
