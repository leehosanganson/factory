package runtime

import (
	"cmp"
	"context"
	"errors"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/checkoutput"
	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/sandbox"
	"github.com/leehosanganson/factory/internal/secretscan"
	restserver "github.com/leehosanganson/factory/internal/server"
	restworker "github.com/leehosanganson/factory/internal/worker"
	"github.com/leehosanganson/factory/internal/workflow"
	restworkspace "github.com/leehosanganson/factory/internal/workspace"
)

func checkedReviewHead(ctx context.Context, source, previous, checked string) (string, restjobs.Failure) {
	head, err := remoteChangesOutput(remoteChangesGit(ctx, source, nil, "rev-parse", "--verify", "HEAD^{commit}"))
	if err == nil && checked != "" && head != checked {
		return "", restjobs.FailureReviewChanged
	}
	if err != nil || remoteChangesGit(ctx, source, nil, "merge-base", "--is-ancestor", previous, head).Run() != nil {
		return "", restjobs.FailureReviewHistory
	}
	return head, ""
}

// A local draft on top of the fetched commit can stay. Never reset divergent or dirty work.
func advanceReview(ctx context.Context, worktree, source, head string) bool {
	git := func(args ...string) error { return remoteChangesGit(ctx, worktree, nil, args...).Run() }
	if git("merge-base", "--is-ancestor", head, "HEAD") == nil {
		return true
	}
	if git("cat-file", "-e", head+"^{commit}") != nil {
		if git("-c", "protocol.allow=never", "-c", "protocol.file.allow=always", "fetch", "--no-auto-maintenance", "--no-tags", "--no-recurse-submodules", "--", source, head) != nil {
			return false
		}
	}
	if git("merge-base", "--is-ancestor", "HEAD", head) != nil {
		return false
	}
	dirty, err := remoteChangesOutput(remoteChangesGit(ctx, worktree, nil, "status", "--porcelain", "--untracked-files=all"))
	return err == nil && dirty == "" && git("-c", "protocol.allow=never", "-c", "protocol.file.allow=always", "-c", "remote.factory.url="+source, "checkout", "--no-overwrite-ignore", "--detach", head) == nil
}

type updateResult int

const (
	updateConflict updateResult = iota
	updateCurrent
	updateMerged
)

// Use the disposable clone for checks. Even a check that rewrites HEAD and
// stops halfway cannot leave an unfinished merge in the ticket copy.
func prepareReviewUpdate(ctx context.Context, dir, head, base, name, email, message string) (updateResult, string, error) {
	git := func(args ...string) *exec.Cmd { return remoteChangesGit(ctx, dir, nil, args...) }
	var exit *exec.ExitError
	if err := git("merge-base", "--is-ancestor", base, head).Run(); err == nil {
		return updateCurrent, "", nil
	} else if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return 0, "", err
	}
	tree, err := remoteChangesOutput(git("merge-tree", "--write-tree", head, base))
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		// A conflict follows the ordinary correction path in the ticket copy.
		return updateConflict, "", nil
	}
	if err != nil || strings.TrimSpace(name) == "" || strings.TrimSpace(email) == "" {
		return 0, "", errors.New("cannot merge project")
	}
	tip, err := remoteChangesOutput(git("-c", "user.name="+name, "-c", "user.email="+email, "commit-tree", tree, "-p", head, "-p", base, "-m", message))
	if err != nil {
		return 0, "", err
	}
	return updateMerged, tip, git("checkout", "--detach", tip).Run()
}

func ticketHistory(prompt, history string) string {
	return restapi.FitTicketHistory(history, sandbox.MaxPromptBytes-len(prompt))
}

func runTurn(ctx context.Context, runner harness.Runner, task harness.Task) (harness.Reply, error) {
	if !task.Resume {
		task.Prompt += task.FreshHistory
		task.FreshHistory = ""
	}
	err := dropTurnReport(task)
	reply, runErr := harness.RunCounted(ctx, runner, task)
	if err != nil {
		// What is there now can be of the earlier turn, so this turn has no report.
		_ = dropTurnReport(task)
	}
	return reply, runErr
}

var preparationSpace = restworkspace.CheckFreshSpace

func harnessFailure(err error) restjobs.Failure {
	var service harness.ValidationError
	switch {
	case errors.Is(err, sandbox.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return restjobs.FailureTimeout
	case errors.As(err, &service):
		switch service.Reason {
		case harness.ReasonAuthenticationRejected, harness.ReasonModelUnavailable:
			return restjobs.FailureService
		case harness.ReasonQuotaExhausted:
			return restjobs.FailureQuota
		case harness.ReasonTimeout:
			return restjobs.FailureTimeout
		}
	case errors.Is(err, errCheckNotPassed):
		return restjobs.FailureChecks
	}
	return ""
}

// runRemoteHarnessAttempt runs a native agent. stateAgent names the agent's
// own state directory; empty keeps the workspace's state directory.
func runRemoteHarnessAttempt(parent, jobCtx context.Context, cancel context.CancelFunc, heartbeat <-chan remoteHeartbeatResult, config restserver.RemoteWorkerConfig, client *remoteWorkerClient, claim remoteWorkerClaim, runner harness.Runner, root, resultsBase string, publisher restprovider.Publisher, stateAgent string) error {
	timeout, _ := time.ParseDuration(config.Limits.JobTimeout)
	ctx, stop := context.WithTimeout(jobCtx, timeout)
	defer stop()
	job := claim.Job
	thread := job.ThreadID != ""
	id := job.ID
	directory := "tasks"
	// A notebook follow-up starts from the notebook's current version in a workspace of its own.
	notebook := claim.FolderProject != nil && notebookFolderProject(config.ProjectsFolder, claim.FolderProject.Alias)
	files := claim.ticketStart(notebook).Source()
	followup := thread && files == restjobs.NotebookFollowupFiles
	continuing := claim.Publication != nil && claim.Publication.PullNumber > 0
	if thread {
		if !remoteWorkerJobIDPattern.MatchString(job.ThreadID) || job.ThreadPosition < 1 {
			return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, restjobs.FailureUnknown)
		}
		id = job.ThreadID
		lock := ticketLock(id)
		if continuing || claim.FreshCopy || claim.TicketStart > 0 {
			// Replacing the ticket copy must exclude deliveries and replies too.
			lock.Lock()
			defer lock.Unlock()
		} else {
			lock.RLock()
			defer lock.RUnlock()
		}
		if followup {
			id = job.ID
		}
		directory = "threads"
	}
	var err error
	var ws restworkspace.Workspace
	copies := filepath.Join(resultsBase, AliasDirectory(job.Request.Repository), directory)
	resume := thread && files == restjobs.KeptFiles
	if resume && (claim.TicketStart > 0 || continuing && claim.Publication.Moved) {
		resume, err = restworkspace.ResumeTicket(copies, id, claim.TicketStart)
		if err != nil {
			return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, restjobs.FailureTicketIdentity)
		}
	}
	removed := resume && restworkspace.TicketRemoved(copies, id)
	resume = resume && !removed
	var folder *projectsfolder.Folder
	var before *projectsfolder.ProjectHead
	var start string
	var startErr error
	if claim.FolderProject != nil {
		// A run that only answers can still finish if the project goes away.
		folder, startErr = openProjectsFolder(config.ProjectsFolder)
		if startErr == nil && !resume {
			before, startErr = folder.ProjectHead(ctx, claim.FolderProject.Alias)
		}
	}
	if job.Update && !continuing {
		return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, restjobs.FailureReviewHistory)
	}
	var prep *restworkspace.Preparation
	preparationFailure := func(reason restjobs.Failure, err error) error {
		// Closing the preparation can free the space that the checkout needed.
		if errors.Is(err, restworkspace.ErrFreshSpace) || prep != nil && errors.Is(preparationSpace(prep.Root), restworkspace.ErrFreshSpace) {
			reason = restjobs.FailureFreshSpace
		}
		return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, reason)
	}
	if thread && !resume && (continuing || claim.FreshCopy || claim.TicketStart > 0) {
		prep, err = restworkspace.BeginFreshTicket(copies, id, job.ID)
		if err != nil {
			return preparationFailure(restjobs.FailureWorkspace, err)
		}
		defer prep.Close()
	}
	var reviewHead, reviewSource, reviewBase string
	if continuing {
		github, ok := publisher.(*restprovider.GitHubPublisher)
		if !ok {
			return preparationFailure(restjobs.FailureWorkspace, nil)
		}
		// Verify ancestry outside the ticket copy, even when comparison history is unavailable.
		policy := claim.Publication
		fetch := ctx
		var checked restprovider.PullRequest
		var reviewDir string
		if prep == nil {
			if root == "" {
				root, err = prepareClaimedProject(ctx, config, claim)
				if err != nil {
					return preparationFailure(restjobs.FailureWorkspace, err)
				}
			}
			reviewDir, err = os.MkdirTemp("", "factory-review-*")
			if err != nil {
				return preparationFailure(restjobs.FailureWorkspace, nil)
			}
			defer os.RemoveAll(reviewDir)
		} else {
			reviewDir = prep.Root
			lookup, cancelLookup := context.WithTimeout(ctx, 5*time.Second)
			var failure restjobs.Failure
			checked, failure = github.CheckMovedReview(lookup, *policy)
			cancelLookup()
			if failure != "" {
				return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, failure)
			}
			// Match the Worker's public Git clone budget, within the whole job limit.
			var cancelFetch context.CancelFunc
			fetch, cancelFetch = context.WithTimeout(ctx, 2*time.Minute)
			defer cancelFetch()
		}
		reviewSource = filepath.Join(reviewDir, "review")
		if job.Update {
			claim.Attempt.steps.review("updating")
			request := restprovider.PublishRequest{Repository: policy.Repository, Branch: policy.Branch, BaseBranch: policy.BaseBranch, PullNumber: policy.PullNumber}
			reviewBase, err = github.CloneUpdate(fetch, request, checked, reviewSource)
			if errors.Is(err, restprovider.ReviewRefusal(restjobs.FailureReviewMoved)) {
				reviewSource = filepath.Join(reviewDir, "retry")
				reviewBase, err = github.CloneUpdate(fetch, request, restprovider.PullRequest{}, reviewSource)
			}
		} else {
			reviewSource, err = github.CloneReview(fetch, policy.Repository, policy.Branch, policy.PreviousCommit, reviewSource)
		}
		if err != nil {
			if errors.Is(fetch.Err(), context.DeadlineExceeded) {
				return preparationFailure(restjobs.FailureFetchTimeout, nil)
			}
			failure := restjobs.FailureReviewFetch
			var refusal restprovider.ReviewRefusal
			if errors.As(err, &refusal) {
				switch restjobs.Failure(refusal) {
				case restjobs.FailureReviewMerged:
					failure = restjobs.FailureAlreadyMerged
				case restjobs.FailureReviewClosed:
					failure = restjobs.FailureAlreadyClosed
				case restjobs.FailureReviewPermission, restjobs.FailureReviewLookup, restjobs.FailureReviewMoved, restjobs.FailureReviewChanged:
					failure = restjobs.Failure(refusal)
				}
			}
			return preparationFailure(failure, err)
		}
		var failure restjobs.Failure
		reviewHead, failure = checkedReviewHead(ctx, reviewSource, policy.PreviousCommit, checked.Head.SHA)
		if failure != "" {
			return preparationFailure(failure, nil)
		}
	}
	// From here on any failure preparing the retained folder needs a way out.
	workspaceFailure := func(reason restjobs.Failure, err error) error {
		if resume {
			reason = restjobs.FailureTicketIdentity
		}
		return preparationFailure(reason, err)
	}
	source, destination := root, copies
	if prep != nil {
		if continuing {
			source = reviewSource
		}
		destination = prep.Root
	}
	manager, err := restworkspace.New(restworkspace.Config{RepositoryRoot: source, ResultsRoot: destination})
	if err != nil {
		return workspaceFailure(restjobs.FailureWorkspace, nil)
	}
	ws, err = restworker.OpenTicket(ctx, manager, id, resume, removed && prep == nil, copies)
	var baseBranch string
	if err == nil && claim.GitProject != nil {
		baseBranch, _ = remoteChangesOutput(remoteChangesGit(ctx, root, nil, "symbolic-ref", "--short", "HEAD"))
	} else if claim.GitHubProject != nil && job.Request.NoPublish {
		baseBranch = claim.GitHubProject.BaseBranch
	} else if claim.Publication != nil && claim.Publication.Provider == "github" {
		baseBranch = claim.Publication.BaseBranch
	}
	if err == nil && baseBranch != "" {
		historyCtx, cancelHistory := context.WithTimeout(ctx, min(timeout/2, 2*time.Minute))
		historyRoot := root
		if historyRoot == "" {
			historyRoot = source
		}
		historyErr := ws.PrepareHistory(historyCtx, historyRoot, reviewSource, baseBranch)
		cancelHistory()
		if historyErr != nil {
			_ = remoteChangesGit(ctx, ws.WorktreePath, nil, "update-ref", "--no-deref", "-d", "refs/remotes/origin/"+baseBranch).Run()
		}
	}
	if err == nil && continuing && resume && !advanceReview(ctx, ws.WorktreePath, reviewSource, reviewHead) {
		return workspaceFailure(restjobs.FailureReviewLocal, nil)
	}
	if err == nil && continuing && prep != nil {
		head, err := remoteChangesOutput(remoteChangesGit(ctx, ws.WorktreePath, nil, "rev-parse", "--verify", "HEAD^{commit}"))
		if err != nil || head != reviewHead {
			return workspaceFailure(restjobs.FailureReviewLocal, nil)
		}
	}
	if err == nil && resume {
		removeHeldDescriptions(ws.WorktreePath)
		// A run that failed, or an older Factory, can have left a repository.
		if err = restworker.RemoveNestedRepositories(ctx, ws.WorktreePath); err != nil {
			log.Printf("job %s: its worktree is not safe to read with Git: %v", job.ID, err)
		}
	}
	if err != nil {
		return workspaceFailure(restjobs.FailureWorkspace, nil)
	}
	if claim.FolderProject != nil && startErr == nil {
		start, startErr = folder.WorkspaceStart(ctx, claim.FolderProject.Alias, id, ws.SourceRevision.Commit, before)
	}
	// A private copy starts at the project commit. A possible provider write also counts: only explicit recovery may retry it.
	const saved = "refs/factory/published"
	// Ordinary downloads include all ticket changes, even drafts already committed for recovery.
	since := ws.SourceRevision.Commit
	if thread && !notebook && (claim.FolderProject != nil || claim.Publication != nil && claim.Publication.Provider != "") {
		since = saved
		if continuing {
			if remoteChangesGit(ctx, ws.WorktreePath, nil, "update-ref", "--no-deref", saved, reviewHead).Run() != nil {
				return workspaceFailure(restjobs.FailureSave, nil)
			}
		} else if !resume || remoteChangesGit(ctx, ws.WorktreePath, nil, "show-ref", "--verify", "--quiet", saved).Run() != nil {
			if err := remoteChangesGit(ctx, ws.WorktreePath, nil, "update-ref", "--no-deref", saved, "HEAD").Run(); err != nil {
				return workspaceFailure(restjobs.FailureSave, nil)
			}
		}
	}
	checkDir, checkBase := ws.WorktreePath, since
	var updateCommit string
	var update updateResult
	if job.Update && restworker.CleanProjectCommit(ctx, checkDir, reviewHead) != "" && remoteChangesGit(ctx, checkDir, nil, "rev-parse", "--verify", "--quiet", "MERGE_HEAD").Run() != nil {
		change := restprovider.Change{JobID: job.ID, Task: job.Request.Task}
		update, updateCommit, err = prepareReviewUpdate(ctx, reviewSource, reviewHead, reviewBase, config.CommitName, config.CommitEmail, change.CommitMessage())
		if err != nil {
			return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, restjobs.FailureReviewLocal)
		}
	}
	merging := update == updateMerged
	if merging {
		checkDir, checkBase = reviewSource, reviewBase
		claim.Attempt.steps.review("checking")
	}
	// A notebook job's prompt gets the notebook preamble. Only the prompt changes; the job's task keeps naming its commit.
	// A combine job runs only when the Controller's claim names it, and never from the request text.
	combine := claim.NotebookCombine
	if combine != nil && !notebook {
		return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, restjobs.FailureUnknown)
	}
	// Sources are only for the first job of a notebook hand-off; the Controller admits them nowhere else.
	sources := job.Request.Sources
	research := job.Request.WebResearch
	if research && (!config.WebResearch.On() || client.research == nil) {
		return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, restjobs.FailureUnknown)
	}
	if (len(sources) > 0 || research) && (!notebook || combine != nil || followup) {
		return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, restjobs.FailureUnknown)
	}
	var webSources []string
	var ownsSources bool
	task := job.Request.Task
	switch {
	case combine != nil:
		if err := prepareNotebookCombine(ctx, config.ProjectsFolder, claim.FolderProject.Alias, ws.WorktreePath, combine); err != nil {
			return workspaceFailure(restjobs.FailureWorkspace, nil)
		}
		task = notebookCombinePrompt(task)
	case followup && claim.NotebookFollowup != nil:
		missing, err := prepareNotebookFollowup(ctx, config.ProjectsFolder, claim.FolderProject.Alias, ws.WorktreePath, claim.NotebookFollowup.Previous)
		if err != nil {
			return workspaceFailure(restjobs.FailureWorkspace, nil)
		}
		if missing {
			task = notebookFreshFollowupPrompt(job.ID, task)
		} else {
			task = notebookFollowupPrompt(job.ID, task)
		}
	case notebook:
		if len(sources) > 0 {
			if err := prepareNotebookSources(ctx, config.ProjectsFolder, claim.FolderProject.Alias, ws.WorktreePath, sources, research); err != nil {
				return workspaceFailure(restjobs.FailureWorkspace, nil)
			}
		}
		ownsSources = len(sources) > 0
		if research {
			var created bool
			webSources, created = client.prepareWebSources(ctx, config.ProjectsFolder, claim.FolderProject.Alias, ws.WorktreePath, job.ID, task, ownsSources)
			ownsSources = ownsSources || created
		}
		if ownsSources {
			defer func() { removeNotebookSources(ws.WorktreePath) }()
		}
		task = notebookTaskPrompt(job.ID, task, sources, webSources...)
	}
	// A notebook run asks only through its report. Other ticket runs also have the ask line, which needs no file.
	askOwner := thread && !notebook
	prompt, nonce := job.Comments.Prompt(task)+claim.AgentPrompt, ""
	// For a clean merge, its verified second parent is already the common ancestor.
	if !merging && (baseBranch != "" || resume || folder != nil) {
		base, baseErr := checkMergeBase(ctx, root, ws.WorktreePath, baseBranch)
		if baseErr == nil {
			checkBase = base
		} else {
			log.Printf("job %s: comparison history is unavailable; using the publication or download baseline for checks", job.ID)
			if baseBranch != "" {
				prompt += "\nThe common starting point with origin/" + baseBranch + " is missing. Comparison history is unavailable, so make test-changed cannot select tests.\n"
			}
		}
	}
	if continuing && reviewHead != claim.Publication.PreviousCommit {
		prompt += "\nA person added commits to this pull request. Keep their changes.\n"
	}
	if askOwner {
		var nonceErr error
		nonce, nonceErr = harness.NewAskNonce()
		if nonceErr != nil {
			return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, restjobs.FailureStart)
		}
		prompt = harness.WithAskInstruction(prompt, nonce)
	}
	if !merging && stateAgent != "" {
		if err := makeAgentStateDir(ws.StatePath, stateAgent); err != nil {
			return workspaceFailure(restjobs.FailureWorkspace, nil)
		}
	}
	if prep != nil {
		installed, err := prep.Publish(ctx, ws, claim.TicketStart)
		if err != nil {
			return workspaceFailure(restjobs.FailureWorkspace, err)
		}
		ws = installed
		if !merging {
			checkDir = ws.WorktreePath
			if err := prep.Close(); err != nil {
				log.Printf("job %s: could not remove preparation: %q", job.ID, err)
			}
		}
		restworkspace.ForgetRemoval(copies, id)
	}
	if update == updateCurrent {
		evidence := remoteCheckEvidence(nil)
		evidence.Reply = "The ticket already includes the latest project changes."
		return finishRemoteExecution(parent, cancel, heartbeat, config, client, claim, evidence, ctx.Err())
	}
	stateDir := ws.StatePath
	if stateAgent != "" {
		stateDir = filepath.Join(ws.StatePath, "agents", stateAgent)
	}
	agent, sandboxed := runner.(sandboxAgent)
	dropNotes := func() {
		// The error can name a notebook, which its people may keep to themselves.
		if removeProjectNotes(ws.OutputPath) != nil {
			log.Printf("job %s: a copy of its project's notes could not be removed", job.ID)
		}
	}
	dropNotes()
	defer dropNotes()
	notesDir, notesPrompt, notes := notesForAgent(ctx, config, claim, ws.OutputPath, sandboxed)
	var handIn *handInFolder
	if !merging {
		handIn = prepareHandIn(claim, stateDir, sandboxed)
		defer handIn.drop(claim)
	}
	prompt = briefPrompt(claim) + handIn.prompt(notebook) + notesPrompt + prompt
	harnessTask := harness.Task{
		Usage:   &harness.UsageLog{},
		OnStep:  claim.Attempt.steps.record,
		WorkDir: checkDir, StateDir: stateDir, NotesDir: notesDir, HandInDir: handIn.dir(),
		Prompt: prompt, FreshHistory: ticketHistory(prompt, claim.TicketHistory), ReplyLimit: min(config.Limits.HarnessOutputBytes, restjobs.MaxTaskReplyBytes), Resume: resume,
	}
	var reply harness.Reply
	var plan remoteCheckPlan
	var sandboxChecks []sandbox.CheckResult
	// Pin the starting commit before the agent runs. A retained draft or an
	// uncertain comparison must not let the sandbox omit its commands.
	var checkStart string
	if !notebook && !merging && maySkipChecks(config, claim.ChecksPreset) {
		checkStart = restworker.CleanProjectCommit(ctx, ws.WorktreePath, since)
	}
	live := liveNotesFor(client, claim, thread && !notebook)
	if sandboxed {
		// The checks run in the sandbox right after the agent, so they are
		// planned from the project as it was before the agent ran.
		plan = attemptCheckPlan(config, checkDir, claim.ChecksPreset, notebook)
		// Only a ticket's next run continues in this workspace. A notebook's
		// starts in a new one, so there is nothing to keep the work for.
		if thread && !notebook && !merging {
			agent.keep = &keepOnStop{parent: parent, attempt: ctx, confirmLease: func() error {
				ctx, cancel := context.WithTimeout(parent, sandboxLeaseTimeout)
				defer cancel()
				_, err := client.heartbeat(ctx, claim.Attempt)
				return err
			}}
		}
		turns := &sandboxTurns{checksOnly: merging, agent: agent, pullRequest: handIn != nil && handIn.publish, handIn: claim.HandIn || claim.HandInReport, jobID: job.ID, generation: claim.Attempt.Generation, checks: sandboxCheckSpecs(plan), outputDir: ws.OutputPath, attempt: ctx, skipUnchanged: checkStart != ""}
		if !merging {
			reply, err = runLiveTurns(ctx, turns, harnessTask, live)
		} else if commandChecks(plan) {
			paths, readErr := checkChangedPaths(ctx, checkDir, checkBase)
			if readErr == nil {
				// Git returns nil for an empty diff. Reserve nil for a failed read.
				turns.mergePaths = append([]byte{}, paths...)
			}
			harnessTask.NotesDir = ""
			_, err = turns.Run(ctx, harnessTask)
		}
		sandboxChecks = turns.checkResults
		if !turns.skipUnchanged {
			checkStart = ""
		}
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			err = errors.Join(sandbox.ErrTimeout, err)
		}
	} else if !merging {
		reply, err = runLiveTurns(ctx, runner, harnessTask, live)
	}
	// The checks and the result never see the notes, which are outside the worktree.
	dropNotes()
	returned := handIn.uploadFiles(parent, client, claim)
	var left *restjobs.HandIn
	var turnReport *restjobs.AgentReport
	var pullRequest string
	var proof []restjobs.ProofFile
	if err == nil {
		// Before the checks, which run the project's own programs.
		redact := func(text string) string { return redactAttemptSecrets(text, client, claim) }
		pullRequest = handIn.pullRequest(redact)
		turnReport = handIn.turnReport(redact)
		proof = readProof(ctx, handIn, &pullRequest, &reply.Text, redact)
		left = handIn.read(func(text string) string { return redactWholeSecrets(text, client, claim) })
	}
	if combine != nil {
		// The helper files are not part of the result, so they go before checks and the result commit.
		_ = os.RemoveAll(filepath.Join(ws.WorktreePath, projectsfolder.CombineDirName))
	}
	if followup {
		_ = os.RemoveAll(filepath.Join(ws.WorktreePath, projectsfolder.FollowupDirName))
	}
	if ownsSources {
		// The source copies are not part of the result either.
		removeNotebookSources(ws.WorktreePath)
	}
	// sandboxFailed records that the sandbox, Docker, or the gateway failed the
	// job, so the Controller can say the agent did not.
	sandboxFailed := false
	if err != nil && !errors.Is(err, context.Canceled) {
		switch {
		case sandboxed && (merging || !sandboxBlamesAgent(ctx, err)):
			// The sandbox, Docker, or the gateway failed, not the agent, so
			// its model settings stay confirmed.
			log.Printf("job %s failed in the sandbox infrastructure, not the agent: %v", job.ID, err)
			sandboxFailed = ctx.Err() == nil
		case claim.Harness != nil:
			client.reportHarnessExecutionFailure(parent, claim.Harness.Agent, claim.Harness.HarnessSettings)
		}
	}
	reply = cleanTaskReply(reply, harnessTask.ReplyLimit, client, claim)
	harnessSucceeded := err == nil
	var awaitingAnswer *restjobs.AwaitingAnswer
	if askOwner && reply.Text != "" {
		question, asked := harness.ParseAsk(reply.Text, nonce)
		if asked && harnessSucceeded {
			awaitingAnswer = &restjobs.AwaitingAnswer{Question: question}
		}
		// The marker is internal, so it goes before the reply reaches the pull request or the Controller.
		reply.Text = harness.HideAskMarkers(reply.Text, question)
		reply.Truncated = reply.Text != "" && reply.Truncated
	}
	said := restjobs.VerificationEvidence{AwaitingAnswer: awaitingAnswer, Report: turnReport}
	said.SettleReport(restjobs.StatusSucceeded)
	awaitingAnswer, turnReport = said.AwaitingAnswer, said.Report
	evidence := remoteCheckEvidence(config.VerificationChecks)
	redact := func(text string) string { return redactAttemptSecrets(text, client, claim) }
	hideCutCheckOutput(sandboxChecks, attemptSecrets(client, claim))
	cacheRoot := filepath.Join(resultsBase, "check-cache")
	if client.host != nil {
		// A confined check can write its caches, so each project has its own.
		cacheRoot = filepath.Join(cacheRoot, AliasDirectory(job.Request.Repository))
	}
	switch {
	case err != nil:
		if len(sandboxChecks) > 0 {
			// The run ended while its checks ran. Its own error stands.
			plan.redact = redact
			evidence, _ = sandboxCheckEvidence(plan, sandboxChecks)
		}
		if sandboxFailed {
			evidence.Limitations = append(evidence.Limitations, restjobs.LimitationSandboxUnavailable)
		}
		if sandboxed && agent.keep != nil && errors.Is(err, sandbox.ErrWorkLost) {
			limitation := restjobs.LimitationWorkNotKept
			if stopRequested(ctx) {
				limitation = restjobs.LimitationStoppedWorkNotKept
			}
			evidence.Limitations = append(evidence.Limitations, limitation)
		}
	case len(sandboxChecks) == 0 && plan.skipIfUnchanged(ctx, checkDir, checkStart):
		evidence = plan.evidence()
	case sandboxed && commandChecks(plan):
		plan.redact = redact
		evidence, err = sandboxCheckEvidence(plan, sandboxChecks)
	case sandboxed:
		plan = sandboxHostCheckPlan(plan, attemptCheckPlan(config, checkDir, claim.ChecksPreset, notebook), checkDir)
		plan.redact = redact
		plan.since = checkBase
		evidence, err = runRemoteCheckPlanIn(ctx, client.host, checkDir, plan, cacheRoot)
	default:
		plan = attemptCheckPlan(config, checkDir, claim.ChecksPreset, notebook)
		plan.redact = redact
		plan.since = checkBase
		evidence, err = runRemoteCheckPlanIn(ctx, client.host, checkDir, plan, cacheRoot)
	}
	if live.workLost() && len(evidence.Limitations) < 4 {
		evidence.Limitations = append(evidence.Limitations, restjobs.LimitationNotePausedWorkNotKept)
	}
	// A check often fails on half-done work. When the agent asked a question, the
	// failed check is recorded and nothing is published; the changes stay in the
	// Thread's workspace for the run that follows the answer.
	unpublished := false
	if errors.Is(err, errCheckNotPassed) && awaitingAnswer != nil && ctx.Err() == nil {
		unpublished, err = true, nil
	}
	evidence.Run = runSummary(harnessTask, sandboxed, redact)
	evidence.Notes, evidence.NotesLeftOut = restjobs.ListRunNotes(notes)
	if research && len(webSources) == 0 {
		evidence.Limitations = append(evidence.Limitations, restjobs.LimitationWebResearchEmpty)
	}
	// Changes are computed after checks, so advisory checks have already removed
	// what they created and the evidence matches the commit. A projects-folder
	// ticket offers the changes a run lists for approval, so a run that saved no
	// branch lists none; the next run that saves one lists them.
	if harnessSucceeded {
		listChanges := job.Request.NoPublish || !(unpublished && claim.FolderProject != nil)
		gitErr := restworker.RemoveNestedRepositories(ctx, ws.WorktreePath)
		if gitErr == nil && listChanges {
			if merging {
				evidence.Changes, evidence.ChangesTruncated, gitErr = remoteChangesFromTree(ctx, checkDir, reviewBase, updateCommit)
			} else {
				evidence.Changes, evidence.ChangesTruncated, gitErr = remoteChangedFilesSince(ctx, ws.WorktreePath, since)
			}
			if gitErr != nil && err == nil {
				evidence.Failure = restjobs.FailureSave
			}
		}
		if gitErr != nil {
			log.Printf("job %s: cannot list changes: %v", job.ID, gitErr)
			if err == nil && evidence.Failure == "" {
				evidence.Failure = restjobs.FailureWorkspace
			}
			err = errors.Join(err, gitErr)
		}
	}
	// Without GitHub there is no pull request, so the owner gets the change as
	// a download instead. An upload can succeed even when its receipt is lost.
	if !job.Request.NoPublish && (err == nil || !client.delivery.Load()) && harnessSucceeded && len(evidence.Changes) > 0 && claim.FolderProject == nil && (claim.Publication == nil || claim.Publication.Provider == "") {
		if !client.saveDownload(scanAttempt(ctx, client, claim), claim.Attempt, ws.WorktreePath, job.Request.Task, copyInfo{Base: since}) {
			evidence.Limitations = append(evidence.Limitations, restjobs.LimitationDownload)
		}
	}
	if failure := harnessFailure(err); failure != "" {
		evidence.Failure = failure
	}
	prepare := func(change restprovider.Change) (string, error) {
		if merging {
			// Import only the checked commit for publication and delivery retries.
			err := remoteChangesGit(ctx, ws.WorktreePath, nil, "-c", "protocol.allow=never", "-c", "protocol.file.allow=always", "fetch", "--no-auto-maintenance", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--", reviewSource, updateCommit).Run()
			return updateCommit, err
		}
		commit, err := restworker.PrepareRemoteProviderBranch(ctx, ws.WorktreePath, job.ID, config.CommitName, config.CommitEmail, change.CommitMessage())
		// The previous attempt committed the files but could not publish them. Its commit is now on this job's branch.
		if errors.Is(err, restworker.ErrNoProviderChanges) && since == saved && len(evidence.Changes) > 0 {
			return remoteChangesOutput(remoteChangesGit(ctx, ws.WorktreePath, nil, "rev-parse", "--verify", "HEAD^{commit}"))
		}
		if errors.Is(err, restworker.ErrNoProviderChanges) && continuing && change.AgentTitle != "" && !change.FilesTruncated && awaitingAnswer == nil {
			if reviewHead != claim.Publication.PreviousCommit {
				return "", restprovider.ReviewRefusal(restjobs.FailureReviewChanged)
			}
			return reviewHead, nil
		}
		return commit, err
	}
	advance := func(commit string) error {
		saveCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		return remoteChangesGit(saveCtx, ws.WorktreePath, nil, "update-ref", "--no-deref", saved, commit).Run()
	}
	var published string
	_, format := restjobs.CriteriaInstructions(claim.AgentPrompt)
	clean := func(text string) string { return redact(workflow.TerminalSafeText(text)) }
	report := restjobs.ParseCriteria(reply.Text, format, reply.Truncated, clean)
	publicReply := sandbox.PublicationProof(report.Text, false)
	reply.Text = sandbox.ProofText(reply.Text, false)
	if err == nil && !job.Request.NoPublish && !unpublished && claim.FolderProject != nil && harnessSucceeded && len(evidence.Changes) > 0 {
		// The result is a branch in the project, never a zip. A failed store fails the job.
		change := restprovider.Change{JobID: job.ID, Task: job.Request.Task, Reply: publicReply}
		var commit string
		commitErr := startErr
		if commitErr == nil {
			commit, commitErr = prepare(change)
		}
		if commitErr == nil {
			commitErr = folder.PublishFrom(ctx, claim.FolderProject.Alias, ws.WorktreePath, commit, job.ID[:8], start)
		}
		if commitErr == nil {
			published = commit
			client.recordFolderPublished(folderPublished{JobID: job.ID, Project: claim.FolderProject.Alias})
			if resume {
				evidence.Changes, evidence.ChangesTruncated = folderChangesEvidence(ctx, config.ProjectsFolder, claim.FolderProject.Alias, ws.WorktreePath, job.ID, evidence.Changes, evidence.ChangesTruncated)
			}
		}
		err = commitErr
		if err != nil {
			evidence.Failure = restjobs.FailureSave
		}
	}
	var commit string
	var publication *restjobs.RemotePublicationResult
	var blocked bool
	if err == nil && !unpublished && claim.Publication != nil && claim.Publication.Provider != "" {
		change := restprovider.Change{JobID: job.ID, Task: job.Request.Task, Reply: publicReply, NoChecksReason: noChecksReason(plan.limitation), Files: hideAttemptChanges(evidence.Changes, client, claim), FilesTruncated: evidence.ChangesTruncated}
		change.ReviewHead = reviewHead
		if merging {
			change.ReviewBase = reviewBase
		}
		change.SetPullRequest(pullRequest)
		change.SetRequirements(restjobs.PublicationCriteria(claim.AgentPrompt), proof)
		if source := job.Request.IssueProvenance; source != nil && source.Tracker == "github" && claim.Publication.Provider == restjobs.ProviderGitHub {
			change.SourceRepository, change.IssueNumber = source.SourceRepository, source.IssueNumber
		}
		// The Worker names checks in the pull request only; Controller evidence
		// keeps the check-NN or detected-ID names.
		for i, check := range evidence.Checks {
			name := check.Name
			if i < len(plan.checks) {
				name = pullRequestCheckName(plan.checks[i])
			}
			outcome := check.Outcome
			if outcome == restjobs.VerificationNotCompleted && check.Detail == restjobs.VerificationSkippedDetail {
				outcome = "skipped"
			}
			change.Checks = append(change.Checks, restprovider.Check{Name: name, Outcome: outcome})
		}
		commit, err = prepare(change)
		if err == nil {
			var report secretscan.Result
			commit, report = restworker.CheckPublication(scanAttempt(ctx, client, claim), ws.WorktreePath, sentBase(ctx, ws, claim.Published), commit, change, true)
			if !report.Clean() {
				blocked = true
				publication, err = client.holdChanges(ctx, claim, ws.WorktreePath, commit, change, report)
				evidence.Changes, evidence.ChangesTruncated = nil, false
				evidence.Notes, evidence.NotesLeftOut = nil, nil
				for i, c := range evidence.Checks {
					evidence.Checks[i] = restjobs.VerificationCheck{Name: c.Name, Outcome: c.Outcome}
					switch c.Detail {
					case restjobs.VerificationSkippedDetail, checkTimeLimit(), checkBudgetLimit:
						evidence.Checks[i].Detail = c.Detail
					}
				}
			}
		}
		if err == nil {
			sender := publisher
			if since == saved && publisher != nil {
				sender = countedPublisher{publisher, advance, func() (string, error) {
					return remoteChangesOutput(remoteChangesGit(ctx, ws.WorktreePath, nil, "rev-parse", "--verify", saved))
				}}
			}
			result, publishErr := publishRemoteChanges(ctx, sender, claim, ws.WorktreePath, commit, change, func(intentCtx context.Context, commit string) error {
				return client.recordPublicationIntent(intentCtx, claim.Attempt, commit, change)
			})
			publication, err = &result, publishErr
		} else if errors.Is(err, restworker.ErrNoProviderChanges) {
			// Only a ticket can receive an answer instead of a published change.
			if awaitingAnswer != nil || returned || handedInFiles(left) || thread && report.Answered() && len(evidence.Changes) == 0 && !evidence.ChangesTruncated {
				err = nil
			}
		}
		if errors.Is(err, restworker.ErrNoProviderChanges) {
			evidence.Failure = restjobs.FailureNoChanges
		} else if blocked && publication != nil && publication.Held != nil {
			evidence.Failure = restjobs.FailureSecret
		} else if errors.Is(err, restprovider.ErrPushRefused) || errors.Is(err, restprovider.ErrDescriptionRefused) {
			evidence.Failure = refusalReason(err)
		} else if err != nil {
			evidence.Failure = restjobs.FailurePublish
		}
	}
	if err != nil && ctx.Err() == context.DeadlineExceeded && !evidence.Failure.PublicationRefused() && !blocked {
		evidence.Failure = restjobs.FailureTimeout
	}
	if err != nil && client.delivery.Load() && claim.FolderProject == nil && ws.SourceRevision.Commit != "" {
		// The publication ref may name a push that never arrived.
		copyCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		info := copyInfo{Base: ws.SourceRevision.Commit, Commit: commit, Unfinished: commit == ""}
		if !client.saveDownload(scanAttempt(copyCtx, client, claim), claim.Attempt, ws.WorktreePath, job.Request.Task, info) {
			evidence.Limitations = append(evidence.Limitations, restjobs.LimitationDownload)
		}
		stop()
	}
	if thread && !blocked {
		if handIn != nil && handIn.unreported {
			reply.Text = handIn.withUploadWarning(reply.Text)
			reply = cleanTaskReply(reply, harnessTask.ReplyLimit, client, claim)
		}
		evidence.Reply, evidence.ReplyTruncated, evidence.Report = reply.Text, reply.Truncated, turnReport
	}
	if err == nil {
		evidence.AwaitingAnswer = awaitingAnswer
	}
	finishErr := finishRemoteExecutionWithPublication(parent, cancel, heartbeat, config, client, claim, evidence, err, publication, left)
	if finishErr == nil && parent.Err() == nil && len(proof) > 0 && awaitingAnswer == nil && !blocked {
		if warning := client.sendProof(parent, claim, proof); warning != "" {
			log.Printf("job %s: %s", job.ID, warning)
		}
	}
	// A stopped Worker can return nil without sending finish. Keep that folder result for the next run.
	if finishErr == nil && parent.Err() == nil && err == nil && since == saved && claim.FolderProject != nil && published != "" {
		return advance(published)
	}
	return finishErr
}

// makeAgentStateDir creates an agent's own folder in a Thread's state. An earlier run may have had the whole state
// folder and left a link at the same name, so a path that leads out of the state folder is refused.
func makeAgentStateDir(statePath, agent string) error {
	root, err := os.OpenRoot(statePath)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := filepath.Join("agents", agent)
	if err := root.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	opened, err := root.OpenRoot(dir)
	if err != nil {
		return err
	}
	return opened.Close()
}

func attemptCheckPlan(config restserver.RemoteWorkerConfig, worktree, preset string, notebook bool) remoteCheckPlan {
	if notebook {
		return notebookCheckPlan()
	}
	return planRemoteChecks(config, worktree, preset)
}

// commandChecks reports whether plan runs programs, which a sandboxed Worker
// runs only in the sandbox.
func commandChecks(plan remoteCheckPlan) bool {
	return len(plan.checks) > 0 && !plan.checks[0].Website
}

// sandboxHostCheckPlan is what a sandboxed Worker checks on its own host once
// the patch is applied, when before, planned ahead of the agent, sent no
// command into the sandbox. after is the plan for the changed project. A
// command check never runs on the host, so a project that gained one keeps
// before. The website check reads files only, so its pages are listed again.
func sandboxHostCheckPlan(before, after remoteCheckPlan, worktree string) remoteCheckPlan {
	switch {
	case !commandChecks(after):
		return after
	case len(before.checks) > 0:
		return websiteCheckPlan(worktree)
	}
	return before
}

// hideCutCheckOutput drops the end of a secret at the start of a check's output. The sandbox cuts the output and does not
// know every secret of the Worker. It keeps whole lines, unless one line alone is too long.
func hideCutCheckOutput(results []sandbox.CheckResult, secrets []knownSecret) {
	for i := range results {
		output := results[i].Output
		if !results[i].OutputTruncated || strings.Contains(output, "\n") {
			continue
		}
		results[i].Output = hideSpans(output, append(secretSpans(output, secrets), cutStart(output, secrets)))
	}
}

func sandboxCheckSpecs(plan remoteCheckPlan) []sandbox.CheckSpec {
	if !commandChecks(plan) {
		return nil
	}
	specs := make([]sandbox.CheckSpec, len(plan.checks))
	for i, check := range plan.checks {
		specs[i] = sandbox.CheckSpec{Name: check.Name, Argv: check.Argv, Advisory: check.Advisory, TimeoutSeconds: max(1, int(remoteCheckTimeout/time.Second))}
	}
	return specs
}

// sandboxCheckEvidence records the outcomes the sandbox returned, which
// runAttempt has matched to plan. A configured check that neither passed nor skipped fails
// the job, as on the host.
func sandboxCheckEvidence(plan remoteCheckPlan, results []sandbox.CheckResult) (restjobs.VerificationEvidence, error) {
	evidence := plan.evidence()
	var err error
	for i, result := range results {
		check := &evidence.Checks[i]
		check.Outcome, check.DurationMS = string(result.Outcome), result.DurationMS
		if argv := plan.checks[i].Argv; len(argv) != 0 && knownCheckProgram(argv[0]) {
			program := restjobs.CheckSetup{Program: argv[0], Environment: "sandbox"}
			switch {
			case result.Outcome == sandbox.CheckNotCompleted && result.Reason == sandbox.CheckMissingTool:
				check.Setup = &program
			case result.Outcome == sandbox.CheckPassed:
				check.Confirmed = &[]restjobs.CheckSetup{program}
			}
		}
		// The helper has cleaned and cut the output. Clean it again: it comes from the sandbox.
		check.Output, check.OutputTruncated = checkoutput.Clean(result.Output, check.Outcome, plan.redact)
		check.OutputTruncated = check.OutputTruncated || result.OutputTruncated
		switch result.Reason {
		case sandbox.CheckMissingTool:
			check.Detail = sandboxMissingToolDetail
		case sandbox.CheckCannotRun:
			check.Detail = "Could not start the check."
		case sandbox.CheckBudget:
			check.Detail = checkBudgetLimit
		case sandbox.CheckTimeout:
			check.Detail = checkTimeLimit()
		case sandbox.CheckNotRun:
			if result.DurationMS > 0 {
				check.Detail = restjobs.VerificationSkippedDetail
				continue
			}
			check.Detail = "An earlier check stopped the run."
		}
		if result.Outcome != sandbox.CheckPassed && !plan.checks[i].Advisory && err == nil {
			err = errCheckNotPassed
		}
	}
	return evidence, err
}

func runSummary(task harness.Task, sandboxed bool, redact func(string) string) *restjobs.RunSummary {
	usage := task.Usage.Report()
	if usage != nil && redact(usage.Model) != usage.Model {
		usage.Model = ""
		if !usage.Valid() {
			usage = nil
		}
	}
	run := &restjobs.RunSummary{Isolation: restjobs.IsolationProcess, Usage: usage}
	if sandboxed {
		run.Isolation = restjobs.IsolationSandbox
	}
	return run
}

// Clean the same final message for successful and failed runs, before it can enter a PR or evidence.
func cleanTaskReply(reply harness.Reply, limit int, client *remoteWorkerClient, claim remoteWorkerClaim) harness.Reply {
	secrets := attemptSecrets(client, claim)
	text := strings.TrimSpace(workflow.TerminalSafeText(strings.ToValidUTF8(reply.Text, "")))
	spans := secretSpans(text, secrets)
	if reply.Truncated {
		spans = append(spans, cutEnd(text, secrets))
	}
	text = strings.TrimSpace(hideSpans(text, spans))
	if len(text) > limit {
		text = text[:limit]
		text = strings.ToValidUTF8(text, "")
		reply.Truncated = true
	}
	return harness.Reply{Text: text, Truncated: reply.Truncated && text != ""}
}

// redactAttemptSecrets hides every secret this Worker holds for claim, and its own sign-in values.
func redactAttemptSecrets(text string, client *remoteWorkerClient, claim remoteWorkerClaim) string {
	return hideSecrets(text, attemptSecrets(client, claim))
}

// redactWholeSecrets is redactAttemptSecrets for a text that nothing cut. Another token that only starts like one stays.
func redactWholeSecrets(text string, client *remoteWorkerClient, claim remoteWorkerClaim) string {
	secrets := attemptSecrets(client, claim)
	for i := range secrets {
		secrets[i].start = len(secrets[i].value)
	}
	return hideSecrets(text, secrets)
}

// hideAttemptChanges hides the same in the list of changed files.
func hideAttemptChanges(changes []restjobs.ChangedFile, client *remoteWorkerClient, claim remoteWorkerClaim) []restjobs.ChangedFile {
	secrets := slices.DeleteFunc(attemptSecrets(client, claim), func(secret knownSecret) bool {
		return len(secret.value) < len(redactedText) // the list has a size limit, so it must not grow
	})
	changes = slices.Clone(changes)
	for i := range changes {
		changes[i].Path, changes[i].Preview = hideSecrets(changes[i].Path, secrets), hideSecrets(changes[i].Preview, secrets)
	}
	return changes
}

// scanAttempt makes the secret check before a push or a download also look for these values.
func scanAttempt(ctx context.Context, client *remoteWorkerClient, claim remoteWorkerClaim) context.Context {
	var values []string
	for _, secret := range attemptSecrets(client, claim) {
		if len(secret.value) >= minOwnSecret {
			values = append(values, secret.value)
		}
	}
	return secretscan.WithKnown(ctx, values)
}

// knownSecret is a value to hide, and also any start of it with at least start bytes: the harness cuts long replies,
// possibly inside a secret.
type knownSecret struct {
	value string
	start int
}

func attemptSecrets(client *remoteWorkerClient, claim remoteWorkerClaim) []knownSecret {
	var secrets []knownSecret
	add := func(value string, start int) {
		if value == "" {
			return
		}
		secrets = append(secrets, knownSecret{value, min(len(value), start)})
		if escaped := url.QueryEscape(value); escaped != value {
			secrets = append(secrets, knownSecret{escaped, min(len(escaped), start)})
		}
	}
	add(client.secret, minSecretPrefix)
	add(client.providerToken, minSecretPrefix)
	add(claim.Attempt.OwnerToken, minSecretPrefix)
	if claim.Harness != nil {
		add(claim.Harness.APIKey, minSecretPrefix)
	}
	if claim.GitHubProject != nil {
		add(claim.GitHubProject.Token, minSecretPrefix)
	}
	for _, value := range client.ownSignInValues() {
		add(value, ownSecretMatch(value))
	}
	return secrets
}

const (
	// minSecretPrefix is long enough to skip ordinary words that share a token's public prefix, such as github_pat_.
	minSecretPrefix = 12
	redactedText    = "[redacted]"
)

// hideSecrets finds all secrets before it hides one: two tokens of one kind can start with the same text.
func hideSecrets(text string, secrets []knownSecret) string {
	return hideSpans(text, secretSpans(text, secrets))
}

// secretSpan is a secret in a text. An edge is a piece of one at a cut: it goes without a mark.
type secretSpan struct {
	from, to int
	edge     bool
}

func secretSpans(text string, secrets []knownSecret) []secretSpan {
	var spans []secretSpan
	for _, secret := range secrets {
		for from := 0; secret.start > 0; {
			at := strings.Index(text[from:], secret.value[:secret.start])
			if at < 0 {
				break
			}
			at += from
			from = at + 1 // a whole secret can begin inside what looks like the start of one
			to := at + secret.start
			for n := secret.start; n < len(secret.value) && to < len(text) && text[to] == secret.value[n]; n++ {
				to++
			}
			spans = append(spans, secretSpan{at, to, false})
		}
	}
	return spans
}

// cutEnd is the longest start of a secret at the end of a cut text that is too short for secretSpans. As the text is cut
// anyway, it does not matter that this can also be the end of an ordinary word.
func cutEnd(text string, secrets []knownSecret) secretSpan {
	from := len(text)
	for _, secret := range secrets {
		for n := min(secret.start-1, len(text)); n > len(text)-from; n-- {
			if strings.HasSuffix(text, secret.value[:n]) {
				from = len(text) - n
			}
		}
	}
	return secretSpan{from, len(text), true}
}

// cutStart is the longest end of a secret at the start of a text that lost its start.
func cutStart(text string, secrets []knownSecret) secretSpan {
	to := 0
	for _, secret := range secrets {
		for n := min(len(secret.value), len(text)); n > to; n-- {
			if strings.HasPrefix(text, secret.value[len(secret.value)-n:]) {
				to = n
			}
		}
	}
	return secretSpan{0, to, true}
}

// hideSpans hides spans that overlap as one, so nothing of either stays.
func hideSpans(text string, spans []secretSpan) string {
	slices.SortFunc(spans, func(a, b secretSpan) int { return cmp.Compare(a.from, b.from) })
	var clean strings.Builder
	end := 0
	for i := 0; i < len(spans); {
		one := spans[i]
		for i++; i < len(spans) && spans[i].from < one.to; i++ {
			one.to, one.edge = max(one.to, spans[i].to), one.edge && spans[i].edge
		}
		clean.WriteString(text[end:one.from])
		if !one.edge {
			clean.WriteString(redactedText)
		}
		end = one.to
	}
	clean.WriteString(text[end:])
	return clean.String()
}

func redactSecret(text, secret string) string {
	return hideSecrets(text, []knownSecret{{secret, min(len(secret), minSecretPrefix)}})
}

// runHarnessTask runs task. When a resume finds no retained session, it starts
// once more in the same retained worktree without chat memory: the files
// remain, only the conversation is lost.
func runHarnessTask(ctx context.Context, runner harness.Runner, task harness.Task) (harness.Reply, error) {
	reply, err := runTurn(ctx, runner, task)
	if task.Resume && errors.Is(err, harness.ErrSessionUnavailable) {
		task.Resume = false
		return runTurn(ctx, runner, task)
	}
	return reply, err
}

// briefPrompt is what an admin wrote about the claim's agent. It goes before everything else the agent is told.
func briefPrompt(claim remoteWorkerClaim) string {
	if claim.Harness == nil {
		return ""
	}
	return claim.Harness.Brief.Prompt()
}
