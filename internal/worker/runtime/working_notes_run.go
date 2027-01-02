package runtime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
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
	if os.MkdirAll(base, 0700) != nil {
		return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, restjobs.FailureStart)
	}
	output, err := os.MkdirTemp(base, "run-")
	if err != nil {
		return finishRemoteWorkerFailure(parent, cancel, heartbeat, config, client, claim, restjobs.FailureWorkspace)
	}
	defer removeWorkingTree(output)
	claim.noteClient = client
	evidence := notebookCheckPlan().evidence()
	var reply harness.Reply
	var agentErr error
	var left *restjobs.HandIn
	var proof []restjobs.ProofFile
	readOnly := job.Request.Reply || claim.Review != nil

	limit := min(config.Limits.HarnessOutputBytes, restjobs.MaxTaskReplyBytes)
	if claim.Review != nil {
		limit = min(config.Limits.HarnessOutputBytes, restjobs.MaxCheckReportBytes)
	}
	redact := func(text string) string { return redactAttemptSecrets(text, client, claim) }
	result, err := client.runInNotes(ctx, claim, output, readOnly, func(dir string, report *sandbox.NoteReport) error {
		agent, sandboxed := runner.(sandboxAgent)
		notesDir, intro, notes := notesForAgent(ctx, config, claim, output, sandboxed)
		request := notebookTaskPrompt(job.ID, job.Request.Task, nil)
		if readOnly {
			request = job.Request.Task
		} else if len(job.Request.Sources) > 0 || job.Request.WebResearch {
			reference := cmp.Or(notesDir, filepath.Join(output, "references"))
			web, err := claim.workingSources(ctx, filepath.Join(reference, projectsfolder.SourcesWorkDirName))
			// The search can take a minute. What was copied before it must not reach an agent that may not have it now.
			if err := claim.checkNotes(ctx); err != nil {
				return err
			}
			if err != nil {
				return err
			}
			if len(job.Request.Sources)+len(web) > 0 {
				notesDir = reference
				seen := notesDir
				if sandboxed {
					seen = sandbox.AgentNotesDir
				}
				request = notebookTaskPromptIn(filepath.Join(seen, projectsfolder.SourcesWorkDirName), job.ID, job.Request.Task, job.Request.Sources, web...)
			}
		}
		change := false
		if previous := claim.NotebookFollowup; previous != nil && !job.Request.Reply {
			reference := cmp.Or(notesDir, filepath.Join(output, "references"))
			missing, err := claim.previousNotes(ctx, reference, previous.Previous)
			if err != nil {
				return errWorkingCopy
			}
			if missing && !readOnly {
				request = notebookFreshFollowupPrompt(job.ID, job.Request.Task)
			}
			if !missing {
				change = true
				notesDir = reference
				seen := notesDir
				if sandboxed {
					seen = sandbox.AgentNotesDir
				}
				instruction := "An earlier change is still waiting for review. Compare %[1]s/before/ with %[1]s/after/. Carry its changes forward where needed, including new pages. Copy needed pictures from %[1]s/pages/ to pages/. Do not edit %[1]s/.\n\n"
				if readOnly {
					instruction = "Check the change in %[1]s/: before/ holds the notes without it, after/ holds them with it, and pages/ holds their pictures. Your current folder does not have this change.\n\n"
				}
				request = fmt.Sprintf(instruction, filepath.Join(seen, projectsfolder.FollowupDirName)) + request
			}
		}
		// Checking today's notes instead would approve work that nobody looked at.
		if claim.Review != nil && claim.Review.Files && !change {
			return errWorkingCopy
		}
		state := filepath.Join(output, "state")
		if os.Mkdir(state, 0700) != nil {
			return errWorkingCopy
		}
		if sandboxed {
			runner = &sandboxTurns{agent: agent, jobID: job.ID, generation: claim.Attempt.Generation, outputDir: output, attempt: ctx, notebook: report}
		}
		handIn := prepareHandIn(claim, state, sandboxed)
		prompt := briefPrompt(claim) + handIn.prompt(!readOnly) + intro + job.Comments.Prompt(request) + claim.AgentPrompt
		if claim.Review != nil {
			prompt += checkReportLimit(limit)
		}
		task := harness.Task{WorkDir: dir, StateDir: state, NotesDir: notesDir, HandInDir: handIn.dir(), Prompt: prompt, FreshHistory: ticketHistory(prompt, claim.TicketHistory), ReplyLimit: limit, Usage: &harness.UsageLog{}, OnStep: claim.Attempt.steps.record}
		reply, agentErr = runHarnessTask(ctx, runner, task)
		evidence.Notes, evidence.NotesLeftOut = restjobs.ListRunNotes(notes)
		evidence.Run = runSummary(task, sandboxed, redact)
		handIn.uploadFiles(ctx, client, claim)
		reply.Text = handIn.withUploadWarning(reply.Text)
		if agentErr == nil {
			evidence.Report = handIn.turnReport(redact)
			if !readOnly {
				var noPullRequest string
				proof = readProof(ctx, handIn, &noPullRequest, &reply.Text, redact)
			}
			left = handIn.read(func(text string) string { return redactWholeSecrets(text, client, claim) })
		}
		return agentErr
	})
	switch {
	case ctx.Err() != nil:
		err = ctx.Err()
		evidence.Failure = restjobs.FailureTimeout
	case agentErr != nil:
		evidence.Failure = cmp.Or(harnessFailure(agentErr), restjobs.FailureUnknown)
		if _, ok := runner.(*sandboxTurns); ok && !sandboxBlamesAgent(ctx, agentErr) {
			evidence.Limitations = append(evidence.Limitations, restjobs.LimitationSandboxUnavailable)
			// The agent's own words can say that it changed them.
			reply.Text = strings.TrimSpace("The sandbox could not return the notes. No notes were changed.\n\n" + reply.Text)
		} else if claim.Harness != nil {
			client.reportHarnessExecutionFailure(parent, claim.Harness.Agent, claim.Harness.HarnessSettings)
		}
	case err != nil:
		evidence.Failure = restjobs.FailureSave
		reply = harness.Reply{Text: err.Error()}
		if errors.Is(err, errWorkingCopy) || errors.Is(err, errWorkingStart) {
			evidence.Failure = restjobs.FailureStart
		} else if errors.Is(err, errWorkingAccess) {
			// This failure and the next have the words for people.
			evidence.Failure, reply = restjobs.FailureAccess, harness.Reply{}
		} else if errors.Is(err, errWorkingDocument) {
			evidence.Failure, reply = restjobs.FailureDocument, harness.Reply{}
		}
	case !readOnly && len(result.omitted) > 0:
		reply.Text = result.warning(client, claim) + "\n" + reply.Text
	}
	reply = cleanTaskReply(reply, limit, client, claim)
	if job.Request.Reply && err == nil {
		reply, err = threadReply(reply)
	}
	evidence.Reply, evidence.ReplyTruncated = sandbox.ProofText(reply.Text, false), reply.Truncated
	if err == nil {
		evidence.SettleReport(restjobs.StatusSucceeded)
	}
	finishErr := finishRemoteExecutionWithPublication(parent, cancel, heartbeat, config, client, claim, evidence, err, nil, left)
	if finishErr == nil && parent.Err() == nil && err == nil && len(proof) > 0 && evidence.AwaitingAnswer == nil {
		if warning := client.sendProof(parent, claim, proof); warning != "" {
			log.Printf("job %s: %s", job.ID, warning)
		}
	}
	return finishErr
}
