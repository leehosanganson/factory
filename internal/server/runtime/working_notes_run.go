package runtime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	"github.com/leehosanganson/factory/internal/sandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const workingNotesRoot = "working-notes"

// The native Worker owns the results lock. Nothing here is a reusable checkout,
// including the agent state and reading copies beside the writable directory.
func runWorkingNotes(parent, jobCtx context.Context, cancel context.CancelFunc, heartbeat <-chan remoteHeartbeatResult, config restserver.RemoteWorkerConfig, client *remoteWorkerClient, claim remoteWorkerClaim, runner harness.Runner, resultsBase string) error {
	timeout, _ := time.ParseDuration(config.Limits.JobTimeout)
	ctx, stop := context.WithTimeout(jobCtx, timeout)
	defer stop()
	job := claim.Job
	base := filepath.Join(resultsBase, workingNotesRoot)
	if len(job.Request.Sources) > 0 || job.Request.WebResearch || os.MkdirAll(base, 0700) != nil {
		return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, restjobs.FailureStart)
	}
	output, err := os.MkdirTemp(base, "run-")
	if err != nil {
		return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, restjobs.FailureWorkspace)
	}
	defer os.RemoveAll(output)
	claim.noteClient = client
	evidence := notebookCheckPlan().evidence()
	var reply harness.Reply
	var agentErr error
	result, err := client.withWorkingNotes(ctx, claim.Attempt, output, func(dir string) error {
		request := notebookTaskPrompt(job.ID, job.Request.Task, nil)
		if previous := claim.NotebookFollowup; previous != nil {
			missing, err := claim.previousNotes(ctx, dir, previous.Previous)
			if err != nil {
				return errWorkingCopy
			}
			defer os.RemoveAll(filepath.Join(dir, projectsfolder.FollowupDirName))
			if missing {
				request = notebookFreshFollowupPrompt(job.ID, job.Request.Task)
			} else {
				request = "An earlier change is still waiting for review. Compare .factory-followup/before/ with .factory-followup/after/. Carry its changes forward where needed, including new pages. Copy needed pictures from .factory-followup/pages/ to pages/. Do not edit .factory-followup/.\n\n" + request
			}
		}
		state := filepath.Join(output, "state")
		if os.Mkdir(state, 0700) != nil {
			return errWorkingCopy
		}
		agent, sandboxed := runner.(sandboxAgent)
		if sandboxed {
			// Docker's snapshot enumerates files with Git. Its patch replaces files,
			// so unmatched moves become removals and additions rather than guessed IDs.
			// Patch application prunes empty folders before writing new paths. Keep
			// pages/ in place even when a rename deletes its last entry first.
			keep := filepath.Join(dir, "pages", ".factory-keep")
			if os.WriteFile(keep, nil, 0600) != nil {
				return errWorkingCopy
			}
			defer os.Remove(keep)
			if exec.CommandContext(ctx, "git", "-C", dir, "init", "-q", "--template=").Run() != nil || exec.CommandContext(ctx, "git", "-C", dir, "add", "-f", "--", ".").Run() != nil {
				return errWorkingCopy
			}
			runner = &sandboxTurns{agent: agent, jobID: job.ID, generation: claim.Attempt.Generation, outputDir: output, attempt: ctx}
		}
		notesDir, intro, notes := notesForAgent(ctx, config, claim, output, sandboxed)
		prompt := briefPrompt(claim) + intro + job.Comments.Prompt(request) + claim.AgentPrompt
		task := harness.Task{WorkDir: dir, StateDir: state, NotesDir: notesDir, Prompt: prompt, FreshHistory: ticketHistory(prompt, claim.TicketHistory), ReplyLimit: min(config.Limits.HarnessOutputBytes, restjobs.MaxTaskReplyBytes), Usage: &harness.UsageLog{}, OnStep: claim.Attempt.steps.record}
		reply, agentErr = runHarnessTask(ctx, runner, task)
		evidence.Notes, evidence.NotesLeftOut = restjobs.ListRunNotes(notes)
		evidence.Run = runSummary(task, sandboxed, func(text string) string { return redactAttemptSecrets(text, client, claim) })
		return agentErr
	})
	switch {
	case ctx.Err() != nil:
		err = ctx.Err()
		evidence.Failure = restjobs.FailureTimeout
	case agentErr != nil:
		evidence.Failure = restjobs.FailureUnknown
	case err != nil:
		evidence.Failure = restjobs.FailureSave
		if errors.Is(err, errWorkingCopy) {
			evidence.Failure = restjobs.FailureStart
		}
		reply = harness.Reply{Text: err.Error()}
	case len(result.omitted) > 0:
		reply.Text = result.warning(client, claim) + "\n" + reply.Text
	}
	reply = cleanTaskReply(reply, restjobs.MaxTaskReplyBytes, client, claim)
	evidence.Reply, evidence.ReplyTruncated = sandbox.ProofText(reply.Text, false), reply.Truncated
	return finishRemoteExecution(parent, cancel, heartbeat, config, client, claim, evidence, err)
}
