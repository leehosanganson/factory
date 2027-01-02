package restjobs

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// ThreadStatus reflects the current turn, falling back to the aggregate status of the Jobs.
type ThreadStatus string

const (
	ThreadStatusNeedAttention ThreadStatus = "need_attention"
	ThreadStatusInProgress    ThreadStatus = "in_progress"
	ThreadStatusNeedsAnswer   ThreadStatus = "needs_answer"
	ThreadStatusDone          ThreadStatus = "done"
	// ThreadStatusTodo is a ticket a person can work on, including after an agent handoff.
	ThreadStatusTodo ThreadStatus = "todo"
)

// AgentAutomatic is the Thread agent that lets the Controller pick the first ready agent.
const AgentAutomatic = "automatic"

// Thread is an ordered user-facing work context. Its status comes from retained Jobs.
// Fields, comments, criteria, replies and run transitions count as changes.
type Thread struct {
	GitHub *GitHubIssue `json:"-"`
	BlockerFields
	ID        string    `json:"id"`
	Submitter string    `json:"submitted_by"`
	CreatedAt time.Time `json:"created_at"`
	// UpdatedAt is when the ticket itself last changed; see threadChange.
	UpdatedAt   time.Time    `json:"updated_at"`
	UpdatedBy   Changer      `json:"-"`
	JobIDs      []string     `json:"job_ids"`
	State       ThreadState  `json:"state,omitempty"`
	Status      ThreadStatus `json:"status"`
	StartedAt   *time.Time   `json:"started_at,omitempty"`
	CompletedAt *time.Time   `json:"completed_at,omitempty"`
	CompletedBy string       `json:"completed_by,omitempty"`
	// KeptJobID is the run whose kept notebook pages finished the Thread; see FinishKeptThreadAs.
	KeptJobID string `json:"-"`
	// Owner is the person the Thread is assigned to, who holds it like its Submitter while it is;
	// see HoldsThread. It is empty while unassigned; it never
	// defaults to Submitter, because that would reveal the submitter to teammates.
	Owner          string     `json:"owner,omitempty"`
	OwnerChangedBy string     `json:"owner_changed_by,omitempty"`
	OwnerChangedAt *time.Time `json:"owner_changed_at,omitempty"`
	// DueDate is the calendar day the request should be done by, as YYYY-MM-DD with no time zone. Empty when none is set.
	DueDate string `json:"due_date,omitempty"`
	// StartDate is the calendar day the request should start, in the form of DueDate and never after it.
	StartDate string `json:"start_date,omitempty"`
	// Task is the ticket text of a Thread created without a run. It is empty for a Thread created with a run.
	Task string `json:"task,omitempty"`
	// Repository is the project alias of a Thread created without a run; its first Job runs there.
	Repository string `json:"repository,omitempty"`
	// Via names the connected agent that filed the Thread for its Submitter. Empty when the person did it themselves.
	Via string `json:"via,omitempty"`
	// Agent is the assigned agent: a configured agent name, AgentAutomatic, or empty when none is assigned.
	Agent string `json:"agent,omitempty"`
	// Priority is one of the ThreadPriority values. Empty when none is set.
	Priority string `json:"priority,omitempty"`
	// Labels are short words in the order they were given. Empty when none are set.
	Labels []string `json:"labels,omitempty"`
	// Position orders the board, highest first. Everyone shares one order. A Thread nobody moved has its
	// creation time in microseconds, so new Threads come first.
	Position int64 `json:"position"`
	Backlog  bool  `json:"backlog"`
}

// ThreadSnapshot is a defensive, ordered view of a Thread and its Jobs.
type ThreadSnapshot struct {
	hasCriteria bool
	// speaks is the line of work the status comes from; see settle.
	speaks       *string
	Steps        []TicketStep `json:"-"`
	OpenCriteria int          `json:"open_criteria,omitempty"`
	Thread       Thread       `json:"thread"`
	Jobs         []Snapshot   `json:"jobs"`
	// EarlierOwner is the choice an owner change replaced. Only that change's own answer carries it.
	EarlierOwner OwnerChoice `json:"-"`
}

// ThreadSummary is the safe, compact representation returned by Thread listing.
// Fields marked json:"-" are projection inputs: the API layer decides who sees each.
type ThreadSummary struct {
	GitHub *GitHubIssue `json:"-"`
	BlockerFields
	CriteriaSummary *CriteriaSummary `json:"criteria_summary,omitempty"`
	State           ThreadState      `json:"state,omitempty"`
	ID              string           `json:"id"`
	Status          ThreadStatus     `json:"status"`
	CreatedAt       time.Time        `json:"created_at"`
	UpdatedAt       time.Time        `json:"updated_at"`
	UpdatedBy       Changer          `json:"-"`
	StartedAt       *time.Time       `json:"started_at,omitempty"`
	CompletedAt     *time.Time       `json:"completed_at,omitempty"`
	// Priority, Labels and Position are the board fields; see Thread.
	Priority  string   `json:"priority,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	Position  int64    `json:"position"`
	Backlog   bool     `json:"backlog"`
	Submitter string   `json:"-"`
	// Owner is the assigned owner label; empty while the Thread is unassigned.
	Owner string `json:"-"`
	// DueDate is the calendar due date, YYYY-MM-DD; empty when none is set.
	DueDate string `json:"-"`
	// StartDate is the calendar start date; see Thread.
	StartDate string `json:"-"`
	// Task and Agent are the ticket text and the assigned agent; see Thread.
	Task  string `json:"-"`
	Agent string `json:"-"`
	Title string `json:"-"`
	// Repository is the project alias the Thread's first Job names.
	Repository string `json:"-"`
	// Stopping and Queued are owner-scoped projection inputs, never serialized here.
	Stopping bool `json:"-"`
	Queued   bool `json:"-"`
	// Latest Job inputs for dashboard cards only. Never copy diagnostic text into listings.
	LatestStatus     Status   `json:"-"`
	LatestAgent      string   `json:"-"`
	Step             *Step    `json:"-"`
	LatestJob        string   `json:"-"`
	StepTurn         StepTurn `json:"-"`
	ActiveStep       string   `json:"-"`
	OwnerRevision    int64    `json:"-"`
	GitHubCheckState string   `json:"-"`
	// GitHubReason is "closed" when a closed pull request holds up the ticket.
	GitHubReason string `json:"-"`
	// GitHubFailed names the checks that hold up the ticket or that Correction repairs.
	GitHubFailed []string `json:"-"`
	Correction   int      `json:"-"`
	TicketTurn   string   `json:"-"`
	// LatestRepository is the project of the latest Job, which can differ from Repository.
	LatestRepository string `json:"-"`
	LatestNoPublish  bool   `json:"-"`
	// LatestSubmitter is the person who started the latest Job.
	LatestSubmitter string  `json:"-"`
	Failure         Failure `json:"-"`
	// Question is a one-line preview of the question the latest Job asked, set only while the open
	// Thread waits for the answer. Owner-scoped projection input; see threadQuestion.
	Question string `json:"-"`
	// PullRequest is the pull request the Result Job published, if any. Owner-scoped projection input.
	PullRequest *ThreadPullRequest `json:"-"`
	// Result is the newest succeeded Job that published a pull request or changed files: the result
	// the request page's delivery line names. Owner-scoped projection input.
	Result *Snapshot `json:"-"`
	// Check is the check state of a finished Thread, see ThreadCheck. Empty means none to show.
	Check string `json:"-"`
	// CheckCount is the number of checks that passed when Check is ThreadCheckPassed; zero otherwise.
	CheckCount int `json:"-"`
}

// Check states a finished Thread can carry. ThreadCheckNotChecked and ThreadCheckFailed
// are warnings; ThreadCheckPassed is a clean pass.
const (
	ThreadCheckNotChecked = "not_checked"
	ThreadCheckFailed     = "check_failed"
	ThreadCheckPassed     = "passed"
)

// ThreadCheck uses the latest Job, ignoring replies that skipped checks because no project files changed. It is
// ThreadCheckNotChecked when that Job ran no checks, ThreadCheckFailed when a check
// failed or was interrupted, and ThreadCheckPassed with the number of checks when every check passed.
// It is empty for a deliberate choice to check it yourself, a notebook, and a Thread
// that is not finished. The count is zero unless the state is ThreadCheckPassed.
func ThreadCheck(jobs []Snapshot, status ThreadStatus) (string, int) {
	if status != ThreadStatusDone {
		return "", 0
	}
	for index, job := range slices.Backward(jobs) {
		evidence := job.Verification
		if job.Status != StatusSucceeded {
			if index < len(jobs)-1 && (job.Status == StatusFailed || job.Status == StatusCanceled) && (evidence == nil || len(evidence.Changes) == 0 && !evidence.ChangesTruncated) {
				continue
			}
			return "", 0
		}
		if evidence == nil {
			return ThreadCheckNotChecked, 0
		}
		if len(evidence.Checks) == 0 && slices.Contains(evidence.Limitations, LimitationNoProjectFilesChanged) {
			continue
		}
		return jobCheck(evidence)
	}
	return "", 0
}

func jobCheck(evidence *VerificationEvidence) (string, int) {
	if slices.Contains(evidence.Limitations, LimitationNotebookChecksSkipped) {
		return "", 0
	}
	if len(evidence.Checks) == 0 {
		if slices.Contains(evidence.Limitations, LimitationChecksChosenNone) {
			return "", 0
		}
		return ThreadCheckNotChecked, 0
	}
	skipped := false
	for _, check := range evidence.Checks {
		if check.Outcome == VerificationNotCompleted && check.Detail == VerificationSkippedDetail {
			skipped = true
		} else if check.Outcome != VerificationPassed {
			return ThreadCheckFailed, 0
		}
	}
	if skipped {
		return ThreadCheckNotChecked, 0
	}
	return ThreadCheckPassed, len(evidence.Checks)
}

// ThreadPullRequest is the published pull request of a Thread's succeeded Job.
type ThreadPullRequest struct {
	URL    string
	Number int
}

// ThreadQueued reports whether the latest Job is still waiting for a Worker, so
// the Thread has not started working yet.
func ThreadQueued(jobs []Snapshot) bool {
	return len(jobs) > 0 && jobs[len(jobs)-1].Status == StatusQueued
}

// ThreadStopping reports whether a cancellation requested for a Job is still
// being applied, so the Thread is winding down rather than working.
func ThreadStopping(jobs []Snapshot) bool {
	for _, job := range jobs {
		if !job.Status.Terminal() && job.CancellationRequested {
			return true
		}
	}
	return false
}

// ThreadTitleMaxRunes caps a derived Thread title, including its ellipsis.
const ThreadTitleMaxRunes = 80

// ThreadTitle derives a human label from the first non-empty line of the first
// Job's task. It returns "" when there is no Job or no non-empty line.
// ThreadPublicTitle is the Title shown to someone who may not open the Thread. The title is the first line of the task, so it is withheld when it
// is the whole task: the specification stays owner-only.
func ThreadPublicTitle(jobs []Snapshot) string {
	title := ThreadTitle(jobs)
	if title == "" || title == strings.TrimSpace(jobs[0].Request.Task) {
		return ""
	}
	return title
}

// SnapshotTitle is ThreadTitle, or the ticket's title while the Thread has no Job.
func SnapshotTitle(snapshot ThreadSnapshot) string {
	if snapshot.Thread.GitHub != nil {
		return snapshot.Thread.GitHub.Title
	}
	if len(snapshot.Jobs) == 0 {
		return TaskTitle(snapshot.Thread.Task)
	}
	return ThreadTitle(snapshot.Jobs)
}

// SnapshotPublicTitle is ThreadPublicTitle, applying the same rule to the ticket while the Thread has no Job.
func SnapshotPublicTitle(snapshot ThreadSnapshot) string {
	if snapshot.Thread.GitHub != nil {
		return ""
	}
	if len(snapshot.Jobs) == 0 {
		title := TaskTitle(snapshot.Thread.Task)
		if title == strings.TrimSpace(snapshot.Thread.Task) {
			return ""
		}
		return title
	}
	return ThreadPublicTitle(snapshot.Jobs)
}

func ThreadTitle(jobs []Snapshot) string {
	if len(jobs) == 0 {
		return ""
	}
	return TaskTitle(jobs[0].Request.Task)
}

// TaskTitle is the first non-empty line of a task, trimmed and capped at
// ThreadTitleMaxRunes including its ellipsis. It returns "" for a blank task.
func TaskTitle(task string) string {
	for _, line := range strings.Split(task, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > ThreadTitleMaxRunes {
			return string(runes[:ThreadTitleMaxRunes-1]) + "…"
		}
		return line
	}
	return ""
}

// ThreadPage is a bounded page in board order, highest Position first. SnapshotSequence is the admission
// boundary the pages share. NextSequence is the Position of the last row, to pass as before for the next page.
type ThreadPage struct {
	Threads          []ThreadSummary `json:"threads"`
	SnapshotSequence uint64          `json:"snapshot_sequence"`
	NextSequence     uint64          `json:"next_sequence,omitempty"`
	HasMore          bool            `json:"has_more"`
}

const (
	DefaultThreadListLimit = 50
	MaxThreadListLimit     = 100
)

// ThreadStore is the Store contract for ordered Thread membership and explicit
// completion.
type ThreadStore interface {
	Store
	AdmitThreadAs(idempotencyKey, principalID string, request Request) (ThreadSnapshot, bool, error)
	AdmitThreadJobAs(threadID, idempotencyKey, principalID string, request Request) (ThreadSnapshot, Snapshot, bool, error)
	GetThread(id string) (ThreadSnapshot, error)
	IsInitialThreadJob(jobID string) bool
	// JobThreadID is the Thread a Job runs or replies in, or empty when it has none.
	JobThreadID(ctx context.Context, jobID string) (string, error)
	GetThreadForPrincipal(id, principalID string) (ThreadSnapshot, error)
	GetThreadForRepositories(id string, repositories []string) (ThreadSnapshot, error)
	ListThreads(ctx context.Context, before, snapshotSequence uint64, limit int) (ThreadPage, error)
	ListThreadsForPrincipal(ctx context.Context, principalID string, open OpenProjects, before, snapshotSequence uint64, limit int) (ThreadPage, error)
	ListThreadsForRepositories(ctx context.Context, repositories []string, open OpenProjects, before, snapshotSequence uint64, limit int) (ThreadPage, error)
	ListDatedThreads(ctx context.Context, dates ThreadDates, principalID string, repositories []string, open OpenProjects, before, snapshotSequence uint64, limit int) (ThreadPage, error)
	ListThreadWork(ctx context.Context, query ThreadWorkQuery) (ThreadWork, error)
	CompleteThreadAs(id, principalID string, operator bool) (ThreadSnapshot, error)
	// A nonempty jobID requires that run to still be the latest at commit, and NoRun that there is still none.
	CompleteLatestThreadAs(id, principalID string, operator bool, jobID string, issueVersion ...string) (ThreadSnapshot, error)
	CompleteApprovedThreadAs(id, principalID string, operator bool, jobID string, approval ApprovedReview) (ThreadSnapshot, error)
	CompleteMergedThread(id, jobID string) (ThreadSnapshot, error)
	// FinishKeptThreadAs is CompleteLatestThreadAs for a person who kept the pages of keptID. ReopenKeptThreadAs undoes
	// only that: a Thread finished in any other way, or by keeping another run, stays as it is.
	FinishKeptThreadAs(id, principalID string, operator bool, latestID, keptID string) (ThreadSnapshot, error)
	ReopenKeptThreadAs(id, principalID string, operator bool, keptID string) (ThreadSnapshot, error)
	SetThreadWorkingAs(id, actorID string, operator, working bool, shown ...*ShownAssignment) (ThreadSnapshot, error)
	AssignThreadOwnerAs(id, actorID string, operator bool, newOwner string, shown ...*ShownAssignment) (ThreadSnapshot, error)
	RestoreThreadOwnerAs(id, actorID string, operator bool, earlier OwnerChoice, revision int64, shown ...*ShownAssignment) (ThreadSnapshot, error)
	AssignThreadOwnerWithBacklogAs(id, actorID string, operator bool, newOwner string, backlog *bool, shown ...*ShownAssignment) (ThreadSnapshot, error)
	AssignThreadDatesAs(id, actorID string, operator bool, dueDate string, startDate *string) (ThreadSnapshot, error)
	SetThreadPriorityAs(id, actorID string, operator bool, priority string) (ThreadSnapshot, error)
	SetThreadLabelsAs(id, actorID string, operator bool, labels []string) (ThreadSnapshot, error)
	MoveThreadAs(id, actorID string, operator bool, above, below string, backlog *bool) (ThreadSnapshot, error)
	ThreadCriteria(ctx context.Context, id string) ([]Criterion, error)
	ChangeCriterionAs(id, actor string, operator bool, change CriterionChange) (Criterion, error)
	TicketTasks(ctx context.Context, id string) ([]TicketTask, error)
	ChangeTicketTaskAs(id, actor string, operator bool, change TaskChange) (TaskList, error)
	// ThreadAssets are the assets on a Thread, the last added first, without those taken off.
	ThreadAssets(ctx context.Context, id string) ([]ThreadAsset, error)
	ThreadLinks(context.Context, ThreadLinkQuery) ([]ThreadLinkSource, bool, error)
	// LinkThreadAsset puts an asset of a run or a tool on a Thread. A new run replaces the credit unless a person took the asset off.
	LinkThreadAsset(ctx context.Context, id string, asset ThreadAsset) error
	// AddThreadAssetAs puts an asset on a Thread for a person, also one that was taken off, and returns it as it is there.
	AddThreadAssetAs(id, actorID string, operator bool, asset ThreadAsset) (ThreadAsset, error)
	// RemoveThreadAssetAs takes an asset off a Thread. The asset itself stays.
	RemoveThreadAssetAs(id, actorID string, operator bool, number int64) error
	CreateTicketAs(idempotencyKey, principalID string, ticket Ticket) (ThreadSnapshot, bool, error)
	AssignThreadAgentAs(id, idempotencyKey, actorID string, operator bool, agent string, start bool, issueVersion ...string) (AgentAssignment, error)
	// AssignTicketAs checks the displayed assignment under the ticket lock.
	AssignTicketAs(id, key, actor string, operator bool, agent string, start bool, change AssignmentChange) (AgentAssignment, error)
}

// threadFilter narrows a Thread listing or lookup. A non-empty holder keeps
// only the Threads that person created or is assigned; see HoldsThread. A non-nil projects set keeps only Threads whose
// first Job names one of its repository aliases; a nil set does not filter, and
// an empty non-nil set matches nothing. open keeps only Threads whose own project and those of all their Jobs are open.
type threadFilter struct {
	pendingReview bool
	holder        string
	projects      map[string]struct{}
	open          OpenProjects
	// dates keeps only Threads with a start or due date in the range. Then a holder and projects widen each other: a
	// Thread needs to match one of them.
	dates *ThreadDates
}

// ThreadDates are the days From to To, which is not included, as YYYY-MM-DD.
type ThreadDates struct{ From, To string }

// touches reports whether a Thread with these dates takes place in the range. One date alone is that day.
func (d ThreadDates) touches(start, due string) bool {
	return (start != "" || due != "") && cmp.Or(start, due) < d.To && cmp.Or(due, start) >= d.From
}

func (f threadFilter) matches(thread *threadRecord, repository string) bool {
	holds := f.holder == "" || HoldsThread(f.holder, thread.submitter, thread.owner)
	if f.dates == nil {
		return holds && f.matchesProject(repository)
	}
	return f.dates.touches(thread.startDate, thread.dueDate) && (holds || f.projects != nil && f.matchesProject(repository))
}

func projectSet(repositories []string) map[string]struct{} {
	set := make(map[string]struct{}, len(repositories))
	for _, alias := range repositories {
		set[alias] = struct{}{}
	}
	return set
}

func (f threadFilter) matchesProject(alias string) bool {
	if f.projects == nil {
		return true
	}
	_, ok := f.projects[alias]
	return ok
}

type threadRecord struct {
	issueChecked  time.Time
	issueReviewed string
	// changed is the last change of the fields; see threadChange for what else counts.
	changed threadChange
	ticketWait
	paired          bool
	pendingStops    int
	unsettled       bool // a removed run may have sent work that was never confirmed
	id              string
	submitter       string
	createdAt       time.Time
	initialJobID    string
	jobIDs          []string
	completedAt     *time.Time
	completedBy     string
	reopened        bool
	keptJobID       string
	owner           string
	ownerBy         string
	startedAt       *time.Time
	ownerAt         *time.Time
	dueDate         string
	startDate       string
	priority        string
	labels          []string
	position        int64
	backlog         bool
	assets          map[int64]threadAssetRecord
	criteria        []Criterion
	initialCriteria []string
	tasks           []TicketTask
	agentTasksAdded int
	taskReplays     map[taskReplayKey]taskReplay
	doneCycle       int64
	// task, repository and agent are the ticket fields; see Thread.
	task       string
	repository string
	agent      string
	via        string
	// sequence is the admission sequence of a Thread created without a run; zero for a Thread created with one.
	sequence uint64
	// ticket is the input that created a Thread without a run, kept for idempotent replays.
	ticket *Ticket
}

type threadJobIdentity struct {
	principalID string
	threadID    string
	key         string
}

const threadRecordOverheadBytes = 128

var _ ThreadStore = (*LocalManager)(nil)

// ListThreads returns bounded Thread summaries in board order, highest Position first. before is the
// Position the page starts under. snapshotSequence keeps Threads admitted later out of the later pages.
func (m *LocalManager) ListThreads(ctx context.Context, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	return m.listThreads(ctx, threadFilter{open: OpenProjects{All: true}}, before, snapshotSequence, limit)
}

// ListThreadsForPrincipal keeps only the Threads principalID holds, before paging; see HoldsThread.
func (m *LocalManager) ListThreadsForPrincipal(ctx context.Context, principalID string, open OpenProjects, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return ThreadPage{}, err
	}
	return m.listThreads(ctx, threadFilter{holder: principalID, open: open}, before, snapshotSequence, limit)
}

// ListThreadsForRepositories filters Threads to the given project aliases, and to open, before paging.
func (m *LocalManager) ListThreadsForRepositories(ctx context.Context, repositories []string, open OpenProjects, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	return m.listThreads(ctx, threadFilter{projects: projectSet(repositories), open: open}, before, snapshotSequence, limit)
}

// ListDatedThreads lists the Threads whose dates touch the range and that principalID holds, or that belong to one of
// the projects. Without a principalID it lists them all.
func (m *LocalManager) ListDatedThreads(ctx context.Context, dates ThreadDates, principalID string, repositories []string, open OpenProjects, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	return m.listThreads(ctx, datedThreadFilter(dates, principalID, repositories, open), before, snapshotSequence, limit)
}

func datedThreadFilter(dates ThreadDates, principalID string, repositories []string, open OpenProjects) threadFilter {
	return threadFilter{dates: &dates, holder: principalID, projects: projectSet(repositories), open: open}
}

func (m *LocalManager) listThreads(ctx context.Context, filter threadFilter, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	if err := validateThreadPageRequest(ctx, before, snapshotSequence, limit); err != nil {
		return ThreadPage{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return ThreadPage{}, err
	}
	if snapshotSequence == 0 {
		snapshotSequence = m.nextSequence
	}
	page := ThreadPage{Threads: make([]ThreadSummary, 0, limit), SnapshotSequence: snapshotSequence}
	entries := make([]*threadRecord, 0, limit+1)
	for _, thread := range m.threads {
		if filter.pendingReview {
			if thread.completedAt != nil || thread.reopened || len(thread.jobIDs) == 0 || m.blocked(thread) || HasOpenTask(thread.tasks) {
				continue
			}
			if criteria := SummarizeCriteria(thread.criteria); criteria != nil && criteria.Open > 0 {
				continue
			}
			latest := m.jobs[thread.jobIDs[len(thread.jobIDs)-1]]
			if latest == nil || latest.snapshot.Status != StatusSucceeded || latest.snapshot.Provider == nil {
				continue
			}
		}
		sequence, repository, ok := m.threadOrderLocked(thread)
		if !ok || sequence > snapshotSequence || before != 0 && uint64(thread.position) >= before || !filter.matches(thread, repository) || !m.threadOpenLocked(thread, filter.open) {
			continue
		}
		index := sort.Search(len(entries), func(i int) bool { return entries[i].position <= thread.position })
		if index >= limit+1 {
			continue
		}
		entries = slices.Insert(entries, index, thread)
		if len(entries) > limit+1 {
			entries = entries[:limit+1]
		}
	}
	page.HasMore = len(entries) > limit
	if page.HasMore {
		entries = entries[:limit]
	}
	changes := m.threadChangesLocked(entries)
	for _, entry := range entries {
		summary := threadSummary(m.threadWithChangeLocked(entry, changes[entry.id]))
		if summary.GitHub == nil {
			summary.CriteriaSummary = SummarizeCriteria(entry.criteria)
		}
		page.Threads = append(page.Threads, summary)
		page.NextSequence = uint64(entry.position)
	}
	if !page.HasMore {
		page.NextSequence = 0
	}
	return page, nil
}

// threadOpenLocked reports whether the project of a Thread and those of all its Jobs are open.
func (m *LocalManager) threadOpenLocked(thread *threadRecord, open OpenProjects) bool {
	return open.All || open.has(thread.repository) && !slices.ContainsFunc(thread.jobIDs, func(id string) bool {
		entry := m.jobs[id]
		return entry != nil && !open.has(entry.snapshot.Request.Repository)
	})
}

// threadOrderLocked returns the admission sequence and project of a Thread. A Thread created
// without a run keeps the sequence it was created at; any other Thread takes its first Job's.
func (m *LocalManager) threadOrderLocked(thread *threadRecord) (uint64, string, bool) {
	if thread.sequence != 0 {
		return thread.sequence, thread.repository, true
	}
	initial := m.jobs[thread.initialJobID]
	if initial == nil {
		return 0, "", false
	}
	return initial.sequence, initial.snapshot.Request.Repository, true
}

// ThreadRepository is the project alias of a Thread: its first Job's, or the ticket's while it has no Job.
func ThreadRepository(snapshot ThreadSnapshot) string {
	if len(snapshot.Jobs) > 0 {
		return snapshot.Jobs[0].Request.Repository
	}
	return snapshot.Thread.Repository
}

// SummarizeThread is the listing summary of one Thread, so a detail read can show the same card fields as the list.
func SummarizeThread(snapshot ThreadSnapshot) ThreadSummary { return threadSummary(snapshot) }

// threadSummary projects a list row from a snapshot that already carries the
// Thread's Jobs, so listing needs no extra per-Thread read.
func threadSummary(snapshot ThreadSnapshot) ThreadSummary {
	current := snapshot.Current()
	history := current.stepHistory()
	summary := ThreadSummary{
		StepTurn: current.StepTurn(), ActiveStep: snapshot.activeStep(), OwnerRevision: snapshot.Thread.OwnerRevision(),
		ID: snapshot.Thread.ID, Status: snapshot.Thread.Status, CreatedAt: snapshot.Thread.CreatedAt, UpdatedAt: snapshot.Thread.UpdatedAt, UpdatedBy: snapshot.Thread.UpdatedBy,
		StartedAt: snapshot.Thread.StartedAt, Submitter: snapshot.Thread.Submitter, Owner: snapshot.Thread.Owner, DueDate: snapshot.Thread.DueDate, StartDate: snapshot.Thread.StartDate,
		Priority: snapshot.Thread.Priority, Labels: snapshot.Thread.Labels, Position: snapshot.Thread.Position, Backlog: snapshot.Thread.Backlog, Title: SnapshotTitle(snapshot), Stopping: ThreadStopping(history), Queued: ThreadQueued(history),
		CriteriaSummary: SummarizeCriteria(snapshot.Thread.GitHub.Criteria()), GitHub: snapshot.Thread.GitHub, Task: snapshot.Thread.Task, Agent: snapshot.Thread.Agent, Repository: ThreadRepository(snapshot),
	}
	if g := current.githubChecks(); g != nil {
		summary.GitHubCheckState, summary.GitHubReason = g.State, g.Reason
		if g.State == "failed" {
			summary.GitHubFailed = g.names()
		}
	} else if g := current.correcting(); g != nil && snapshot.Thread.CompletedAt == nil {
		summary.GitHubFailed, summary.Correction = g.names(), g.Correction
	}
	if !current.PersonalWork() && len(history) > 0 {
		latest := history[len(history)-1]
		summary.LatestJob = latest.ID
		if n := len(current.Steps); summary.StepTurn == AgentTurn {
			step := current.Steps[n-1]
			summary.TicketTurn = step.Kind
			if step.Round > 1 {
				if step.Kind == "build" {
					summary.TicketTurn = "fix"
				} else {
					summary.TicketTurn = "recheck"
				}
			}
		}
		if latest.Status == StatusRunning && len(latest.Steps) > 0 {
			summary.Step = &latest.Steps[len(latest.Steps)-1]
		}
		summary.LatestRepository = latest.Request.Repository
		summary.LatestNoPublish = latest.Request.NoPublish
		summary.LatestStatus = latest.Status
		summary.LatestSubmitter = latest.Submitter
		summary.LatestAgent = latest.ClaimedAgent
		if summary.LatestAgent == "" {
			summary.LatestAgent = latest.Request.Agent
		}
		summary.Failure = latest.Failure()
		if summary.StepTurn == NobodyTurn {
			summary.LatestAgent = ""
			if latest.Status != StatusSucceeded {
				summary.LatestStatus, summary.Failure = "", ""
			}
		}
	}
	summary.Question = threadQuestion(snapshot)
	summary.Check, summary.CheckCount = ThreadCheck(history, snapshot.Thread.Status)
	// Another line of work can have the only result.
	if summary.Result = current.shownResult(); summary.Result == nil && len(current.Jobs) < len(snapshot.Jobs) {
		summary.Result = snapshot.shownResult()
	}
	if job := summary.Result; job != nil && job.Provider != nil && (job.Provider.URL != "" || len(current.Steps) > 0) {
		summary.PullRequest = &ThreadPullRequest{URL: job.Provider.URL, Number: job.Provider.Number}
	}
	if snapshot.Thread.CompletedAt != nil {
		completed := *snapshot.Thread.CompletedAt
		summary.CompletedAt = &completed
	}
	return summary
}

// shownResult is the newest result with a pull request or changed files, or the delivery of a build and check.
func (s ThreadSnapshot) shownResult() *Snapshot {
	if len(s.Steps) > 0 {
		return s.DeliveredResult()
	}
	for _, job := range slices.Backward(s.Jobs) {
		if job.Status == StatusSucceeded && (job.Provider != nil && job.Provider.URL != "" || !job.Request.NoPublish && job.Verification != nil && len(job.Verification.Changes) > 0) {
			return &job
		}
	}
	return nil
}

// ThreadQuestionMaxRunes caps a question preview, including its ellipsis.
const ThreadQuestionMaxRunes = 200

// threadQuestion is the pending question as one bounded line. It is empty once a follow-up
// in the same line of work replaces the Job that asked, or the Thread is closed.
func threadQuestion(snapshot ThreadSnapshot) string {
	if snapshot.Thread.Status != ThreadStatusNeedsAnswer || snapshot.Thread.CompletedAt != nil || len(snapshot.Jobs) == 0 {
		return ""
	}
	history := snapshot.Current().stepHistory()
	if len(history) == 0 || !history[len(history)-1].AwaitingAnswer() {
		return ""
	}
	line := strings.Join(strings.Fields(history[len(history)-1].Verification.AwaitingAnswer.Question), " ")
	if runes := []rune(line); len(runes) > ThreadQuestionMaxRunes {
		return strings.TrimRight(string(runes[:ThreadQuestionMaxRunes-1]), " ") + "…"
	}
	return line
}

func validateThreadPageRequest(ctx context.Context, before, snapshotSequence uint64, limit int) error {
	maxSequence := uint64(^uint64(0) >> 1)
	if ctx == nil || limit < 1 || limit > MaxThreadListLimit || before > maxSequence || snapshotSequence > maxSequence || (snapshotSequence == 0 && before != 0) {
		return ErrInvalidInput
	}
	return ctx.Err()
}

// CompleteThreadAs explicitly closes a Thread without changing its Jobs or derived
// aggregate status. The actor must be the submitter, the current owner, or an
// operator; anyone else, or a missing Thread, gets ErrNotFound. A repeated call is
// an idempotent read.
func (m *LocalManager) CompleteThreadAs(id, principalID string, operator bool) (ThreadSnapshot, error) {
	return m.CompleteLatestThreadAs(id, principalID, operator, "")
}

func (m *LocalManager) CompleteLatestThreadAs(id, principalID string, operator bool, jobID string, issueVersion ...string) (ThreadSnapshot, error) {
	return m.completeThread(id, principalID, operator, jobID, "", false, nil, issueVersion...)
}

func (m *LocalManager) CompleteApprovedThreadAs(id, principalID string, operator bool, jobID string, approval ApprovedReview) (ThreadSnapshot, error) {
	return m.completeThread(id, principalID, operator, jobID, "", false, &approval, approval.IssueVersion)
}

func (m *LocalManager) CompleteMergedThread(id, jobID string) (ThreadSnapshot, error) {
	return m.completeThread(id, "", true, jobID, "", true, nil)
}

func (m *LocalManager) FinishKeptThreadAs(id, principalID string, operator bool, latestID, keptID string) (ThreadSnapshot, error) {
	return m.completeThread(id, principalID, operator, latestID, keptID, false, nil)
}

func (m *LocalManager) completeThread(id, principalID string, operator bool, jobID, keptID string, merged bool, approval *ApprovedReview, issueVersion ...string) (ThreadSnapshot, error) {
	principalID, err := completionPrincipal(principalID, merged)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ThreadSnapshot{}, ErrManagerClosed
	}
	thread := m.threads[id]
	if thread == nil || !threadOwnerMayChange(principalID, operator, thread.submitter, thread.owner) {
		return ThreadSnapshot{}, ErrNotFound
	}
	latest := NoRun
	if len(thread.jobIDs) > 0 {
		latest = thread.jobIDs[len(thread.jobIDs)-1]
	}
	if jobID != "" && jobID != latest {
		return ThreadSnapshot{}, ErrNotFound
	}
	open := 0
	if summary := SummarizeCriteria(thread.criteria); summary != nil {
		open = summary.Open
	}
	if thread.ticket != nil && thread.ticket.GitHub != nil {
		open = thread.ticket.GitHub.openCriteria()
	}
	if merged && (thread.reopened || open != 0 || !readyForMerge(m.threadSnapshotLocked(thread), jobID)) {
		return ThreadSnapshot{}, ErrNotFound
	}
	if m.blocked(thread) {
		return ThreadSnapshot{}, ErrThreadBlocked
	}
	if thread.completedAt == nil {
		if err := tasksOpen(HasOpenTask(thread.tasks), merged); err != nil {
			return ThreadSnapshot{}, err
		}
	}
	var previous *GitHubIssue
	if thread.ticket != nil {
		previous = thread.ticket.GitHub
	}
	priorVersion := thread.issueReviewed
	if err := thread.reviewIssue(issueVersion); err != nil {
		return ThreadSnapshot{}, err
	}
	if approval != nil {
		if err := m.saveReviewLocked(approval.JobID, approval.Number, approval.Record); err != nil {
			if previous != nil {
				thread.issueReviewed, thread.ticket.GitHub = priorVersion, previous
			}
			return ThreadSnapshot{}, err
		}
	}
	if thread.completedAt == nil {
		m.startedLocked(thread)
		now := time.Now().UTC()
		thread.startedAt = nil
		thread.backlog = false
		thread.completedAt = &now
		m.touchThreadLocked(id)
		thread.completedBy = principalID
		thread.keptJobID = keptID
		for d := range thread.dependents {
			if dep := m.threads[d]; dep != nil {
				m.recordBlocker(dep, BlockerFinished, id)
				m.releaseLocked(dep)
			}
		}
	}
	snapshot := m.threadSnapshotLocked(thread)
	snapshot.OpenCriteria = open
	return snapshot, nil
}

func (m *LocalManager) ReopenKeptThreadAs(id, principalID string, operator bool, keptID string) (ThreadSnapshot, error) {
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ThreadSnapshot{}, ErrManagerClosed
	}
	thread := m.threads[id]
	if thread == nil || !threadOwnerMayChange(principalID, operator, thread.submitter, thread.owner) {
		return ThreadSnapshot{}, ErrNotFound
	}
	if keptID != "" && thread.keptJobID == keptID {
		if m.isPlanLocked(id) && m.openPlanLocked(thread.ticket.PlanGoal) != "" {
			return ThreadSnapshot{}, ErrPlanRunning
		}
		thread.completedAt, thread.completedBy, thread.keptJobID = nil, "", ""
		thread.reopened = true
		thread.mark(Changer{ChangerPerson, principalID})
		m.touchThreadLocked(id)
		// Tickets that have not started wait for this one again.
		for dependent := range thread.dependents {
			if dep := m.threads[dependent]; dep != nil {
				m.recordBlocker(dep, BlockerReopened, id)
			}
		}
	}
	return m.threadSnapshotLocked(thread), nil
}

// AssignThreadOwnerAs changes a Thread's owner, and with it who holds the Thread. A new
// owner who is not the actor gets one assignment notice; the previous owner's is removed. The actor must be the
// submitter, the current owner, or an operator; anyone else, or a missing Thread,
// gets ErrNotFound. Assigning the current owner again changes nothing. The
// caller validates that newOwner is an enabled submitter or operator.
func (m *LocalManager) AssignThreadOwnerAs(id, actorID string, operator bool, newOwner string, shown ...*ShownAssignment) (ThreadSnapshot, error) {
	return m.AssignThreadOwnerWithBacklogAs(id, actorID, operator, newOwner, nil, shown...)
}

func (m *LocalManager) AssignThreadOwnerWithBacklogAs(id, actorID string, operator bool, newOwner string, backlog *bool, shown ...*ShownAssignment) (ThreadSnapshot, error) {
	change, err := newOwnerChange(newOwner, shown)
	change.backlog = backlog
	if err != nil {
		return ThreadSnapshot{}, err
	}
	return m.changeThreadOwner(id, actorID, operator, change)
}

// RestoreThreadOwnerAs takes back the owner change that revision names, with the actor rules of AssignThreadOwnerAs.
// It puts back the earlier choice, or that nobody had chosen yet. It returns ErrOwnerConflict when the owner
// changed or work started since.
func (m *LocalManager) RestoreThreadOwnerAs(id, actorID string, operator bool, earlier OwnerChoice, revision int64, shown ...*ShownAssignment) (ThreadSnapshot, error) {
	change, err := ownerRestore(earlier, revision, shown)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	return m.changeThreadOwner(id, actorID, operator, change)
}

func (m *LocalManager) changeThreadOwner(id, actorID string, operator bool, change ownerChange) (ThreadSnapshot, error) {
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ThreadSnapshot{}, ErrManagerClosed
	}
	thread := m.threads[id]
	if thread == nil || !threadOwnerMayChange(actorID, operator, thread.submitter, thread.owner) {
		return ThreadSnapshot{}, ErrNotFound
	}
	current := m.threadSnapshotLocked(thread)
	if err := change.check(current, actorID); err != nil {
		return ThreadSnapshot{}, err
	}
	if change.backlog != nil && thread.backlog != *change.backlog {
		thread.backlog = *change.backlog
		m.touchThreadLocked(id)
	}
	m.applyOwnerLocked(thread, actorID, change, current.Thread)
	result := m.threadSnapshotLocked(thread)
	result.EarlierOwner = current.Thread.ownerChoice()
	return result, nil
}

func (m *LocalManager) applyOwnerLocked(thread *threadRecord, actorID string, change ownerChange, current Thread) {
	if change.changes(current) {
		if thread.owner != change.Owner {
			thread.pending, thread.reason = nil, ""
		}
		now := nextOwnerChange(thread.ownerAt)
		m.notifyAssignedLocked(thread.id, actorID, change.Owner, now)
		thread.startedAt = nil
		thread.owner, thread.ownerBy, thread.ownerAt = change.Owner, actorID, &now
		if !change.Chosen {
			thread.ownerBy, thread.ownerAt = "", nil
		}
		thread.mark(Changer{ChangerPerson, actorID})
		m.touchThreadLocked(thread.id)
	}
}

// AssignThreadDatesAs sets or clears a Thread's due date and, when startDate is not nil, its start date. Each is a
// valid YYYY-MM-DD day, or empty to clear it. A start after the due date is ErrStartAfterDue. The actor rules
// are the same as for the owner label: the submitter, the current owner, or an operator; anyone else, or a
// missing Thread, gets ErrNotFound.
func (m *LocalManager) AssignThreadDatesAs(id, actorID string, operator bool, dueDate string, startDate *string) (ThreadSnapshot, error) {
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := normalizeThreadDates(dueDate, startDate); err != nil {
		return ThreadSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ThreadSnapshot{}, ErrManagerClosed
	}
	thread := m.threads[id]
	if thread == nil || !threadOwnerMayChange(actorID, operator, thread.submitter, thread.owner) {
		return ThreadSnapshot{}, ErrNotFound
	}
	start, err := newStartDate(dueDate, startDate, thread.startDate)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if thread.dueDate != dueDate || thread.startDate != start {
		thread.dueDate, thread.startDate = dueDate, start
		thread.mark(Changer{ChangerPerson, actorID})
		m.touchThreadLocked(id)
	}
	return m.threadSnapshotLocked(thread), nil
}

// AdmitThreadAs atomically creates a Thread and its first Job in the existing
// process-local job queue. Thread idempotency keys have their own namespace and
// are scoped to the submitting principal.
func (m *LocalManager) AdmitThreadAs(idempotencyKey, principalID string, request Request) (ThreadSnapshot, bool, error) {
	key, normalized, err := normalizeAdmission(idempotencyKey, request, m.config.MaxTaskBytes)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := validatePublicAdmissionKey(key); err != nil {
		return ThreadSnapshot{}, false, err
	}
	if normalized.Issue != nil || normalized.IssueProvenance != nil {
		return ThreadSnapshot{}, false, ErrInvalidInput
	}
	principalID, err = normalizePrincipalID(principalID)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ThreadSnapshot{}, false, ErrManagerClosed
	}
	identity := idempotencyIdentity{principalID: principalID, key: key}
	if threadID, ok := m.threadIdempotency[identity]; ok {
		thread := m.threads[threadID]
		if thread == nil {
			delete(m.threadIdempotency, identity)
		} else if thread.ticket != nil {
			return ThreadSnapshot{}, false, ErrIdempotencyConflict
		} else {
			if thread.initialJobID != "" {
				if entry := m.jobs[thread.initialJobID]; entry == nil {
					delete(m.threadIdempotency, identity)
				} else {
					if !sameRequest(entry.snapshot.Request, normalized) || !slices.Equal(thread.initialCriteria, normalized.InitialCriteria) {
						return ThreadSnapshot{}, false, ErrIdempotencyConflict
					}
					return m.threadSnapshotLocked(thread), true, nil
				}
			}
		}
	}
	if len(m.queue) >= m.config.QueueCapacity {
		return ThreadSnapshot{}, false, ErrQueueFull
	}

	threadID, err := newJobID()
	if err != nil {
		return ThreadSnapshot{}, false, fmt.Errorf("create thread ID: %w", err)
	}
	jobID, err := newJobID()
	if err != nil {
		return ThreadSnapshot{}, false, fmt.Errorf("create job ID: %w", err)
	}
	input := normalized.InitialCriteria
	normalized.InitialCriteria = nil
	lines, err := initialCriteria(input, principalID, "")
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	created := Snapshot{ID: jobID, Submitter: principalID, Request: normalized, Status: StatusQueued, CreatedAt: now, UpdatedAt: now}
	entry := &job{snapshot: created, sequence: m.nextSequence + 1, threadID: threadID}
	thread := &threadRecord{criteria: lines, initialCriteria: input, id: threadID, submitter: principalID, createdAt: now, initialJobID: jobID, jobIDs: []string{jobID}, position: m.newThreadPositionLocked(now)}
	thread.recordStarter(principalID, now)
	initialEvent := Event{Type: "queued", Message: "Job admitted"}
	recordCharge := recordBytes(normalized, key, principalID) + threadRecordOverheadBytes
	initialCharge := eventBytes(initialEvent)
	if !m.makeThreadRoomLocked(recordCharge+initialCharge, nil) {
		return ThreadSnapshot{}, false, ErrRegistryFull
	}

	entry.accountedBytes = recordCharge
	m.registryBytes += recordCharge
	m.nextSequence++
	m.jobs[jobID] = entry
	m.threads[threadID] = thread
	m.touchThreadLocked(threadID)
	m.threadIdempotency[identity] = threadID
	if !m.appendEventLocked(entry, initialEvent.Type, initialEvent.Message) {
		delete(m.jobs, jobID)
		delete(m.threads, threadID)
		delete(m.threadIdempotency, identity)
		m.registryBytes -= entry.accountedBytes
		m.nextSequence--
		return ThreadSnapshot{}, false, ErrRegistryFull
	}
	m.queue = append(m.queue, jobID)
	m.signalLocked()
	return m.threadSnapshotLocked(thread), false, nil
}

// GetThread returns a defensive snapshot of a retained Thread.
func (m *LocalManager) GetThread(id string) (ThreadSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	thread := m.threads[id]
	if thread == nil {
		return ThreadSnapshot{}, ErrNotFound
	}
	return m.threadSnapshotLocked(thread), nil
}

// GetThreadForPrincipal returns a Thread principalID holds; see HoldsThread. Any
// other Thread, or a missing one, is the same not-found result.
func (m *LocalManager) GetThreadForPrincipal(id, principalID string) (ThreadSnapshot, error) {
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	thread := m.threads[id]
	if thread == nil || !HoldsThread(principalID, thread.submitter, thread.owner) {
		return ThreadSnapshot{}, ErrNotFound
	}
	return m.threadSnapshotLocked(thread), nil
}

// GetThreadForRepositories returns a Thread only when its first Job names one of
// the project aliases; anything else is the same not-found result.
func (m *LocalManager) GetThreadForRepositories(id string, repositories []string) (ThreadSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	thread := m.threads[id]
	if thread == nil {
		return ThreadSnapshot{}, ErrNotFound
	}
	_, repository, ok := m.threadOrderLocked(thread)
	if !ok || !(threadFilter{projects: projectSet(repositories)}).matchesProject(repository) {
		return ThreadSnapshot{}, ErrNotFound
	}
	return m.threadSnapshotLocked(thread), nil
}

func (m *LocalManager) makeThreadRoomLocked(needed uint64, protected *job) bool {
	limit := uint64(m.config.RegistryBytes)
	if m.registryBytes > limit || needed > limit {
		return false
	}

	terminalCount := 0
	var terminalBytes uint64
	for _, entry := range m.jobs {
		if m.evictableLocked(entry) && entry != protected {
			terminalCount++
			terminalBytes += entry.accountedBytes
		}
	}
	if len(m.jobs) >= m.config.MaxRecords && terminalCount < len(m.jobs)-m.config.MaxRecords+1 {
		return false
	}
	available := limit - m.registryBytes
	if needed > available && terminalBytes < needed-available {
		return false
	}

	for len(m.jobs) >= m.config.MaxRecords || needed > limit-m.registryBytes {
		if !m.evictOldestTerminalExceptLocked(protected) {
			return false
		}
	}
	return true
}

func (m *LocalManager) threadSnapshotLocked(thread *threadRecord) ThreadSnapshot {
	return m.threadWithChangeLocked(thread, m.threadChangesLocked([]*threadRecord{thread})[thread.id])
}

func (m *LocalManager) threadWithChangeLocked(thread *threadRecord, row *threadRow) ThreadSnapshot {
	result := ThreadSnapshot{
		Thread: Thread{
			ID: thread.id, Submitter: thread.submitter, CreatedAt: thread.createdAt,
			JobIDs: append([]string{}, thread.jobIDs...), CompletedBy: thread.completedBy, KeptJobID: thread.keptJobID,
			Owner: thread.owner, OwnerChangedBy: thread.ownerBy, DueDate: thread.dueDate, StartDate: thread.startDate,
			Task: thread.task, Repository: thread.repository, Agent: thread.agent, Via: thread.via,
			Priority: thread.priority, Labels: append([]string(nil), thread.labels...), Position: thread.position, Backlog: thread.backlog,
		},
		Jobs: make([]Snapshot, 0, len(thread.jobIDs)),
	}
	if thread.ticket != nil {
		result.Thread.GitHub = thread.ticket.GitHub
	}
	if thread.startedAt != nil {
		started := *thread.startedAt
		result.Thread.StartedAt = &started
	}
	if thread.ownerAt != nil {
		ownerAt := *thread.ownerAt
		result.Thread.OwnerChangedAt = &ownerAt
	}
	if thread.completedAt != nil {
		completedAt := *thread.completedAt
		result.Thread.CompletedAt = &completedAt
	}
	for _, jobID := range thread.jobIDs {
		entry := m.jobs[jobID]
		if entry == nil {
			continue
		}
		result.Jobs = append(result.Jobs, cloneSnapshot(entry.snapshot))
	}
	result.settle(nil)
	row.change.noteThread(result.Thread, result.Jobs, row.commentJob)
	row.change.apply(&result.Thread)
	return result
}

// ThreadState is the ticket's display state, distinct from the aggregate run status.
type ThreadState string

const (
	ThreadStateDone     ThreadState = "done"
	ThreadStateFailed   ThreadState = "failed"
	ThreadStateStopped  ThreadState = "stopped"
	ThreadStateNeedsYou ThreadState = "needs_you"
	ThreadStateTodo     ThreadState = "todo"
	ThreadStateReview   ThreadState = "review"
	ThreadStateQueued   ThreadState = "queued"
	ThreadStateWorking  ThreadState = "working"
)

// DeriveThreadState uses the status visible to the viewer.
func DeriveThreadState(s ThreadSummary) ThreadState {
	switch {
	case s.CompletedAt != nil:
		return ThreadStateDone
	case s.StartedAt != nil:
		return ThreadStateWorking
	case s.StepTurn == PersonTurn || s.StepTurn == NobodyTurn && s.Status == ThreadStatusTodo:
		return ThreadStateTodo
	case s.GitHubCheckState == "waiting" || s.GitHubCheckState == "offline":
		return ThreadStateWorking
	case s.GitHubCheckState == "stopped":
		return ThreadStateStopped
	case s.GitHubCheckState == "failed" || s.GitHubCheckState == "stale":
		return ThreadStateNeedsYou
	case s.StepTurn == NobodyTurn:
		return ThreadStateReview
	case s.LatestStatus == StatusFailed:
		return ThreadStateFailed
	case s.LatestStatus == StatusCanceled || s.Stopping:
		return ThreadStateStopped
	case s.Status == ThreadStatusNeedsAnswer || s.Status == ThreadStatusNeedAttention:
		return ThreadStateNeedsYou
	case s.Status == ThreadStatusTodo:
		return ThreadStateTodo
	case s.Status == ThreadStatusDone:
		return ThreadStateReview
	case s.Status == ThreadStatusInProgress && !s.Queued:
		return ThreadStateWorking
	default:
		return ThreadStateQueued
	}
}

// DeriveThreadStatus projects the aggregate status from authoritative Job
// snapshots. recoveryNeeded may classify durable running Jobs that require
// operator recovery; nil is appropriate only for stores with no such state.
// The Jobs are one line of work; ThreadSnapshot.decide chooses between lines.
// Such a Job needs attention only while it is the latest Job: once the
// owner adds a newer Job, the status follows that Job, and the interrupted one
// waits for the operator without holding the Thread.
func DeriveThreadStatus(jobs []Snapshot, recoveryNeeded func(string) bool) ThreadStatus {
	needsAttention := false
	inProgress := false
	for i, job := range jobs {
		if recoveryNeeded != nil && recoveryNeeded(job.ID) {
			needsAttention = needsAttention || i == len(jobs)-1
			continue
		}
		switch job.Status {
		case StatusQueued, StatusRunning:
			inProgress = true
		case StatusSucceeded, StatusFailed, StatusCanceled:
		default:
			needsAttention = true
		}
	}
	switch {
	case len(jobs) == 0:
		return ThreadStatusTodo
	case needsAttention:
		return ThreadStatusNeedAttention
	case inProgress:
		return ThreadStatusInProgress
	case jobs[len(jobs)-1].AwaitingAnswer():
		return ThreadStatusNeedsAnswer
	default:
		return ThreadStatusDone
	}
}

// AwaitingAnswer reports whether this Job finished and its agent asked the
// person a question. A follow-up Job replaces it as the latest Job of its line of work, so
// the flag stops applying once the person sends an answer.
func (s Snapshot) AwaitingAnswer() bool {
	return !s.staleQuestion && s.Asked()
}

// Asked reports whether this Job ended with a question, also when it no longer needs an answer. The history of a ticket keeps it.
func (s Snapshot) Asked() bool {
	return s.Status == StatusSucceeded && s.Verification != nil && s.Verification.AwaitingAnswer != nil
}
