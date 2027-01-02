package runtime

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/sandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
	restworker "github.com/leehosanganson/factory/internal/worker"
	restworkspace "github.com/leehosanganson/factory/internal/workspace"
)

func (c *remoteWorkerClient) offersReplies() bool {
	if c.replyJobsRejected.Load() {
		return false
	}
	ready := c.readyAgents()
	c.harnessMu.Lock()
	defer c.harnessMu.Unlock()
	for _, name := range ready {
		if run := c.harnessRuns[name]; run != nil && harness.SupportsTextOnly(run.native.adapter) {
			return true
		}
	}
	return false
}

// offersProjectReplies reports whether a claim may ask for replies whose agent works in its own copy of the project.
// Every agent that can do a run can do that.
func (c *remoteWorkerClient) offersProjectReplies() bool {
	if c.projectRepliesRejected.Load() {
		return false
	}
	ready := c.readyAgents()
	c.harnessMu.Lock()
	defer c.harnessMu.Unlock()
	return slices.ContainsFunc(ready, func(name string) bool {
		run := c.harnessRuns[name]
		return run != nil && isNativeAdapter(run.native.adapter)
	})
}

// runRemoteReplyAttempt answers a comment. Only the text of the reply leaves this Worker, and the new notes and tickets
// that the agent left when it had a copy of the project.
func runRemoteReplyAttempt(parent, jobCtx context.Context, cancel context.CancelFunc, heartbeat <-chan remoteHeartbeatResult, config restserver.RemoteWorkerConfig, client *remoteWorkerClient, claim remoteWorkerClaim) error {
	inProject := claim.ProjectReply != nil
	// A reply from text alone needs no project, so its agent does not have to support the ticket's.
	_, profile, err := selectClaimedHarness(config, claim, !inProject || claim.bringsProject())
	if err != nil || !validRemoteWorkerTask(claim.Job.Request.Task) || inProject && !isNativeAdapter(profile.Adapter) || !inProject && !harness.SupportsTextOnly(profile.Adapter) {
		return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, restjobs.FailureStart)
	}
	return answerRemoteReply(parent, jobCtx, cancel, heartbeat, config, client, claim, client.claimRunner(profile, claim))
}

func answerRemoteReply(parent, jobCtx context.Context, cancel context.CancelFunc, heartbeat <-chan remoteHeartbeatResult, config restserver.RemoteWorkerConfig, client *remoteWorkerClient, claim remoteWorkerClaim, runner harness.Runner) error {
	timeout, _ := time.ParseDuration(config.Limits.JobTimeout)
	ctx, stop := context.WithTimeout(jobCtx, timeout)
	defer stop()
	var reply harness.Reply
	var handIn *restjobs.HandIn
	var report *restjobs.AgentReport
	var err error
	if claim.ProjectReply != nil {
		reply, handIn, report, err = runProjectReply(ctx, config, client, claim, runner)
	} else {
		reply, err = runThreadReply(ctx, client, runner, claim, config.Limits.HarnessOutputBytes)
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	evidence := restjobs.VerificationEvidence{Reply: reply.Text, ReplyTruncated: reply.Truncated, Report: report}
	if err == nil {
		evidence.SettleReport(restjobs.StatusSucceeded)
	}
	if errors.Is(err, errCheckCommit) {
		evidence.Failure = restjobs.FailureCheckCommit
	} else if sandbox.ValidationReason(err) == harness.ReasonQuotaExhausted {
		evidence.Failure = restjobs.FailureQuota
	}
	return finishRemoteExecutionWithPublication(parent, cancel, heartbeat, config, client, claim, evidence, err, nil, handIn)
}

const (
	replyCurrentState = "Your current folder holds a copy of the project as it is now.\n\n"
	replyTicketState  = "Your current folder holds a copy of the project with the work already done on this ticket, which may not be in the project yet. The rest of the copy is from when that work started, so the project can have newer changes.\n\n"
)

var errCheckCommit = errors.New("cannot fetch the published commit")

func publishedCheckRoot(ctx context.Context, config restserver.RemoteWorkerConfig, client *remoteWorkerClient, claim remoteWorkerClaim) (string, error) {
	if !restprovider.IsJobBranch(claim.Review.Branch) {
		return "", errCheckCommit
	}
	// The next start of the Worker removes what a crash leaves here.
	parent, err := ServerResultsBase()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	if project := claim.GitHubProject; project != nil {
		return restprovider.GitFetchCheck(ctx, parent, project.Token, githubProjectGitBase+"/"+project.Repository+".git", nil, claim.Review.Commit)
	}
	provider := config.Provider
	repository := provider.Repositories[claim.Job.Request.Repository]
	if repository == "" {
		return "", errCheckCommit
	}
	base := restprovider.GitHubWebOrigin
	var gitlab *restprovider.GitLabRemote
	if provider.Backend == restserver.ProviderBackendGitLab {
		base = provider.GitLabBaseURL()
		gitlab = &restprovider.GitLabRemote{BaseURL: base, CAFile: provider.CAFile}
	}
	return restprovider.GitFetchCheck(ctx, parent, client.providerToken, base+"/"+repository+".git", gitlab, claim.Review.Commit)
}

// runProjectReply answers in a copy of the project that a run would get, with the agent's usual tools and setup. The
// copy is always removed, so nothing the agent does in it is kept but its hand-in and report, and it is never the workspace of a run.
func runProjectReply(ctx context.Context, config restserver.RemoteWorkerConfig, client *remoteWorkerClient, claim remoteWorkerClaim, runner harness.Runner) (harness.Reply, *restjobs.HandIn, *restjobs.AgentReport, error) {
	var root string
	var err error
	if r := claim.Review; r != nil && (r.PendingBuild != "" || r.Branch != "" && r.Commit == "") {
		return harness.Reply{}, nil, nil, errCheckCommit
	}
	notebook := claim.FolderProject != nil && notebookFolderProject(config.ProjectsFolder, claim.FolderProject.Alias)
	source := claim.ticketStart(notebook).Source()
	published := source == restjobs.PublishedFiles
	if published {
		root, err = publishedCheckRoot(ctx, config, client, claim)
		if err != nil {
			return harness.Reply{}, nil, nil, errCheckCommit
		}
		defer os.RemoveAll(root)
	} else {
		root, err = prepareClaimedProject(ctx, config, claim)
		if err != nil {
			return harness.Reply{}, nil, nil, err
		}
	}
	return replyInProject(ctx, config, client, claim, runner, root, source)
}

func replyInProject(ctx context.Context, config restserver.RemoteWorkerConfig, client *remoteWorkerClient, claim remoteWorkerClaim, runner harness.Runner, root string, source restjobs.TicketSource) (harness.Reply, *restjobs.HandIn, *restjobs.AgentReport, error) {
	base, err := ServerResultsBase()
	if err != nil {
		return harness.Reply{}, nil, nil, err
	}
	results := filepath.Join(base, AliasDirectory(claim.Job.Request.Repository))
	copies := filepath.Join(results, "replies")
	manager, err := restworkspace.New(restworkspace.Config{RepositoryRoot: root, ResultsRoot: copies})
	if err != nil {
		return harness.Reply{}, nil, nil, err
	}
	remove := func() {
		if removeReplyCopy(filepath.Join(copies, claim.Job.ID)) != nil {
			log.Printf("job %s: the copy of the project for its reply could not be removed", claim.Job.ID)
		}
	}
	defer remove()
	state := replyTicketState
	var ws restworkspace.Workspace
	var ok bool
	if source == restjobs.PublishedFiles {
		ws, err = restworker.PublishedCheck(ctx, manager, claim.Job.ID, claim.Review)
		if err != nil {
			return harness.Reply{}, nil, nil, errCheckCommit
		}
		ok = true
	} else if source == restjobs.NotebookResultFiles {
		ws, ok = notebookResultCopy(ctx, claim, root, manager)
	} else if claim.Review == nil || source == restjobs.BuilderFiles {
		ws, ok = ticketWorkCopy(ctx, config, claim, root, results, manager)
	}
	if !ok && claim.Review != nil && claim.Review.Files {
		return harness.Reply{}, nil, nil, errors.New("cannot open the change to check")
	}
	if !ok {
		remove()
		state = replyCurrentState
		if ws, err = manager.CreateContext(ctx, claim.Job.ID); err != nil {
			return harness.Reply{}, nil, nil, err
		}
	}
	agent, sandboxed := runner.(sandboxAgent)
	notesDir, notesPrompt, _ := notesForAgent(ctx, config, claim, ws.OutputPath, sandboxed)
	handIn := prepareHandIn(claim, ws.StatePath, sandboxed)
	task := harness.Task{OnStep: claim.Attempt.steps.record, WorkDir: ws.WorktreePath, StateDir: ws.StatePath, NotesDir: notesDir, HandInDir: handIn.dir(), Prompt: briefPrompt(claim) + handIn.prompt(false) + notesPrompt + state + claim.Job.Request.Task + claim.AgentPrompt, ReplyLimit: min(config.Limits.HarnessOutputBytes, restjobs.MaxTaskReplyBytes)}
	if claim.Review != nil {
		task.Prompt = briefPrompt(claim) + handIn.prompt(false) + notesPrompt + state + claim.Job.Comments.Prompt(claim.Job.Request.Task) + claim.AgentPrompt
		task.ReplyLimit = min(config.Limits.HarnessOutputBytes, restjobs.MaxCheckReportBytes)
		task.Prompt += checkReportLimit(task.ReplyLimit)
		// A published commit can hold an ignored file that the agent added to Git itself.
		if claim.Review.Files {
			task.Prompt += "\nFiles that the project tells Git to ignore, such as build output, are not part of the result and are not in your folder. If a criterion needs one, say so in its proof.\n"
		}
		if sandboxed && claim.Review.Commit != "" {
			task.Prompt += fmt.Sprintf("\nYour folder holds exactly the files of commit %s. Its Git history is one commit that Factory made for this check, so it has another ID and branch name.\n", claim.Review.Commit)
		}
		task.Prompt += ticketHistory(task.Prompt, claim.TicketHistory)
	}
	var reply harness.Reply
	if sandboxed {
		agent.noProof, agent.review = true, claim.Review != nil
		reply, _, err = agent.runAttempt(ctx, claim.Job.ID, claim.Attempt.Generation, task, nil, ws.OutputPath)
	} else {
		reply, err = runner.Run(ctx, task)
	}
	if claim.Review == nil {
		handIn.uploadFiles(ctx, client, claim)
		reply.Text = handIn.withUploadWarning(reply.Text)
	}
	if err != nil {
		return harness.Reply{}, nil, nil, err
	}
	reply = cleanTaskReply(reply, task.ReplyLimit, client, claim)
	if claim.Review != nil {
		return reply, nil, handIn.turnReport(func(text string) string { return redactAttemptSecrets(text, client, claim) }), nil
	}
	left := handIn.read(func(text string) string { return redactWholeSecrets(text, client, claim) })
	reply, err = threadReply(reply)
	return reply, left, nil, err
}

// A follow-up patch can be truncated and omits binary data. Check the complete
// result branch instead, without moving the current notebook or sharing its Git state.
func notebookResultCopy(ctx context.Context, claim remoteWorkerClaim, root string, manager *restworkspace.Manager) (restworkspace.Workspace, bool) {
	previous := claim.NotebookFollowup
	if previous == nil || !remoteWorkerJobIDPattern.MatchString(previous.Previous) {
		return restworkspace.Workspace{}, false
	}
	ref := "refs/heads/factory/" + previous.Previous[:8]
	commit, err := remoteChangesOutput(remoteChangesGit(ctx, root, nil, "rev-parse", "--verify", ref+"^{commit}"))
	if err != nil {
		return restworkspace.Workspace{}, false
	}
	tree, err := remoteChangesOutput(remoteChangesGit(ctx, root, nil, "rev-parse", "--verify", commit+"^{tree}"))
	if err != nil {
		return restworkspace.Workspace{}, false
	}
	ws, err := manager.CreateRevisionContext(ctx, claim.Job.ID, restworkspace.SourceRevision{Commit: commit, Tree: tree})
	return ws, err == nil
}

// ticketWorkCopy makes the workspace of a reply from what the ticket's earlier runs on this Worker left. It reports
// false when there is no such work, or it cannot be copied; the ticket's own workspace is only read. A notebook ticket
// keeps no such workspace: its follow-ups start from the notebook too.
func ticketWorkCopy(ctx context.Context, config restserver.RemoteWorkerConfig, claim remoteWorkerClaim, root, results string, manager *restworkspace.Manager) (restworkspace.Workspace, bool) {
	none := restworkspace.Workspace{}
	threads := filepath.Join(results, "threads")
	ticket := claim.ProjectReply.ThreadID
	if ticket == "" || claim.FolderProject != nil && notebookFolderProject(config.ProjectsFolder, claim.FolderProject.Alias) {
		return none, false
	}
	lock := ticketLock(ticket)
	lock.RLock()
	defer lock.RUnlock()
	return restworker.TicketWorkCopy(ctx, manager, root, threads, ticket, claim.Job.ID)
}

// removeReplyCopy removes a workspace, also when the agent took away the right to change one of its folders.
func removeReplyCopy(dir string) error {
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

func runThreadReply(ctx context.Context, client *remoteWorkerClient, runner harness.Runner, claim remoteWorkerClaim, limit int) (harness.Reply, error) {
	base, err := ServerResultsBase()
	if err != nil {
		return harness.Reply{}, err
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return harness.Reply{}, err
	}
	dir, err := os.MkdirTemp(base, "reply-")
	if err != nil {
		return harness.Reply{}, err
	}
	defer os.RemoveAll(dir)
	task := harness.Task{TextOnly: true, WorkDir: dir, Prompt: briefPrompt(claim) + claim.Job.Request.Task + claim.AgentPrompt, ReplyLimit: min(limit, restjobs.MaxTaskReplyBytes)}
	var reply harness.Reply
	if agent, ok := runner.(sandboxAgent); ok {
		reply, _, err = agent.runAttempt(ctx, claim.Job.ID, claim.Attempt.Generation, task, nil, dir)
	} else {
		reply, err = runner.Run(ctx, task)
	}
	if err != nil {
		return harness.Reply{}, err
	}
	return threadReply(cleanTaskReply(reply, task.ReplyLimit, client, claim))
}

func checkReportLimit(bytes int) string {
	return fmt.Sprintf("\nThe whole JSON report must fit in %d bytes, including all proof and JSON syntax.\n", bytes)
}

// threadReply makes what the agent said fit in a comment.
func threadReply(reply harness.Reply) (harness.Reply, error) {
	reply.Text = strings.TrimSpace(sandbox.ProofText(reply.Text, false))
	if reply.Text == "" {
		return harness.Reply{}, errors.New("agent returned an empty reply")
	}
	const maxRunes = 4000
	if runes := []rune(reply.Text); len(runes) > maxRunes {
		reply.Text, reply.Truncated = string(runes[:maxRunes]), true
	}
	return reply, nil
}

// offersLiveNotes reports whether a claim may ask for live steer notes. Only a Worker with a ready
// agent that can resume takes them, inside a sandbox or not. Others close live notes when a claim
// arrives and say why.
func (c *remoteWorkerClient) offersLiveNotes() bool {
	if c.liveNotesRejected.Load() {
		return false
	}
	ready := c.readyAgents()
	c.harnessMu.Lock()
	defer c.harnessMu.Unlock()
	for _, name := range ready {
		if run := c.harnessRuns[name]; run != nil && harness.SupportsLiveNotes(run.native.adapter) {
			return true
		}
	}
	return false
}
