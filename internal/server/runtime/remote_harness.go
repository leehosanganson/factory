package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
	restworker "github.com/leehosanganson/factory/internal/worker"
	restworkspace "github.com/leehosanganson/factory/internal/workspace"
)

func runRemoteHarnessAttempt(parent, jobCtx context.Context, cancel context.CancelFunc, heartbeat <-chan remoteHeartbeatResult, config restserver.RemoteWorkerConfig, client *remoteWorkerClient, claim remoteWorkerClaim, runner harness.Runner, root, resultsBase string) error {
	timeout, _ := time.ParseDuration(config.Limits.JobTimeout)
	ctx, stop := context.WithTimeout(jobCtx, timeout)
	defer stop()
	job := claim.Job
	thread := job.ThreadID != ""
	id := job.ID
	directory := "tasks"
	if thread {
		if !remoteWorkerJobIDPattern.MatchString(job.ThreadID) || job.ThreadPosition < 1 {
			return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim)
		}
		id = job.ThreadID
		directory = "threads"
	}
	manager, err := restworkspace.New(restworkspace.Config{RepositoryRoot: root, ResultsRoot: filepath.Join(resultsBase, aliasDirectory(job.Request.Repository), directory)})
	if err != nil {
		return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim)
	}
	var ws restworkspace.Workspace
	resume := thread && job.ThreadPosition > 1
	if resume {
		ws, err = manager.RetainedWorkspace(id)
	} else {
		ws, err = manager.CreateContext(ctx, id)
	}
	if err != nil {
		return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim)
	}
	reply, err := runner.Run(ctx, harness.Task{
		WorkDir: ws.WorktreePath, StateDir: ws.StatePath,
		Prompt: job.Request.Task, ReplyLimit: min(config.Limits.HarnessOutputBytes, restjobs.MaxTaskReplyBytes), Resume: resume,
	})
	if err != nil && !errors.Is(err, context.Canceled) && claim.Harness != nil {
		client.reportHarnessExecutionFailure(parent, claim.Harness.HarnessSettings)
	}
	harnessSucceeded := err == nil
	evidence := remoteCheckEvidence(config.VerificationChecks)
	if err == nil {
		evidence, err = runRemoteChecks(ctx, ws.WorktreePath, config.VerificationChecks)
	}
	if harnessSucceeded {
		evidence.Changes, evidence.ChangesTruncated = remoteChangesEvidence(ctx, ws.WorktreePath)
	}
	var publication *restjobs.RemotePublicationResult
	if err == nil && claim.Publication != nil && claim.Publication.Provider != "" {
		var commit string
		change := restprovider.Change{JobID: job.ID, Task: job.Request.Task, Reply: reply.Text}
		// The Worker names checks by their configured command in the pull
		// request only; Controller evidence keeps the anonymous check-NN names.
		for i, check := range evidence.Checks {
			name := check.Name
			if i < len(config.VerificationChecks) {
				name = strings.Join(config.VerificationChecks[i], " ")
			}
			change.Checks = append(change.Checks, restprovider.Check{Name: name, Outcome: check.Outcome})
		}
		commit, err = restworker.PrepareRemoteProviderBranch(ctx, ws.WorktreePath, job.ID, config.CommitName, config.CommitEmail, change.CommitMessage())
		if err == nil {
			result, publishErr := publishRemoteChanges(ctx, client.publisher, claim, ws.WorktreePath, commit, change, func(intentCtx context.Context, commit string) error {
				return client.recordPublicationIntent(intentCtx, claim.Attempt, commit)
			})
			publication, err = &result, publishErr
		}
	}
	if thread {
		evidence.Reply, evidence.ReplyTruncated = reply.Text, reply.Truncated
	}
	return finishRemoteExecutionWithPublication(parent, cancel, heartbeat, config, client, claim, evidence, err, publication)
}
