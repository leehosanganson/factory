package runtime

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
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

func runRemoteReplyAttempt(parent, jobCtx context.Context, cancel context.CancelFunc, heartbeat <-chan remoteHeartbeatResult, config restserver.RemoteWorkerConfig, client *remoteWorkerClient, claim remoteWorkerClaim, runner harness.Runner) error {
	timeout, _ := time.ParseDuration(config.Limits.JobTimeout)
	ctx, stop := context.WithTimeout(jobCtx, timeout)
	defer stop()
	reply, err := runThreadReply(ctx, runner, claim, config.Limits.HarnessOutputBytes)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	evidence := restjobs.VerificationEvidence{Reply: reply.Text, ReplyTruncated: reply.Truncated}
	return finishRemoteExecution(parent, cancel, heartbeat, config, client, claim, evidence, err)
}

func runThreadReply(ctx context.Context, runner harness.Runner, claim remoteWorkerClaim, limit int) (harness.Reply, error) {
	base, err := serverResultsBase()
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
	task := harness.Task{TextOnly: true, WorkDir: dir, Prompt: claim.Job.Request.Task, ReplyLimit: min(limit, restjobs.MaxTaskReplyBytes)}
	var reply harness.Reply
	if agent, ok := runner.(sandboxAgent); ok {
		reply, _, err = agent.runAttempt(ctx, claim.Job.ID, claim.Attempt.Generation, task, nil, dir)
	} else {
		reply, err = runner.Run(ctx, task)
	}
	if err != nil {
		return harness.Reply{}, err
	}
	reply.Text = strings.TrimSpace(reply.Text)
	if reply.Text == "" {
		return harness.Reply{}, errors.New("agent returned an empty reply")
	}
	const maxRunes = 4000
	if runes := []rune(reply.Text); len(runes) > maxRunes {
		reply.Text, reply.Truncated = string(runes[:maxRunes]), true
	}
	return reply, nil
}

// offersLiveNotes reports whether a claim may ask for live steer notes. Only a Worker that runs
// its agents outside a sandbox, with a ready agent that can resume, takes them. Others close
// live notes when a claim arrives and say why.
func (c *remoteWorkerClient) offersLiveNotes() bool {
	if c.liveNotesRejected.Load() || c.sandbox != nil {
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
