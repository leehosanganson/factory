package restapi

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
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

// digestPullRequest is the published pull request of a finished request, for its holders. Factory records
// only that a pull request was opened, not its later state, so the digest never states one.
type digestPullRequest struct {
	URL    string `json:"url"`
	Number int    `json:"number"`
}

// digestItem is one request in the weekly digest. Project and pull request are for its
// holders; other viewers get the ID, title, status, times and owner label that the board already shows them.
// CanOpen is true when the caller may open the request's page.
type digestItem struct {
	State restjobs.ThreadState `json:"state"`
	threadOwnerFields
	ID          string                `json:"id"`
	Status      restjobs.ThreadStatus `json:"status"`
	CreatedAt   time.Time             `json:"created_at"`
	FinishedAt  *time.Time            `json:"finished_at,omitempty"`
	Title       string                `json:"title,omitempty"`
	CanOpen     bool                  `json:"can_open"`
	Project     string                `json:"project,omitempty"`
	PullRequest *digestPullRequest    `json:"pull_request,omitempty"`
	// NeedsAnswer is true when the agent is waiting for the owner's answer.
	NeedsAnswer bool `json:"needs_answer,omitempty"`
	// Notebook names the notebook of a hand-off to a notebook. Sender only, and Project is then empty.
	Notebook string `json:"notebook,omitempty"`
	// ReviewJobID is the hand-off whose changes wait for the sender's review.
	ReviewJobID string `json:"review_job_id,omitempty"`
}

// digestNotebooks is the caller's notebook view for the digest. Names are the ready notebooks.
// Waiting holds, per notebook, the 8-character short IDs of the results that wait for review.
type digestNotebooks struct {
	Names   []string
	Waiting map[string]map[string]bool
}

func (n *digestNotebooks) has(name string) bool {
	return n != nil && slices.Contains(n.Names, name)
}

type digestCounts struct {
	Finished       int `json:"finished"`
	Review         int `json:"review"`
	Stopped        int `json:"stopped"`
	NeedsAttention int `json:"needs_attention"`
	InProgress     int `json:"in_progress"`
	Waiting        int `json:"waiting"`
}

type digestGoal struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	DueDate string `json:"due_date"`
	Overdue bool   `json:"overdue"`
}

type digestResponse struct {
	DueGoals []digestGoal `json:"due_goals,omitempty"`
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
	Review         []digestItem `json:"review"`
	Stopped        []digestItem `json:"stopped"`
	NeedsAttention []digestItem `json:"needs_attention"`
	InProgress     []digestItem `json:"in_progress"`
	Waiting        []digestItem `json:"waiting"`
	// Reminders are the dated notebook lines for the viewed week, and overdue ones on the current week. Everyone who can open notebooks sees them.
	Reminders          []digestReminder `json:"reminders,omitempty"`
	RemindersTruncated bool             `json:"reminders_truncated,omitempty"`
}

const digestDateLayout = "2006-01-02"

// digestMaxReminderNotebooks bounds how many notebooks one digest asks for dated lines.
const digestMaxReminderNotebooks = 20

// digestMaxReminders caps the dated lines one digest shows.
const digestMaxReminders = 50

// digestRemindersBudget bounds the whole dated-lines pass of one digest load, across every notebook's call.
// A variable so tests can shorten it.
var digestRemindersBudget = 3 * time.Second

// digestReminder is a dated line of a notebook page that falls in the viewed week, or that is overdue on the
// current week.
type digestReminder struct {
	Notebook      string `json:"notebook"`
	NotebookTitle string `json:"notebook_title"`
	Page          string `json:"page"`
	PageTitle     string `json:"page_title"`
	Line          int    `json:"line"`
	Text          string `json:"text"`
	Date          string `json:"date"`
	Time          string `json:"time,omitempty"`
	Overdue       bool   `json:"overdue,omitempty"`
}

// notebookReminderLine is one dated line as a notebook's Worker answers it.
type notebookReminderLine struct {
	Page      string `json:"page"`
	PageTitle string `json:"page_title"`
	Line      int    `json:"line"`
	Text      string `json:"text"`
	Date      string `json:"date"`
	Time      string `json:"time,omitempty"`
}

// digestRemindersFor asks each ready notebook, in turn, for its dated lines. A line is shown when its date falls in the
// viewed week, or when it is before that week and the viewed week is the current one. A notebook whose Worker does
// not answer contributes nothing. truncated reports that notebooks or lines were left out.
//
// The notebooks are asked one at a time, all under one digestRemindersBudget. The first call that does not
// answer, whether it timed out, found no Worker, or ran out of budget, ends the pass without a notice, so a
// silent Worker costs one wait rather than one per notebook. The digest then shows the lines it has so far.
func (h *Handler) digestRemindersFor(r *http.Request, window digestWindow, currentWeek time.Time) ([]digestReminder, bool) {
	notebooks := h.readyNotebooks()
	truncated := len(notebooks) > digestMaxReminderNotebooks
	if truncated {
		notebooks = notebooks[:digestMaxReminderNotebooks]
	}
	ctx, cancel := context.WithTimeout(r.Context(), digestRemindersBudget)
	defer cancel()
	probe := r.WithContext(ctx)
	overdueShown := window.start.Equal(currentWeek)
	var reminders []digestReminder
	for _, notebook := range notebooks {
		data, ok, _ := h.answerNotebookCall(probe, "reminders", notebook.Name, map[string]string{})
		if !ok {
			break
		}
		var answer struct {
			Reminders []notebookReminderLine `json:"reminders"`
			Truncated bool                   `json:"truncated"`
		}
		if err := json.Unmarshal(data, &answer); err != nil {
			continue
		}
		truncated = truncated || answer.Truncated
		for _, line := range answer.Reminders {
			date, err := time.ParseInLocation(digestDateLayout, line.Date, window.location)
			if err != nil {
				continue
			}
			overdue := date.Before(window.start)
			if overdue && !overdueShown || !overdue && !window.contains(date) {
				continue
			}
			reminders = append(reminders, digestReminder{Notebook: notebook.Name, NotebookTitle: notebook.Title, Page: line.Page, PageTitle: line.PageTitle, Line: line.Line, Text: line.Text, Date: line.Date, Time: reminderClock(line.Time), Overdue: overdue})
		}
	}
	slices.SortFunc(reminders, compareDigestReminders)
	if len(reminders) > digestMaxReminders {
		reminders = reminders[:digestMaxReminders]
		truncated = true
	}
	return reminders, truncated
}

// compareDigestReminders orders reminders by date, then time with lines without a time first, then notebook, page and line.
func compareDigestReminders(a, b digestReminder) int {
	return cmp.Or(cmp.Compare(a.Date, b.Date), cmp.Compare(a.Time, b.Time), cmp.Compare(a.Notebook, b.Notebook), cmp.Compare(a.Page, b.Page), cmp.Compare(a.Line, b.Line))
}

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

func (w digestWindow) includes(summary restjobs.ThreadSummary, state restjobs.ThreadState) bool {
	if state == restjobs.ThreadStateDone {
		return w.contains(*summary.CompletedAt)
	}
	return state != restjobs.ThreadStateTodo && summary.CreatedAt.Before(w.end)
}

// buildDigest groups the Threads visible to caller. Summaries are the caller's listing, so visibility
// is already applied; snapshot loads delivery details for completed work and notebook reviews.
// Notebook fields are shown only on the caller's own hand-offs. canOpen is the rule of visibleThreads.
func buildDigest(caller restserver.Principal, window digestWindow, summaries []restjobs.ThreadSummary, notebooks *digestNotebooks, owners func(owner, callerID string) threadOwnerFields, canOpen func(restjobs.ThreadReaders) bool, snapshot func(id string) (restjobs.ThreadSnapshot, error)) (digestResponse, error) {
	response := digestResponse{
		WeekStart:      window.start.Format(digestDateLayout),
		WeekEnd:        window.end.Format(digestDateLayout),
		PreviousWeek:   window.start.AddDate(0, 0, -7).Format(digestDateLayout),
		NextWeek:       window.start.AddDate(0, 0, 7).Format(digestDateLayout),
		Timezone:       window.location.String(),
		Finished:       []digestItem{},
		Review:         []digestItem{},
		Stopped:        []digestItem{},
		NeedsAttention: []digestItem{},
		InProgress:     []digestItem{},
		Waiting:        []digestItem{},
	}
	for _, summary := range summaries {
		mine := caller.ID != "" && summary.Submitter == caller.ID
		holds := restjobs.HoldsThread(caller.ID, summary.Submitter, summary.Owner)
		summary.Queued = holds && summary.Queued
		state := restjobs.DeriveThreadState(summary)
		if !window.includes(summary, state) {
			continue
		}
		item := digestItem{threadOwnerFields: owners(summary.Owner, caller.ID), ID: summary.ID, Title: summary.Title, Status: summary.Status, State: state, CreatedAt: summary.CreatedAt}
		item.CanOpen = canOpen(restjobs.ThreadReaders{Submitter: summary.Submitter, Owner: summary.Owner, Repository: summary.Repository})
		digestNotebookName(&item, summary.Repository, mine, notebooks)
		if holds && (state == restjobs.ThreadStateDone || (state == restjobs.ThreadStateReview && item.Notebook != "")) {
			thread, err := snapshot(summary.ID)
			if err != nil {
				return digestResponse{}, err
			}
			item.Project, item.PullRequest = digestProjectAndPullRequest(thread)
			if item.Notebook != "" {
				digestNotebookReview(&item, summary.Repository, thread.Jobs, notebooks)
			}
		}
		switch state {
		case restjobs.ThreadStateDone:
			item.FinishedAt = summary.CompletedAt
			response.Finished = append(response.Finished, item)
		case restjobs.ThreadStateNeedsYou, restjobs.ThreadStateFailed:
			item.NeedsAnswer = summary.Status == restjobs.ThreadStatusNeedsAnswer
			response.NeedsAttention = append(response.NeedsAttention, item)
		case restjobs.ThreadStateReview:
			if holds && item.Notebook == "" {
				item.Project = summary.Repository
				if pr := summary.PullRequest; pr != nil {
					item.PullRequest = &digestPullRequest{URL: pr.URL, Number: pr.Number}
				}
			}
			response.Review = append(response.Review, item)
		case restjobs.ThreadStateStopped:
			response.Stopped = append(response.Stopped, item)
		case restjobs.ThreadStateQueued:
			response.Waiting = append(response.Waiting, item)
		case restjobs.ThreadStateWorking:
			response.InProgress = append(response.InProgress, item)
		}
	}
	response.Counts = digestCounts{
		Finished:       len(response.Finished),
		Review:         len(response.Review),
		Stopped:        len(response.Stopped),
		NeedsAttention: len(response.NeedsAttention),
		InProgress:     len(response.InProgress),
		Waiting:        len(response.Waiting),
	}
	return response, nil
}

// digestNotebookName labels an owner's Thread that is a hand-off to a notebook.
func digestNotebookName(item *digestItem, repository string, owner bool, notebooks *digestNotebooks) {
	if owner && notebooks.has(repository) {
		item.Notebook = repository
	}
}

// digestNotebookReview labels a finished hand-off to a notebook, and names the hand-off whose changes still wait for review.
// It replaces the project label, because the project is the notebook.
func digestNotebookReview(item *digestItem, name string, jobs []restjobs.Snapshot, notebooks *digestNotebooks) {
	item.Notebook, item.Project = name, ""
	for _, job := range jobs {
		if job.Status == restjobs.StatusSucceeded && job.Request.Repository == name && len(job.ID) >= 8 && notebooks.Waiting[name][job.ID[:8]] {
			item.ReviewJobID = job.ID
		}
	}
}

// digestNotebooksFor is the caller's notebook view. It asks each notebook that has a completed or review
// hand-off in the digest which of its results still wait for review. A notebook whose Worker does not answer has no
// waiting results in the view, and its hand-offs are labelled without a review link.
func (h *Handler) digestNotebooksFor(r *http.Request, caller restserver.Principal, summaries []restjobs.ThreadSummary, window digestWindow) *digestNotebooks {
	if caller.Role != "operator" && !isDashboardSubmitter(r) {
		return nil
	}
	names := h.readyNotebookNames()
	if names == nil {
		return nil
	}
	view := &digestNotebooks{Names: names, Waiting: map[string]map[string]bool{}}
	asked := map[string]bool{}
	for _, summary := range summaries {
		if summary.Submitter != caller.ID || asked[summary.Repository] || !view.has(summary.Repository) {
			continue
		}
		state := restjobs.DeriveThreadState(summary)
		if (state != restjobs.ThreadStateDone && state != restjobs.ThreadStateReview) || !window.includes(summary, state) {
			continue
		}
		asked[summary.Repository] = true
		if set, ok := h.notebookWaitingShortIDs(r, summary.Repository); ok {
			view.Waiting[summary.Repository] = set
		}
	}
	return view
}

// digestProjectAndPullRequest returns the Thread's repository alias and the latest pull request a succeeded Job published.
func digestProjectAndPullRequest(thread restjobs.ThreadSnapshot) (string, *digestPullRequest) {
	var pullRequest *digestPullRequest
	for _, job := range thread.Jobs {
		if job.Status == restjobs.StatusSucceeded && job.Provider != nil && job.Provider.URL != "" {
			pullRequest = &digestPullRequest{URL: job.Provider.URL, Number: job.Provider.Number}
		}
	}
	return restjobs.ThreadRepository(thread), pullRequest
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
	notebooks := h.digestNotebooksFor(r, caller, summaries, window)
	digest, err := buildDigest(caller, window, summaries, notebooks, h.threadOwner, h.visibleThreads(r, caller), func(id string) (restjobs.ThreadSnapshot, error) {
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
	currentWeek := startOfDigestWeek(now, window.location)
	digest.CurrentWeek = currentWeek.Format(digestDateLayout)
	if store, ok := h.manager.(restjobs.GoalStore); ok && window.start.Equal(currentWeek) && caller.ID != "" {
		goals, err := store.ListGoals("")
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		today := now.In(window.location)
		last := today.AddDate(0, 0, 7).Format(digestDateLayout)
		for _, g := range goals {
			if g.Owner == caller.ID && g.ClosedAt == nil && g.DueDate != "" && g.DueDate <= last && h.goalReadable(caller, g) {
				digest.DueGoals = append(digest.DueGoals, digestGoal{ID: g.ID, Name: g.Name, DueDate: g.DueDate, Overdue: g.DueDate < today.Format(digestDateLayout)})
			}
		}
	}
	// A submitter with an API token cannot read notebooks, so only a signed-in one gets their dated lines.
	if caller.Role == "operator" || isDashboardSubmitter(r) {
		digest.Reminders, digest.RemindersTruncated = h.digestRemindersFor(r, window, currentWeek)
	}
	writeJSON(w, http.StatusOK, digest)
}
