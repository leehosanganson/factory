package restapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sync"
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
	// Mine is true for a request the caller created or is assigned; see restjobs.HoldsThread. For any other request it is
	// left out, so it says nothing about who sent it.
	Mine bool `json:"mine,omitempty"`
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
	// NotebooksSkipped is true when the caller asked not to wait for the notebooks and there are some to ask. The dated
	// lines and the review links are then missing, and the same request without notebooks=skip has them.
	NotebooksSkipped bool `json:"notebooks_skipped,omitempty"`
}

const digestDateLayout = "2006-01-02"

// digestMaxReminderNotebooks bounds how many notebooks one digest asks for dated lines.
const digestMaxReminderNotebooks = 20

// digestMaxReminders caps the dated lines one digest shows.
const digestMaxReminders = 50

// digestNotebooksBudget bounds how long one digest waits for its notebooks, whatever it asks them.
// A variable so tests can shorten it.
var digestNotebooksBudget = 3 * time.Second

// digestMaxNotebookCalls bounds the calls all digests have in the Worker's queue together. It is half of
// maxNotebookOps, so people who read This week leave room for people who write in a notebook.
const digestMaxNotebookCalls = maxNotebookOps / 2

// digestCalls runs the notebook questions of digests. Digests that ask the same question at the same time share one call.
type digestCalls struct {
	mu    sync.Mutex
	open  map[digestCallKey]*digestCall
	slots chan struct{}
}

type digestCallKey struct{ kind, notebook string }

// digestCall is one question. The answer may be read once done is closed.
type digestCall struct {
	done chan struct{}
	data json.RawMessage
	ok   bool
}

func newDigestCalls() *digestCalls {
	return &digestCalls{open: map[digestCallKey]*digestCall{}, slots: make(chan struct{}, digestMaxNotebookCalls)}
}

// ask waits for the answer to a question, which ask sends unless it is already on its way. The call outlives ctx,
// because another digest may wait for it, but not digestNotebooksBudget.
func (c *digestCalls) ask(ctx context.Context, key digestCallKey, send func(context.Context) (json.RawMessage, bool)) (json.RawMessage, bool) {
	c.mu.Lock()
	call := c.open[key]
	if call == nil {
		call = &digestCall{done: make(chan struct{})}
		c.open[key] = call
		callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), digestNotebooksBudget)
		go func() {
			defer cancel()
			select {
			case c.slots <- struct{}{}:
				call.data, call.ok = send(callCtx)
				<-c.slots
			case <-callCtx.Done():
			}
			c.mu.Lock()
			delete(c.open, key)
			c.mu.Unlock()
			close(call.done)
		}()
	}
	c.mu.Unlock()
	select {
	case <-call.done:
		return call.data, call.ok
	case <-ctx.Done():
		return nil, false
	}
}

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

// digestRemindersFor asks the ready notebooks, all together, for their dated lines. A line is shown when its date falls in
// the viewed week, or when it is before that week and the viewed week is the current one. A notebook that does not
// answer before ctx ends contributes nothing. truncated reports that notebooks or lines were left out.
func digestRemindersFor(ctx context.Context, person viewer, window digestWindow, currentWeek time.Time) ([]digestReminder, bool) {
	notebooks := person.Notebooks()
	truncated := len(notebooks) > digestMaxReminderNotebooks
	if truncated {
		notebooks = notebooks[:digestMaxReminderNotebooks]
	}
	answers := make([]json.RawMessage, len(notebooks))
	var asked sync.WaitGroup
	for i, notebook := range notebooks {
		asked.Go(func() { answers[i], _ = person.AskNotebookForDigest(ctx, "reminders", notebook.Name) })
	}
	asked.Wait()
	overdueShown := window.start.Equal(currentWeek)
	var reminders []digestReminder
	for i, notebook := range notebooks {
		if answers[i] == nil {
			continue
		}
		var answer struct {
			Reminders []notebookReminderLine `json:"reminders"`
			Truncated bool                   `json:"truncated"`
		}
		if err := json.Unmarshal(answers[i], &answer); err != nil {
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
		item := digestItem{threadOwnerFields: owners(summary.Owner, caller.ID), ID: summary.ID, Title: summary.Title, Status: summary.Status, State: state, CreatedAt: summary.CreatedAt, Mine: holds}
		item.CanOpen = canOpen(restjobs.ThreadReaders{Submitter: summary.Submitter, Owner: summary.Owner, Repository: summary.Repository})
		digestNotebookName(&item, summary.Repository, mine, notebooks)
		if holds && (state == restjobs.ThreadStateDone || (state == restjobs.ThreadStateReview && item.Notebook != "")) {
			thread, err := snapshot(summary.ID)
			if err != nil {
				return digestResponse{}, err
			}
			item.Project, item.PullRequest = digestProjectAndPullRequest(thread)
			if item.Notebook != "" {
				digestNotebookReview(&item, summary.Repository, thread, notebooks)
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
func digestNotebookReview(item *digestItem, name string, thread restjobs.ThreadSnapshot, notebooks *digestNotebooks) {
	item.Notebook, item.Project = name, ""
	if thread.Thread.KeptJobID != "" {
		return // A Keep finished the ticket, so nothing on it waits.
	}
	for _, job := range thread.Jobs {
		if job.Status == restjobs.StatusSucceeded && job.Request.Repository == name && len(job.ID) >= 8 && notebooks.Waiting[name][job.ID[:8]] {
			item.ReviewJobID = job.ID
		}
	}
}

// digestNotebooksFor is the caller's notebook view: the notebooks they may open, with no waiting results yet. It is nil
// for a caller who cannot read notebooks, and when no Worker reports the folder.
func digestNotebooksFor(r *http.Request, person viewer) *digestNotebooks {
	// A submitter with an API token cannot read notebooks, so only a signed-in one gets their part of the digest.
	if person.caller.Role != "operator" && !isDashboardSubmitter(r) {
		return nil
	}
	names := person.NotebookNames()
	if names == nil {
		return nil
	}
	return &digestNotebooks{Names: names, Waiting: map[string]map[string]bool{}}
}

// askWaiting asks each notebook that has a completed or review hand-off of the caller in the digest, all together, which
// of its results still wait for review. A notebook that does not answer before ctx ends has no waiting results in the
// view, and its hand-offs are labelled without a review link.
func (n *digestNotebooks) askWaiting(ctx context.Context, person viewer, summaries []restjobs.ThreadSummary, window digestWindow) {
	var mu sync.Mutex
	var asking sync.WaitGroup
	asked := map[string]bool{}
	for _, summary := range summaries {
		name := summary.Repository
		if summary.Submitter != person.caller.ID || asked[name] || !n.has(name) {
			continue
		}
		state := restjobs.DeriveThreadState(summary)
		if (state != restjobs.ThreadStateDone && state != restjobs.ThreadStateReview) || !window.includes(summary, state) {
			continue
		}
		asked[name] = true
		asking.Go(func() {
			data, ok := person.AskNotebookForDigest(ctx, "working", name)
			if !ok {
				return
			}
			if set, ok := waitingShortIDs(data); ok {
				mu.Lock()
				n.Waiting[name] = set
				mu.Unlock()
			}
		})
	}
	asking.Wait()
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
func listAllThreadSummaries(ctx context.Context, person viewer) (all []restjobs.ThreadSummary, truncated bool, err error) {
	var before, snapshot uint64
	for pages := 1; ; pages++ {
		page, err := person.OwnThreads(ctx, before, snapshot, restjobs.MaxThreadListLimit)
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
	query := r.URL.Query()
	for key := range query {
		if key != "week_start" && key != "tz" && key != "notebooks" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	// notebooks=skip leaves out what only a notebook's Worker can answer, so the rest arrives at once.
	skip := query.Has("notebooks")
	if skip && !slices.Equal(query["notebooks"], []string{"skip"}) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	now := time.Now()
	window, err := parseDigestWindow(query, now)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	person := h.viewer(r, caller)
	summaries, truncated, err := listAllThreadSummaries(ctx, person)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	currentWeek := startOfDigestWeek(now, window.location)
	notebooks := digestNotebooksFor(r, person)
	var reminders []digestReminder
	var remindersTruncated bool
	if notebooks != nil && !skip {
		askCtx, stop := context.WithTimeout(r.Context(), digestNotebooksBudget)
		defer stop()
		var asking sync.WaitGroup
		asking.Go(func() { notebooks.askWaiting(askCtx, person, summaries, window) })
		asking.Go(func() { reminders, remindersTruncated = digestRemindersFor(askCtx, person, window, currentWeek) })
		asking.Wait()
	}
	digest, err := buildDigest(caller, window, summaries, notebooks, h.threadOwner, person.SeesThreads(), person.OwnThread)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	digest.Truncated = truncated
	digest.Reminders, digest.RemindersTruncated = reminders, remindersTruncated
	digest.NotebooksSkipped = skip && notebooks != nil && len(notebooks.Names) > 0
	digest.CurrentWeek = currentWeek.Format(digestDateLayout)
	if window.start.Equal(currentWeek) && caller.ID != "" {
		goals, err := person.Goals("")
		if err != nil && !errors.Is(err, errGoalsUnavailable) {
			h.writeManagerError(w, err)
			return
		}
		today := now.In(window.location)
		last := today.AddDate(0, 0, 7).Format(digestDateLayout)
		for _, g := range goals {
			if g.Owner == caller.ID && g.ClosedAt == nil && g.DueDate != "" && g.DueDate <= last {
				digest.DueGoals = append(digest.DueGoals, digestGoal{ID: g.ID, Name: g.Name, DueDate: g.DueDate, Overdue: g.DueDate < today.Format(digestDateLayout)})
			}
		}
	}
	writeJSON(w, http.StatusOK, digest)
}
