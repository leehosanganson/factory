package restapi

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// dashboardThreadResponse is the Thread projection for dashboard callers. Everyone who may open the Thread
// sees its title. "Holders" below are its submitter and the person it is assigned to; see restjobs.HoldsThread.
type dashboardThreadResponse struct {
	GitHub           *restjobs.GitHubIssue  `json:"github_issue,omitempty"`
	GitHubNumber     int                    `json:"github_number,omitempty"`
	Review           *restjobs.TicketReview `json:"review,omitempty"`
	StepTurn         restjobs.StepTurn      `json:"step_turn,omitempty"`
	ActiveStep       string                 `json:"active_step,omitempty"`
	OwnerRevision    int64                  `json:"owner_revision,omitempty"`
	GitHubCheckState string                 `json:"github_check_state,omitempty"`
	GitHubReason     string                 `json:"github_check_reason,omitempty"`
	GitHubFailed     []string               `json:"github_failed,omitempty"`
	Correction       int                    `json:"correction,omitempty"`
	TicketTurn       string                 `json:"ticket_turn,omitempty"`
	Steps            []restjobs.TicketStep  `json:"steps,omitempty"`
	restjobs.BlockerFields
	OpenCriteria int            `json:"open_criteria,omitempty"`
	Step         *restjobs.Step `json:"step,omitempty"`
	// AssetID is the lasting ID every asset has, such as A-142. It is left out when the server cannot number it now.
	AssetID   string                `json:"asset_id,omitempty"`
	State     restjobs.ThreadState  `json:"state"`
	ID        string                `json:"id"`
	Status    restjobs.ThreadStatus `json:"status"`
	CreatedAt time.Time             `json:"created_at"`
	UpdatedAt time.Time             `json:"updated_at"`
	// UpdatedBy names who made the last change, or "you", when Factory knows it. Holders only.
	UpdatedBy string     `json:"updated_by,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	Completed *time.Time `json:"completed_at,omitempty"`
	Title     string     `json:"title,omitempty"`
	// Via names the connected agent that filed the ticket, and ViaFor its submitter, the person the agent acted for.
	// Only an opened ticket carries them.
	Via    string `json:"via,omitempty"`
	ViaFor string `json:"via_for,omitempty"`
	// Mine is true for a Thread the caller created or is assigned; see restjobs.HoldsThread.
	Mine          bool             `json:"mine,omitempty"`
	Project       string           `json:"project,omitempty"`
	Outcome       string           `json:"outcome,omitempty"`
	Failure       restjobs.Failure `json:"failure,omitempty"`
	FailureReason string           `json:"failure_reason,omitempty"`
	Agent         string           `json:"agent,omitempty"`
	RunAgent      string           `json:"run_agent,omitempty"`
	// Question previews the question a waiting Thread asks. Holders only.
	Question string `json:"question,omitempty"`
	// Stopping is true while a requested stop is still being applied. Holders only.
	Stopping bool `json:"stopping,omitempty"`
	// CanStop is true while the caller may stop the latest Job. Holders only.
	CanStop bool `json:"can_stop,omitempty"`
	// Queued is true while the latest Job is still waiting for a Worker. Holders only.
	Queued bool `json:"queued,omitempty"`
	// Waiting says that a queued Thread's agent is not available. Holders only; see waitingFor.
	Waiting string `json:"waiting,omitempty"`
	// PullRequest is the pull request a succeeded Job published. Holders only.
	PullRequest *ownerPullRequest `json:"pull_request,omitempty"`
	// Delivery says where a finished Thread's newest change went when it has no pull request:
	// "folder" or "download". Submitter only; see threadDelivery.
	Delivery any `json:"delivery,omitempty"`
	// threadCheckFields is the check state of a finished Thread.
	threadCheckFields
	// threadOwnerFields names the person responsible for the request. See threadOwnerFields.
	threadOwnerFields
	// threadDueDateFields are the calendar start and due dates, each omitted while it is not set.
	threadDueDateFields
	// threadBoardFields are the priority, labels, backlog and place on the board.
	threadBoardFields
	// Task is the ticket text of a Thread created without a run. Holders only.
	Task string `json:"task,omitempty"`
	// AssignedAgent is the agent assigned to the Thread, "automatic", or omitted when none is.
	// Others see the agent's friendly label instead of its name. Agent is the latest run's agent.
	AssignedAgent string `json:"assigned_agent,omitempty"`
}

// setTicketFields adds the ticket text and assigned agent; only holders see the text or the agent's name.
func (h *Handler) setTicketFields(row *dashboardThreadResponse, task, agent string, holds bool) {
	switch {
	case holds:
		row.Task, row.AssignedAgent = task, agent
	case agent == "" || agent == restjobs.AgentAutomatic:
		row.AssignedAgent = agent
	default:
		row.AssignedAgent = agentLabel(agent, h.agentStatuses())
	}
}

// threadCheckFields carries a finished Thread's check state without check details. Check is
// "not_checked" or "check_failed" when the check is not a clean pass, and "passed" with
// CheckCount, the number of checks, when every check passed. Both are omitted otherwise.
type threadCheckFields struct {
	Check      string `json:"check,omitempty"`
	CheckCount int    `json:"check_count,omitempty"`
}

// threadCheck derives the check state of a Thread from its Jobs, see restjobs.ThreadCheck.
func threadCheck(jobs []restjobs.Snapshot, status restjobs.ThreadStatus) threadCheckFields {
	check, count := restjobs.ThreadCheck(jobs, status)
	return threadCheckFields{Check: check, CheckCount: count}
}

// summaryCheck is the check state a Thread listing row already carries.
func summaryCheck(thread restjobs.ThreadSummary) threadCheckFields {
	return threadCheckFields{Check: thread.Check, CheckCount: thread.CheckCount}
}

type dashboardThreadPage struct {
	SupportsBacklog  bool                      `json:"supports_backlog"`
	Threads          []dashboardThreadResponse `json:"threads"`
	SnapshotSequence uint64                    `json:"snapshot_sequence"`
	NextSequence     uint64                    `json:"next_sequence,omitempty"`
	HasMore          bool                      `json:"has_more"`
}

type submitterThreadPage struct {
	SupportsBacklog bool                      `json:"supports_backlog"`
	Threads         []dashboardThreadResponse `json:"threads"`
	HasMore         bool                      `json:"has_more"`
	NextCursor      string                    `json:"next_cursor,omitempty"`
}

type dashboardThreadJobResponse struct {
	Proof        []restjobs.Proof `json:"proof,omitempty"`
	CanAccept    bool             `json:"can_accept,omitempty"`
	FolderResult *FolderResult    `json:"folder_result,omitempty"`
	ID           string           `json:"id"`
	Status       restjobs.Status  `json:"status"`
	CreatedAt    time.Time        `json:"created_at"`
	UpdatedAt    time.Time        `json:"updated_at"`
	// PullRequest is set only on an operator's Thread detail, and only while that
	// operator may approve that pull request; see approvablePullRequest.
	PullRequest *ownerPullRequest `json:"pull_request,omitempty"`
}

type dashboardThreadCreateResponse struct {
	Thread dashboardThreadResponse `json:"thread"`
	// Job is null for a Thread created without a run.
	Job      *dashboardThreadJobResponse `json:"job"`
	Replayed bool                        `json:"replayed"`
}

// dashboardThreadDetailResponse carries one projection per Job; see projectThreadJobs.
type dashboardThreadDetailResponse struct {
	criteriaFields
	Thread dashboardThreadResponse `json:"thread"`
	Jobs   []any                   `json:"jobs"`
	Goal   *goalRef                `json:"goal,omitempty"`
	// Assets are the lines of threadAssets.
	Assets []any `json:"assets,omitempty"`
}

type ownerRun struct {
	Usage        *restjobs.ModelUsage `json:"usage,omitempty"`
	ServiceLabel string               `json:"service_label"`
	Isolation    string               `json:"isolation"`
	// Model is left out for runs from before it was recorded.
	Model string `json:"model,omitempty"`
	restjobs.RunFacts
}

func projectRun(run *restjobs.RunSummary) *ownerRun {
	if run == nil {
		return nil
	}
	label := serviceLabel(run.Service)
	if label == "" {
		label = "Other AI service"
	}
	return &ownerRun{ServiceLabel: label, Isolation: run.Isolation, Model: run.Model, Usage: run.Usage, RunFacts: run.RunFacts}
}

type submitterDashboardJobResponse struct {
	Steps            []restjobs.Step           `json:"steps,omitempty"`
	FailureReason    string                    `json:"failure_reason,omitempty"`
	Run              *ownerRun                 `json:"run,omitempty"`
	RecordedProgress *restjobs.ProgressSummary `json:"recorded_progress,omitempty"`
	ID               string                    `json:"id"`
	// FolderResult names the projects-folder branch that holds this job's result, when it has one.
	FolderResult *FolderResult                  `json:"folder_result,omitempty"`
	Status       restjobs.Status                `json:"status"`
	CreatedAt    time.Time                      `json:"created_at"`
	UpdatedAt    time.Time                      `json:"updated_at"`
	Verification *restjobs.VerificationEvidence `json:"verification,omitempty"`
	// AgentName is the agent the Job ran on, or the one it asked for before it ran. Owners only.
	AgentName string `json:"agent_name,omitempty"`
	// RequestedAgent is the explicit agent the Job asked for; empty means Automatic. Owners only.
	RequestedAgent string `json:"requested_agent,omitempty"`
	// Agent is the label of the claimed agent or, before a claim, the requested agent.
	Agent string `json:"agent,omitempty"`
	// Waiting says why a queued Job has not started; see waitingFor.
	Waiting string `json:"waiting,omitempty"`
	// Stopping is true while a cancellation the owner asked for is still being applied.
	Stopping       bool   `json:"stopping,omitempty"`
	Reply          string `json:"reply,omitempty"`
	ReplyTruncated bool   `json:"reply_truncated,omitempty"`
	// AwaitingAnswer is the question the agent asked the owner; a follow-up answers it.
	AwaitingAnswer   *restjobs.AwaitingAnswer `json:"awaiting_answer,omitempty"`
	Changes          []restjobs.ChangedFile   `json:"changes,omitempty"`
	ChangesTruncated bool                     `json:"changes_truncated,omitempty"`
	// Notes are the project's notes the run was given, from the notebooks the reader may open.
	Notes       []restjobs.RunNote `json:"notes,omitempty"`
	NotesTotal  int                `json:"notes_total,omitempty"`
	PullRequest *ownerPullRequest  `json:"pull_request,omitempty"`
	// Download is true when the owner can download the change as a zip.
	Download         bool          `json:"download,omitempty"`
	DownloadLeftOut  int           `json:"download_left_out,omitempty"`
	DownloadTooLarge bool          `json:"download_too_large,omitempty"`
	Delivery         *deliveryView `json:"delivery,omitempty"`
}

// changerName is the shown name of who changed a ticket last. An unknown or removed one has none.
func (h *Handler) changerName(by restjobs.Changer, callerID string) string {
	switch {
	case by.Kind == restjobs.ChangerPerson && by.ID == callerID:
		return "you"
	case by.Kind == restjobs.ChangerPerson:
		return h.knownPersonName(by.ID)
	case by.Kind == restjobs.ChangerAgent:
		return agentLabel(by.ID, h.agentStatuses())
	case by.Kind == restjobs.ChangerVia:
		return by.ID
	}
	return ""
}

// Only configured labels can cross a sharing boundary, never a Worker-supplied ID.
func agentLabel(name string, statuses map[string]agentStatus) string {
	if name == restjobs.AgentAutomatic {
		return "Any agent"
	}
	return statuses[name].Label
}

// ownerPullRequest is the published pull request a Job's owner can open.
type ownerPullRequest struct {
	MergeBlocked string `json:"merge_blocked,omitempty"`
	additional   []ownerPullRequest
	branch       string
	lastOpen     bool
	Commit       string                          `json:"commit,omitempty"`
	Head         string                          `json:"head,omitempty"`
	URL          string                          `json:"url"`
	Number       int                             `json:"number"`
	Review       *restprovider.PullRequestReview `json:"review,omitempty"`
	// CanMerge is true when the viewer may approve, which merges the pull request.
	CanMerge bool `json:"can_merge,omitempty"`
	Update   bool `json:"update,omitempty"`
}

// Read only the latest or selected result, never board rows or shared links.
func (h *Handler) loadReview(ctx context.Context, job restjobs.Snapshot, pr *ownerPullRequest, background bool) {
	if pr == nil || job.Provider == nil {
		return
	}
	pr.Review = h.savedReview(ctx, job, pr, background)
	if pr.Review != nil {
		pr.Head = pr.Review.Head
	}
}

// githubPublisherFor is the server-side GitHub client for a Job's pull request:
// the configured publisher, or the connected project's. Reviews and merges use it,
// so neither ever takes a repository or token from the client. It may be nil.
func (h *Handler) githubPublisherFor(job restjobs.Snapshot) *restprovider.GitHubPublisher {
	if job.Provider == nil || job.Provider.Provider != restjobs.ProviderGitHub {
		return nil
	}
	publisher := h.config.GitHubReviewer
	if h.github != nil {
		if _, static := h.config.RepositoryAliases[job.Request.Repository]; !static {
			publisher = h.github.projectReviewer(job.Request.Repository, job.Provider.Repository)
		}
	}
	return publisher
}

func (h *Handler) checkHead(ctx context.Context, job restjobs.Snapshot) string {
	p := job.Provider
	if p == nil {
		return ""
	}
	// Do not prime the dashboard cache before the checker has run.
	const run = "check"
	var review *restprovider.PullRequestReview
	if p.Provider == restjobs.ProviderGitLab {
		review = h.config.GitLabReviewer.ReviewFresh(ctx, p.Repository, p.Number, p.URL, run)
	} else {
		review = h.githubPublisherFor(job).ReviewFresh(ctx, p.Repository, p.Number, run)
	}
	if !review.MatchesDelivery(p.Repository, p.Number, p.Branch) || !restprovider.ValidHeadSHA(review.Head) {
		return ""
	}
	return review.Head
}

type ownerSpecification struct {
	Repository string `json:"repository"`
	Task       string `json:"task"`
}

type submitterThreadJobResponse struct {
	Proof     []restjobs.Proof `json:"proof,omitempty"`
	Computer  string           `json:"computer,omitempty"`
	Fresh     *freshChoice     `json:"fresh,omitempty"`
	CanAccept bool             `json:"can_accept,omitempty"`
	submitterDashboardJobResponse
	Specification ownerSpecification `json:"specification"`
	// Interrupted is true while a running Job that a restart cut off waits for an operator.
	Interrupted bool `json:"interrupted,omitempty"`
	// CanStop is true when this viewer may stop the Job, which has not ended.
	CanStop bool `json:"can_stop,omitempty"`
}

type dashboardThreadAppendResponse struct {
	Thread   dashboardThreadResponse    `json:"thread"`
	Job      dashboardThreadJobResponse `json:"job"`
	Replayed bool                       `json:"replayed"`
}

// Redacted cards show the outcome and known agent label. Holders also see the question; only the submitter sees
// the agent ID. Failure reasons are fixed public sentences.
func (h *Handler) setLatestJob(row *dashboardThreadResponse, thread restjobs.ThreadSummary, callerID string, mine, holds bool) {
	if row.Title != "" {
		row.Step = thread.Step
	}
	thread.Status = row.Status
	thread.Queued = holds && thread.Queued
	row.State = restjobs.DeriveThreadState(thread)
	switch thread.LatestStatus {
	case restjobs.StatusFailed:
		row.Outcome = "failed"
		row.Failure, row.FailureReason = thread.Failure, thread.Failure.Reason()
	case restjobs.StatusCanceled:
		row.Outcome = "stopped"
	}
	statuses := h.agentStatuses()
	row.RunAgent = agentLabel(thread.LatestAgent, statuses)
	row.Agent = row.RunAgent
	if thread.LatestAgent == "" && (thread.LatestStatus == restjobs.StatusQueued || thread.LatestStatus == restjobs.StatusRunning) {
		row.RunAgent = agentLabel(restjobs.AgentAutomatic, statuses)
	}
	if mine {
		row.Agent = thread.LatestAgent
	}
	if holds {
		row.GitHubCheckState, row.GitHubReason = thread.GitHubCheckState, thread.GitHubReason
		row.GitHubFailed, row.Correction = thread.GitHubFailed, thread.Correction
		row.StepTurn, row.TicketTurn = thread.StepTurn, thread.TicketTurn
		row.ActiveStep, row.OwnerRevision = thread.ActiveStep, thread.OwnerRevision
		row.Stopping, row.Queued = thread.Stopping, thread.Queued
		row.Question = thread.Question
		if thread.Queued && !thread.Stopping {
			row.Waiting = waitingFor(thread.LatestAgent, row.RunAgent, statuses)
			if row.Waiting == "" && thread.LatestNoPublish {
				row.Waiting = h.noPublishWait(thread.LatestAgent)
			}
			if row.Waiting == "" {
				// Anyone but the operator of the dashboard is asked for access to the project.
				role := "submitter"
				if callerID == h.config.DashboardOperatorID {
					role = "operator"
				}
				person := h.viewerOf(restserver.Principal{ID: callerID, Role: role})
				row.Waiting = h.placeWait(thread.LatestJob, thread.LatestAgent, thread.LatestRepository, func() (restjobs.Snapshot, error) { return person.Job(thread.LatestJob) })
			}
		}
	}
}

// canStopLatest follows the Stop action: a Thread's submitter stops any run on it, the person it is assigned to only their own.
func canStopLatest(thread restjobs.ThreadSummary, callerID string) bool {
	return thread.LatestStatus != "" && !thread.LatestStatus.Terminal() &&
		restjobs.ReadsThreadJob(callerID, thread.Submitter, thread.Owner, thread.LatestSubmitter)
}

// projectDashboardThreadSummaries projects a listing for callerID. A Thread the caller does not hold keeps the
// redacted card projection. Every row names its owner.
func (h *Handler) projectDashboardThreadSummaries(threads []restjobs.ThreadSummary, callerID string) []dashboardThreadResponse {
	var ids, failed []string
	for _, thread := range threads {
		if restjobs.HoldsThread(callerID, thread.Submitter, thread.Owner) && thread.LatestStatus == restjobs.StatusFailed && thread.CompletedAt == nil {
			failed = append(failed, thread.LatestJob)
		}
		if job := thread.Result; job != nil && thread.Submitter == callerID && job.Status.Terminal() {
			ids = append(ids, job.ID)
		}
	}
	deliveries := h.deliveries(context.Background(), failed, callerID == h.config.DashboardOperatorID)
	downloads := h.downloads.available(context.Background(), ids)
	assets := h.ticketAssetIDs(threads)
	result := make([]dashboardThreadResponse, 0, len(threads))
	for _, thread := range threads {
		row := dashboardThreadResponse{BlockerFields: thread.BlockerFields, AssetID: assets[thread.ID], ID: thread.ID, Status: thread.Status, CreatedAt: thread.CreatedAt, UpdatedAt: thread.UpdatedAt, StartedAt: thread.StartedAt, Completed: thread.CompletedAt, Title: thread.Title, threadCheckFields: summaryCheck(thread), threadOwnerFields: h.threadOwner(thread.Owner, callerID), threadDueDateFields: threadDueDateFields{DueDate: thread.DueDate, StartDate: thread.StartDate}, threadBoardFields: summaryBoardFields(thread)}
		mine := callerID != "" && thread.Submitter == callerID
		holds := restjobs.HoldsThread(callerID, thread.Submitter, thread.Owner)
		h.setLatestJob(&row, thread, callerID, mine, holds)
		h.setTicketFields(&row, thread.Task, thread.Agent, holds)
		if thread.GitHub != nil {
			row.GitHubNumber = thread.GitHub.Number
			row.Task = ""
		}
		if holds {
			row.UpdatedBy = h.changerName(thread.UpdatedBy, callerID)
			row.Mine = true
			row.CanStop = canStopLatest(thread, callerID)
			row.Project = thread.Repository
			if thread.PullRequest != nil {
				row.PullRequest = &ownerPullRequest{URL: thread.PullRequest.URL, Number: thread.PullRequest.Number}
			}
		}
		if mine {
			if dest := h.threadDelivery(thread, downloads); dest != "" {
				row.Delivery = dest
			}
		}
		if d := deliveries[thread.LatestJob]; d != nil {
			if !restjobs.ReadsThreadJob(callerID, thread.Submitter, thread.Owner, thread.LatestSubmitter) {
				d.Result = nil
			}
			row.Delivery = d
		}
		result = append(result, row)
	}
	return result
}

// Thread deliveries a finished card names when its newest change has no pull request.
const (
	threadDeliveryFolder   = "folder"
	threadDeliveryDownload = "download"
)

// threadDelivery follows the request page's delivery line for a finished Thread whose
// newest change has no pull request: "folder" when the change is saved in the projects
// folder, "download" when it is a zip to download. It is empty otherwise, and for a notebook.
func (h *Handler) threadDelivery(thread restjobs.ThreadSummary, downloads map[string]bool) string {
	job := thread.Result
	if thread.Status != restjobs.ThreadStatusDone || job == nil || thread.PullRequest != nil {
		return ""
	}
	if job.Verification != nil && slices.Contains(job.Verification.Limitations, restjobs.LimitationNotebookChecksSkipped) {
		return ""
	}
	if h.folderResultFor(*job) != nil {
		return threadDeliveryFolder
	}
	if downloads[job.ID] {
		return threadDeliveryDownload
	}
	return ""
}

// filedFor is the name of the person a connected agent filed the ticket for, or "" for a ticket no agent filed.
func (h *Handler) filedFor(thread restjobs.Thread) string {
	if thread.Via == "" {
		return ""
	}
	return h.PersonName(thread.Submitter)
}

func (h *Handler) projectDashboardThread(snapshot restjobs.ThreadSnapshot, callerID string) dashboardThreadResponse {
	thread := snapshot.Thread
	row := dashboardThreadResponse{
		BlockerFields: snapshot.Thread.BlockerFields,
		AssetID:       h.ticketAssetID(thread.ID), ID: thread.ID, Via: thread.Via, ViaFor: h.filedFor(thread), Status: thread.Status, CreatedAt: thread.CreatedAt, UpdatedAt: thread.UpdatedAt,
		StartedAt: thread.StartedAt, Completed: thread.CompletedAt, Title: restjobs.SnapshotTitle(snapshot), threadCheckFields: threadCheck(snapshot.Current().Jobs, thread.Status),
		threadOwnerFields:   h.threadOwner(thread.Owner, callerID),
		threadDueDateFields: threadDueDateFields{DueDate: thread.DueDate, StartDate: thread.StartDate},
		threadBoardFields:   boardFields(thread),
	}
	// Keep the card fields the listing sends, so opening a request never moves its card to another lane.
	summary := restjobs.SummarizeThread(snapshot)
	mine := callerID != "" && summary.Submitter == callerID
	holds := restjobs.HoldsThread(callerID, thread.Submitter, thread.Owner)
	h.setLatestJob(&row, summary, callerID, mine, holds)
	h.setTicketFields(&row, thread.Task, thread.Agent, holds)
	if thread.GitHub != nil {
		row.GitHubNumber = thread.GitHub.Number
		row.GitHub = thread.GitHub
		row.Task = ""
	}
	if holds {
		row.Steps = snapshot.Steps
		if len(snapshot.Steps) > 0 {
			review := snapshot.ReviewDecision()
			row.Review = &review
		}
		if n := len(row.Steps); n > 0 && row.Steps[n-1].State == restjobs.StatusQueued {
			step := &row.Steps[n-1]
			step.WaitReason = h.ticketStepWait(*step, summary.LatestRepository)
		}
		row.UpdatedBy = h.changerName(thread.UpdatedBy, callerID)
		row.Mine = true
		row.CanStop = canStopLatest(summary, callerID)
		row.Project = summary.Repository
	}
	return row
}

func (h *Handler) ticketStepWait(step restjobs.TicketStep, project string) string {
	owner, err := h.filesOwner(step.JobID, project)
	if err != nil {
		return "worker_unavailable"
	}
	limited := h.limitedProject(project)
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	reason := "agent_unavailable"
	if step.Kind == "task" {
		reason = "needs_task_worker"
		if owner != "" {
			reason = "waiting_for_files_worker"
		}
	}
	for id, worker := range h.harness.isolation {
		if worker.offer == nil || !h.workerThereLocked(id) || !slices.Contains(worker.offer.agents, step.Agent) {
			continue
		}
		if h.harness.compute[id].paused || limited && !worker.sandboxed || !slices.Contains(worker.offer.projects, project) ||
			owner != "" && owner != id && (h.workerThereLocked(owner) || !slices.Contains(worker.former, owner)) {
			if reason == "agent_unavailable" {
				reason = "worker_unavailable"
			}
			continue
		}
		if step.Kind == "task" {
			if worker.ticketTasks {
				return ""
			}
			reason = "needs_task_worker"
			continue
		}
		if worker.ticketSteps {
			return ""
		}
		reason = "needs_step_worker"
	}
	return reason
}

func projectDashboardThreadJob(job restjobs.Snapshot) dashboardThreadJobResponse {
	return dashboardThreadJobResponse{ID: job.ID, Status: job.Status, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt}
}

// projectThreadJobs projects a Thread's Jobs for a caller who may open it with controls. The Thread's submitter
// sees every Job in full, and anyone sees the Jobs they started in full. Of other people's Jobs, the person the
// Thread is assigned to sees the outcome, as a teammate does, and an operator only the status.
// Only the selected pull request carries its review and whether the caller may merge it.
func (h *Handler) projectThreadJobs(ctx context.Context, snapshot restjobs.ThreadSnapshot, caller restserver.Principal) []any {
	var ids []string
	for _, job := range snapshot.Jobs {
		if job.Status.Terminal() && seesWholeJob(snapshot.Thread, job, caller.ID) {
			ids = append(ids, job.ID)
		}
	}
	proof := h.ticketProof(ctx, snapshot, caller.ID)
	downloads := h.downloads.available(ctx, ids)
	copies := h.visibleCopies(ctx, ids)
	jobs := make([]any, 0, len(snapshot.Jobs))
	statuses := h.agentStatuses()
	holds := restjobs.HoldsThread(caller.ID, snapshot.Thread.Submitter, snapshot.Thread.Owner)
	decision := h.ticketReview(snapshot, caller)
	folderJob, folderResult := h.threadFolderResult(decision)
	pr := decision.pr
	// A linked review may need fresh state without being an approval target.
	var linkedID string
	shown := snapshot.Current()
	if pr == nil && len(shown.Steps) == 0 {
		if result := decision.published; result != nil && (result.Provider.Provider == restjobs.ProviderGitLab || decision.Result.Request.NoPublish) {
			linkedID = result.ID
		}
	}
	delivered := shown.DeliveredResult()
	fresh := h.freshChoice(ctx, snapshot, caller.ID, nil)
	newest := snapshot.NewestInLines()
	for index, job := range snapshot.Jobs {
		latest := newest[job.ID]
		selected := decision.merge && job.ID == pr.ID
		if selected {
			job = *pr
		}
		var pullRequest *ownerPullRequest
		var projected any
		var folder *FolderResult
		if job.ID == folderJob {
			folder = folderResult
		}
		var delivery *deliveryView
		if latest && holds && job.Status == restjobs.StatusFailed {
			if line := snapshot.LineOf(job.ID); !line.PersonalWork() && line.StepTurn() != restjobs.NobodyTurn {
				delivery = h.delivery(ctx, job.ID, caller.Role == "operator")
			}
			if delivery != nil && snapshot.Thread.CompletedAt != nil {
				// The work is still on its computer, but a completed Thread sends nothing (see deliveryRoute).
				delivery.CanRetry, delivery.CanCheck, delivery.CanAllow = false, false, false
			}
		}
		canAccept := decision.accept && job.ID == decision.Result.ID
		switch {
		case seesWholeJob(snapshot.Thread, job, caller.ID):
			full := projectSubmitterThreadJob(job, statuses)
			full.Proof = proof[job.ID]
			if latest && job.Worker != nil && index > 0 && job.Request.Agent != "" {
				h.harness.mu.Lock()
				if a := h.harness.agents[job.Request.Agent]; a != nil && a.moved != 0 {
					full.Computer = h.harness.compute[job.Worker.WorkerID].name
					if full.Computer == "" {
						full.Computer = job.Worker.WorkerID
					}
				}
				h.harness.mu.Unlock()
			}
			full.Waiting = h.waitingRun(job, full.Waiting)
			if fresh != nil && fresh.Job == job.ID {
				full.Fresh = fresh
				full.Waiting = "Waiting for files on " + fresh.Source
			}
			full.CanAccept = canAccept
			full.FolderResult = folder
			full.CanStop = !job.Status.Terminal()
			if caller.Role == "operator" {
				// An operator keeps the check descriptions that the submitter projection removes.
				full.Verification = operatorTerminalVerification(job)
			}
			h.showCheckComputer(full.Verification, job.Worker, caller.Role == "operator")
			full.Interrupted, full.Download = h.interrupted(job), downloads[job.ID]
			info := copies[job.ID]
			full.DownloadLeftOut = info.LeftOut
			full.DownloadTooLarge = info.TooLarge
			full.Delivery = delivery
			projected, pullRequest = full, full.PullRequest
		case holds:
			outcome := projectTeammateThreadJob(job, false)
			h.showCheckComputer(outcome.Verification, job.Worker, caller.Role == "operator")
			outcome.Proof = proof[job.ID]
			outcome.Interrupted = h.interrupted(job)
			if delivery != nil {
				delivery.Result = nil
			}
			outcome.Delivery = delivery
			outcome.CanAccept = canAccept
			outcome.FolderResult = folder
			if job.AwaitingAnswer() {
				outcome.AwaitingAnswer = job.Verification.AwaitingAnswer
			}
			projected, pullRequest = outcome, outcome.PullRequest
		default:
			redacted := projectDashboardThreadJob(job)
			redacted.Proof = proof[job.ID]
			if selected {
				redacted.PullRequest = h.approvablePullRequest(ctx, job)
			}
			if mayApprove(snapshot.Thread, caller) {
				redacted.CanAccept = canAccept
				redacted.FolderResult = folder
			}
			projected = redacted
		}
		if pullRequest != nil && restprovider.ValidHeadSHA(job.Provider.Commit) {
			pullRequest.Commit = job.Provider.Commit
		}
		current := delivered != nil && delivered.ID == job.ID
		if pullRequest != nil && (latest || selected || linkedID == job.ID || current) {
			requests := h.resultReviews(ctx, job)
			*pullRequest = requests[0]
			pullRequest.additional = requests[1:]
			if current {
				step := shown.Steps[len(shown.Steps)-1]
				if step.Report != nil && !step.Report.Stale {
					h.markCheckedHead(ctx, step, pullRequest.Head)
				}
			}
			if pullRequest.MergeBlocked == "pending" && len(requests) == 1 || !latest || snapshot.Thread.CompletedAt != nil {
				pullRequest.MergeBlocked = ""
			} else if pullRequest.MergeBlocked == "" && snapshot.OpenCriteria > 0 {
				pullRequest.MergeBlocked = "criteria"
			}
			h.nameMerge(ctx, snapshot.Thread.ID, pullRequest)
			pullRequest.Update = selected && h.offerUpdate(snapshot, caller, job, pullRequest.Review)
			pullRequest.CanMerge = selected && h.canMerge(job, pullRequest) && (len(shown.Steps) == 0 || pullRequest.Head != "")
		}
		jobs = append(jobs, projected)
	}
	return jobs
}

// A completion alone can be Mark done. Only a server-written merge record names a Factory approver.
func (h *Handler) nameMerge(ctx context.Context, threadID string, pr *ownerPullRequest) {
	if pr.Review == nil || pr.Review.State != "merged" {
		return
	}
	if author, _ := h.mergeAuthor(ctx, threadID, pr.Number); author != "" {
		pr.Review.FactoryBy = h.PersonName(author)
		pr.Review.By = ""
	}
}

// seesWholeJob includes the request, reply and agent.
func seesWholeJob(thread restjobs.Thread, job restjobs.Snapshot, callerID string) bool {
	return restjobs.ReadsThreadJob(callerID, thread.Submitter, thread.Owner, job.Submitter)
}

// outcomesOnly is a Thread for an API token caller: other people's Jobs keep their status, checks and pull
// request, without the request, worker, progress or errors.
func outcomesOnly(snapshot restjobs.ThreadSnapshot, callerID string) restjobs.ThreadSnapshot {
	jobs := make([]restjobs.Snapshot, len(snapshot.Jobs))
	for i, job := range snapshot.Jobs {
		if !seesWholeJob(snapshot.Thread, job, callerID) {
			outcome := restjobs.Snapshot{ID: job.ID, Submitter: job.Submitter, Status: job.Status, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt, Verification: terminalVerification(job)}
			outcome.Request.Repository = job.Request.Repository
			if job.Status == restjobs.StatusSucceeded {
				outcome.Provider = job.Provider
			}
			job = outcome
		}
		jobs[i] = job
	}
	snapshot.Jobs = jobs
	return snapshot
}

// interrupted reports whether job is still running only because a restart cut it
// off. It uses the same recovery classification as the Thread status, so the Job
// and the board card agree. Factory does not run such a Job again by itself.
func (h *Handler) interrupted(job restjobs.Snapshot) bool {
	classifier, ok := h.manager.(restjobs.RecoveryClassifier)
	return ok && job.Status == restjobs.StatusRunning && classifier.RecoveryNeeded(job.ID)
}

// working reports a queued or running run. One that a restart interrupted waits for the operator and holds nothing back.
func (h *Handler) working(job restjobs.Snapshot) bool {
	return !job.Status.Terminal() && !h.interrupted(job)
}

func projectSubmitterThreadJob(job restjobs.Snapshot, statuses map[string]agentStatus) submitterThreadJobResponse {
	return submitterThreadJobResponse{
		submitterDashboardJobResponse: projectSubmitterDashboardJob(job, statuses),
		Specification:                 ownerSpecification{Repository: job.Request.Repository, Task: job.Request.Task},
	}
}

func projectSubmitterDashboardJob(job restjobs.Snapshot, statuses map[string]agentStatus) submitterDashboardJobResponse {
	result := submitterDashboardJobResponse{Steps: job.Steps, ID: job.ID, FailureReason: job.Failure().Reason(), Status: job.Status, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt, Verification: terminalVerification(job), Stopping: !job.Status.Terminal() && job.CancellationRequested}
	result.RequestedAgent = job.Request.Agent
	result.AgentName = job.ClaimedAgent
	if result.AgentName == "" {
		result.AgentName = job.Request.Agent
	}
	result.Agent = agentLabel(result.AgentName, statuses)
	if job.Status == restjobs.StatusQueued && !job.CancellationRequested {
		result.Waiting = waitingFor(job.Request.Agent, agentLabel(job.Request.Agent, statuses), statuses)
	}
	if job.Progress != nil {
		stage, state := job.Progress.Stage, job.Progress.State
		validStage := stage == "requirements" || stage == "implement" || stage == "review" || stage == "document"
		validState := state == "started" || state == "completed" || state == "failed"
		if validStage && validState {
			result.RecordedProgress = &restjobs.ProgressSummary{Stage: stage, State: state}
		}
	}
	if (job.Status == restjobs.StatusSucceeded || job.Status == restjobs.StatusFailed) && job.Verification != nil {
		result.Reply, result.ReplyTruncated = ticketReply(job), job.Verification.ReplyTruncated
		if job.Status == restjobs.StatusSucceeded {
			result.AwaitingAnswer = job.Verification.AwaitingAnswer
		}
	}
	if job.Status.Terminal() && job.Verification != nil {
		result.Run = projectRun(job.Verification.Run)
		result.Changes, result.ChangesTruncated = job.Verification.Changes, job.Verification.ChangesTruncated
		result.Notes, result.NotesTotal = job.Verification.Notes, job.Verification.NotesTotal()
	}
	// The published pull request is shown to the owner only once the Job succeeded.
	if job.Status == restjobs.StatusSucceeded && job.Provider != nil && job.Provider.URL != "" {
		result.PullRequest = &ownerPullRequest{URL: job.Provider.URL, Number: job.Provider.Number}
	}
	return result
}

// waitingFor says that queued work waits because its agent, or every agent when
// it names none, is not available. It is empty when an agent can take the work.
func waitingFor(agent, label string, statuses map[string]agentStatus) string {
	if agent != "" {
		if statuses[agent].Ready {
			return ""
		}
		if label == "" {
			label = "The agent"
		}
		if statuses[agent].Removed {
			return label + " was removed. Choose another agent."
		}
		return label + " is not available right now. This starts when it is back."
	}
	for _, status := range statuses {
		if status.Ready {
			return ""
		}
	}
	// A server without named agents does not know which agent takes the work.
	if len(statuses) == 0 {
		return ""
	}
	return "No agent is available right now. This starts when one is back."
}

func ticketReply(job restjobs.Snapshot) string {
	reply := shownReply(job.Verification)
	if job.Request.NoPublish && len(job.Verification.Changes) > 0 {
		count := fmt.Sprintf("%d project files", len(job.Verification.Changes))
		if job.Verification.ChangesTruncated {
			count = "at least " + count
		} else if len(job.Verification.Changes) == 1 {
			count = "1 project file"
		}
		reply = strings.TrimSpace(reply + "\n\nChanges to " + count + " were not published.")
	}
	return reply
}

// shownReply is the agent's reply as people read it. Workers remove the ask
// marker now; replies stored before that still carry it.
func shownReply(evidence *restjobs.VerificationEvidence) string {
	question := ""
	if evidence.AwaitingAnswer != nil {
		question = evidence.AwaitingAnswer.Question
	}
	return harness.HideAskMarkers(evidence.Reply, question)
}

// terminalVerification is the evidence a submitter or teammate sees. It never
// carries check descriptions, because they can hold operator command lines.
// It keeps what the checks printed, so use it only where the changed lines are sent too.
func terminalVerification(job restjobs.Snapshot) *restjobs.VerificationEvidence {
	evidence := operatorTerminalVerification(job)
	if evidence != nil {
		for index := range evidence.Checks {
			evidence.Checks[index].Description = ""
		}
	}
	return evidence
}

// operatorTerminalVerification is terminalVerification for an operator, with check descriptions kept.
func operatorTerminalVerification(job restjobs.Snapshot) *restjobs.VerificationEvidence {
	if job.Status.Terminal() && job.Verification != nil {
		evidence := *job.Verification
		evidence.Reply, evidence.ReplyTruncated, evidence.Report = "", false, nil
		evidence.Failure = ""
		evidence.Run = nil
		evidence.AwaitingAnswer = nil
		evidence.Changes, evidence.ChangesTruncated = nil, false
		evidence.Notes, evidence.NotesLeftOut = nil, nil
		evidence.Checks = slices.Clone(evidence.Checks)
		for index := range evidence.Checks {
			evidence.Checks[index].Confirmed = nil
		}
		return &evidence
	}
	return nil
}

func (h *Handler) showCheckComputer(evidence *restjobs.VerificationEvidence, worker *restjobs.WorkerSummary, operator bool) {
	if evidence == nil || worker == nil {
		return
	}
	for index, check := range evidence.Checks {
		if check.Setup == nil {
			continue
		}
		setup := *check.Setup
		h.harness.mu.Lock()
		setup.WorkerName = h.harness.compute[worker.WorkerID].name
		h.harness.mu.Unlock()
		if operator {
			setup.WorkerID = worker.WorkerID
			setup.WorkerName = cmp.Or(setup.WorkerName, worker.WorkerID)
		}
		evidence.Checks[index].Setup = &setup
	}
}
