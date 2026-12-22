package restapi

import (
	"context"
	"slices"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
)

// dashboardThreadResponse is the Thread projection for dashboard callers. Title is
// set only when the caller owns the Thread's first Job; every other projection
// leaves it empty so it is omitted.
type dashboardThreadResponse struct {
	ID            string                `json:"id"`
	Status        restjobs.ThreadStatus `json:"status"`
	CreatedAt     time.Time             `json:"created_at"`
	UpdatedAt     time.Time             `json:"updated_at"`
	Completed     *time.Time            `json:"completed_at,omitempty"`
	Title         string                `json:"title,omitempty"`
	Project       string                `json:"project,omitempty"`
	Outcome       string                `json:"outcome,omitempty"`
	FailureReason string                `json:"failure_reason,omitempty"`
	Agent         string                `json:"agent,omitempty"`
	// Question previews the question a waiting Thread asks. Submitter only, like the question itself.
	Question string `json:"question,omitempty"`
	// Stopping is true while a stop the owner requested is still being applied.
	Stopping bool `json:"stopping,omitempty"`
	// Queued is true while the owner's latest Job is still waiting for a Worker.
	Queued bool `json:"queued,omitempty"`
	// Waiting says that a queued Thread's agent is not available. Submitter only; see waitingFor.
	Waiting string `json:"waiting,omitempty"`
	// PullRequest is the pull request a succeeded Job published. Owners only.
	PullRequest *ownerPullRequest `json:"pull_request,omitempty"`
	// Delivery says where a finished Thread's newest change went when it has no pull request:
	// "folder" or "download". Owners only; see threadDelivery.
	Delivery string `json:"delivery,omitempty"`
	// threadCheckFields is the check state of a finished Thread.
	threadCheckFields
	// threadOwnerFields names the person responsible for the request. It is a label only.
	threadOwnerFields
	// threadDueDateFields is the calendar due date, omitted while none is set.
	threadDueDateFields
	// threadBoardFields are the priority, the labels and the place on the board.
	threadBoardFields
	// Task is the ticket text of a Thread created without a run. Submitter only.
	Task string `json:"task,omitempty"`
	// AssignedAgent is the agent assigned to the Thread, "automatic", or omitted when none is.
	// Others see the agent's friendly label instead of its name. Agent is the latest run's agent.
	AssignedAgent string `json:"assigned_agent,omitempty"`
}

// setTicketFields adds the ticket text and assigned agent; only the submitter sees the text or the agent's name.
func (h *Handler) setTicketFields(row *dashboardThreadResponse, task, agent string, mine bool) {
	switch {
	case mine:
		row.Task, row.AssignedAgent = task, agent
	case agent == restjobs.AgentAutomatic:
		row.AssignedAgent = agent
	default:
		row.AssignedAgent = h.sharedAgentLabel(agent)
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
	Threads          []dashboardThreadResponse `json:"threads"`
	SnapshotSequence uint64                    `json:"snapshot_sequence"`
	NextSequence     uint64                    `json:"next_sequence,omitempty"`
	HasMore          bool                      `json:"has_more"`
}

type submitterThreadPage struct {
	Threads    []dashboardThreadResponse `json:"threads"`
	HasMore    bool                      `json:"has_more"`
	NextCursor string                    `json:"next_cursor,omitempty"`
}

type dashboardThreadJobResponse struct {
	ID        string          `json:"id"`
	Status    restjobs.Status `json:"status"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	// PullRequest is set only on an operator's Thread detail, and only while that
	// operator may approve the latest Job's pull request; see approvablePullRequest.
	PullRequest *ownerPullRequest `json:"pull_request,omitempty"`
}

type dashboardThreadCreateResponse struct {
	Thread dashboardThreadResponse `json:"thread"`
	// Job is null for a Thread created without a run.
	Job      *dashboardThreadJobResponse `json:"job"`
	Replayed bool                        `json:"replayed"`
}

// dashboardThreadDetailResponse carries either the redacted dashboardThreadJobResponse
// or, for Jobs the calling operator owns, the submitterThreadJobResponse projection.
type dashboardThreadDetailResponse struct {
	Thread dashboardThreadResponse `json:"thread"`
	Jobs   []any                   `json:"jobs"`
	Goal   *goalRef                `json:"goal,omitempty"`
}

type ownerRun struct {
	ServiceLabel string `json:"service_label"`
	Isolation    string `json:"isolation"`
}

func projectRun(run *restjobs.RunSummary) *ownerRun {
	if run == nil {
		return nil
	}
	label := serviceLabel(run.Service)
	if label == "" {
		label = "the AI service set in Settings"
	}
	return &ownerRun{ServiceLabel: label, Isolation: run.Isolation}
}

type submitterDashboardJobResponse struct {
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
	// Agent is the friendly name of the agent that ran the Job, such as "Claude Code".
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
	PullRequest      *ownerPullRequest        `json:"pull_request,omitempty"`
	// Download is true when the owner can download the change as a zip.
	Download bool `json:"download,omitempty"`
}

// agentWords is the friendly label for an agent, or its name when the Controller does not know it.
func agentWords(name string, statuses map[string]agentStatus) string {
	if status, ok := statuses[name]; ok {
		return status.Label
	}
	return name
}

// ownerPullRequest is the published pull request a Job's owner can open.
type ownerPullRequest struct {
	URL    string                          `json:"url"`
	Number int                             `json:"number"`
	Review *restprovider.PullRequestReview `json:"review,omitempty"`
	// CanMerge is true when the viewer may approve, which merges the pull request.
	CanMerge bool `json:"can_merge,omitempty"`
}

// Enrich only the latest owner result, never board rows, shared links or earlier attempts.
func (h *Handler) loadReview(ctx context.Context, job restjobs.Snapshot, pr *ownerPullRequest) {
	if pr == nil || job.Provider == nil || job.Provider.Provider != restjobs.ProviderGitHub {
		return
	}
	pr.Review = h.githubPublisherFor(job).Review(ctx, job.Provider.Repository, pr.Number)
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

type ownerSpecification struct {
	Repository string `json:"repository"`
	Task       string `json:"task"`
}

type submitterThreadJobResponse struct {
	submitterDashboardJobResponse
	Specification ownerSpecification `json:"specification"`
	// Interrupted is true while a running Job that a restart cut off waits for an operator.
	Interrupted bool `json:"interrupted,omitempty"`
}

type submitterDashboardJobPageResponse struct {
	Thread dashboardThreadResponse      `json:"thread"`
	Jobs   []submitterThreadJobResponse `json:"jobs"`
	Goal   *goalRef                     `json:"goal,omitempty"`
}

type dashboardThreadAppendResponse struct {
	Thread   dashboardThreadResponse    `json:"thread"`
	Job      dashboardThreadJobResponse `json:"job"`
	Replayed bool                       `json:"replayed"`
}

// Redacted cards show the outcome and known agent label, never an agent ID, failure reason or question.
func (h *Handler) setLatestJob(row *dashboardThreadResponse, thread restjobs.ThreadSummary, mine bool) {
	switch thread.LatestStatus {
	case restjobs.StatusFailed:
		row.Outcome = "failed"
		if mine && thread.SandboxUnavailable {
			row.FailureReason = "Sandbox or AI service unavailable"
		}
	case restjobs.StatusCanceled:
		row.Outcome = "stopped"
	}
	if mine {
		row.Agent = thread.LatestAgent
		row.Question = thread.Question
		if thread.Queued && !thread.Stopping {
			row.Waiting = waitingFor(thread.LatestAgent, h.agentStatuses())
		}
	} else {
		row.Agent = h.sharedAgentLabel(thread.LatestAgent)
	}
}

func (h *Handler) sharedAgentLabel(id string) string {
	if id == "" {
		return ""
	}
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	if agent := h.harness.agents[id]; agent != nil && agent.adapter != "" {
		return HarnessAgentLabel(agent.adapter)
	}
	return ""
}

// projectDashboardThreadSummaries exposes a Thread title only to ownerID, the
// principal whose Thread listing this is. Threads submitted by anyone else keep
// the redacted card projection. Every row names its owner.
func (h *Handler) projectDashboardThreadSummaries(threads []restjobs.ThreadSummary, ownerID string) []dashboardThreadResponse {
	result := make([]dashboardThreadResponse, 0, len(threads))
	for _, thread := range threads {
		row := dashboardThreadResponse{ID: thread.ID, Status: thread.Status, CreatedAt: thread.CreatedAt, UpdatedAt: thread.UpdatedAt, Completed: thread.CompletedAt, threadCheckFields: summaryCheck(thread), threadOwnerFields: h.threadOwner(thread.Owner, ownerID), threadDueDateFields: threadDueDateFields{DueDate: thread.DueDate}, threadBoardFields: summaryBoardFields(thread)}
		mine := ownerID != "" && thread.Submitter == ownerID
		h.setLatestJob(&row, thread, mine)
		h.setTicketFields(&row, thread.Task, thread.Agent, mine)
		if mine {
			row.Project = thread.Repository
			row.Title = thread.Title
			row.Stopping, row.Queued = thread.Stopping, thread.Queued
			if thread.PullRequest != nil {
				row.PullRequest = &ownerPullRequest{URL: thread.PullRequest.URL, Number: thread.PullRequest.Number}
			}
			row.Delivery = h.threadDelivery(thread)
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
func (h *Handler) threadDelivery(thread restjobs.ThreadSummary) string {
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
	if h.jobHasDownload(*job) {
		return threadDeliveryDownload
	}
	return ""
}

// threadTitleFor returns the Thread title when ownerID submitted the Thread.
func threadTitleFor(snapshot restjobs.ThreadSnapshot, ownerID string) string {
	if ownerID == "" || snapshot.Thread.Submitter != ownerID {
		return ""
	}
	return restjobs.SnapshotTitle(snapshot)
}

func (h *Handler) projectDashboardThread(snapshot restjobs.ThreadSnapshot, title, callerID string) dashboardThreadResponse {
	thread := snapshot.Thread
	row := dashboardThreadResponse{
		ID: thread.ID, Status: thread.Status, CreatedAt: thread.CreatedAt, UpdatedAt: thread.UpdatedAt,
		Completed: thread.CompletedAt, Title: title, threadCheckFields: threadCheck(snapshot.Jobs, thread.Status),
		threadOwnerFields:   h.threadOwner(thread.Owner, callerID),
		threadDueDateFields: threadDueDateFields{DueDate: thread.DueDate},
		threadBoardFields:   boardFields(thread),
	}
	// Keep the card fields the listing sends, so opening a request never moves its card to another lane.
	summary := restjobs.SummarizeThread(snapshot)
	mine := callerID != "" && summary.Submitter == callerID
	h.setLatestJob(&row, summary, mine)
	h.setTicketFields(&row, thread.Task, thread.Agent, mine)
	if mine {
		row.Project = summary.Repository
	}
	return row
}

func projectDashboardThreadJob(job restjobs.Snapshot) dashboardThreadJobResponse {
	return dashboardThreadJobResponse{ID: job.ID, Status: job.Status, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt}
}

// projectDashboardOperatorThreadJobs redacts Jobs that another principal submitted.
// Jobs owned by operatorID get the same specification and reply projection that
// a submitter receives for their own Thread.
func projectDashboardOperatorThreadJobs(jobs []restjobs.Snapshot, operatorID string, statuses map[string]agentStatus) []any {
	result := make([]any, 0, len(jobs))
	for _, job := range jobs {
		if operatorID != "" && job.Submitter == operatorID {
			projected := projectSubmitterThreadJob(job, statuses)
			// The operator's own Jobs keep the check descriptions that the submitter projection removes.
			projected.Verification = operatorTerminalVerification(job)
			result = append(result, projected)
			continue
		}
		result = append(result, projectDashboardThreadJob(job))
	}
	return result
}

// interrupted reports whether job is still running only because a restart cut it
// off. It uses the same recovery classification as the Thread status, so the Job
// and the board card agree. Factory does not run such a Job again by itself.
func (h *Handler) interrupted(job restjobs.Snapshot) bool {
	classifier, ok := h.manager.(restjobs.RecoveryClassifier)
	return ok && job.Status == restjobs.StatusRunning && classifier.RecoveryNeeded(job.ID)
}

// markInterrupted flags the owner's Jobs in an operator's thread detail; jobs
// holds one projection per snapshot, in order.
func (h *Handler) markInterrupted(jobs []any, snapshots []restjobs.Snapshot) []any {
	for i, job := range jobs {
		if owned, ok := job.(submitterThreadJobResponse); ok {
			owned.Interrupted = h.interrupted(snapshots[i])
			jobs[i] = owned
		}
	}
	return jobs
}

func projectSubmitterThreadJob(job restjobs.Snapshot, statuses map[string]agentStatus) submitterThreadJobResponse {
	return submitterThreadJobResponse{
		submitterDashboardJobResponse: projectSubmitterDashboardJob(job, statuses),
		Specification:                 ownerSpecification{Repository: job.Request.Repository, Task: job.Request.Task},
	}
}

func projectSubmitterDashboardJob(job restjobs.Snapshot, statuses map[string]agentStatus) submitterDashboardJobResponse {
	result := submitterDashboardJobResponse{ID: job.ID, Status: job.Status, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt, Verification: terminalVerification(job), Stopping: !job.Status.Terminal() && job.CancellationRequested}
	result.RequestedAgent = job.Request.Agent
	result.AgentName = job.ClaimedAgent
	if result.AgentName == "" {
		result.AgentName = job.Request.Agent
	}
	if job.ClaimedAgent != "" {
		result.Agent = agentWords(job.ClaimedAgent, statuses)
	}
	if job.Status == restjobs.StatusQueued && !job.CancellationRequested {
		result.Waiting = waitingFor(job.Request.Agent, statuses)
	}
	if job.Progress != nil {
		stage, state := job.Progress.Stage, job.Progress.State
		validStage := stage == "requirements" || stage == "implement" || stage == "review" || stage == "document"
		validState := state == "started" || state == "completed" || state == "failed"
		if validStage && validState {
			result.RecordedProgress = &restjobs.ProgressSummary{Stage: stage, State: state}
		}
	}
	if job.Status == restjobs.StatusSucceeded && job.Verification != nil {
		result.Reply, result.ReplyTruncated = shownReply(job.Verification), job.Verification.ReplyTruncated
		result.AwaitingAnswer = job.Verification.AwaitingAnswer
	}
	if job.Status.Terminal() && job.Verification != nil {
		result.Run = projectRun(job.Verification.Run)
		result.Changes, result.ChangesTruncated = job.Verification.Changes, job.Verification.ChangesTruncated
	}
	// Like the reply, the published pull request is shown to the owner only once the Job succeeded.
	if job.Status == restjobs.StatusSucceeded && job.Provider != nil && job.Provider.URL != "" {
		result.PullRequest = &ownerPullRequest{URL: job.Provider.URL, Number: job.Provider.Number}
	}
	return result
}

// waitingFor says that queued work waits because its agent, or every agent when
// it names none, is not available. It is empty when an agent can take the work.
func waitingFor(agent string, statuses map[string]agentStatus) string {
	if agent != "" {
		if statuses[agent].Ready {
			return ""
		}
		return agentWords(agent, statuses) + " is not available right now. This starts when it is back."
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
		evidence.Reply, evidence.ReplyTruncated = "", false
		evidence.Run = nil
		evidence.AwaitingAnswer = nil
		evidence.Changes, evidence.ChangesTruncated = nil, false
		evidence.Checks = append([]restjobs.VerificationCheck(nil), evidence.Checks...)
		return &evidence
	}
	return nil
}
