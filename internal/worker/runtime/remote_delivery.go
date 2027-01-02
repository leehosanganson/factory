package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/secretscan"
	restserver "github.com/leehosanganson/factory/internal/server"
	restworker "github.com/leehosanganson/factory/internal/worker"
	restworkspace "github.com/leehosanganson/factory/internal/workspace"
)

func (c *remoteWorkerClient) takeDelivery(parent context.Context, config restserver.RemoteWorkerConfig) {
	const path = "/v1/worker/delivery"
	var reply struct {
		Task   restjobs.DeliveryTask `json:"task"`
		Alias  string                `json:"alias"`
		Thread string                `json:"thread_id"`
		Token  string                `json:"token"`
	}
	code, err := c.do(parent, http.MethodPost, path, map[string]string{"worker_id": c.workerID, "boot_id": c.bootID}, &reply)
	if err != nil || code != 200 {
		return
	}
	parent, stop := context.WithTimeout(parent, 2*time.Minute)
	defer stop()
	d := reply.Task
	if !remoteWorkerTokenPattern.MatchString(d.OwnerToken) || !remoteWorkerJobIDPattern.MatchString(d.JobID) || !remoteWorkerJobIDPattern.MatchString(reply.Thread) {
		return
	}
	lock := ticketLock(reply.Thread)
	lock.RLock()
	defer lock.RUnlock()
	publisher := c.publisher
	root := config.Repositories[reply.Alias]
	if reply.Token != "" {
		if !c.githubProjects || !remoteProjectAliasPattern.MatchString(reply.Alias) || d.Policy.Provider != "github" || !restprovider.ValidRepository(d.Policy.Repository) {
			return
		}
		projects, err := remoteProjectsRoot()
		if err != nil {
			return
		}
		root = filepath.Join(projects, reply.Alias)
		publisher = projectPublisher(remoteWorkerGitHubProject{Alias: reply.Alias, Repository: d.Policy.Repository, BaseBranch: d.Policy.BaseBranch, Token: reply.Token})
	} else if publisher == nil || c.publicationConfig.RemotePublicationPolicy(reply.Alias) != d.Policy.Destination() {
		return
	}
	base, err := ServerResultsBase()
	if err != nil {
		return
	}
	worktree := filepath.Join(base, AliasDirectory(reply.Alias), "threads", reply.Thread, "worktree")
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	var report *secretscan.Result
	var out *restjobs.ProviderOutcome
	var failure restjobs.Failure
	absent := true
	held, ready := heldDescription(d, worktree), d.Check
	if !d.Check {
		m, err := restworkspace.New(restworkspace.Config{RepositoryRoot: root, ResultsRoot: filepath.Join(base, AliasDirectory(reply.Alias), "threads")})
		if err != nil {
			return
		}
		ws, err := m.RetainedWorkspace(reply.Thread)
		if err != nil {
			return
		}
		worktree = ws.WorktreePath
		var change restprovider.Change
		change, ready = restoreDescription(&d, held)
		if !deliveryCommitAvailable(ctx, worktree, d.Commit, change) {
			return
		}
		if ready && !d.Allowed {
			claim := remoteWorkerClaim{Attempt: remoteWorkerAttempt{OwnerToken: d.OwnerToken}, GitHubProject: &remoteWorkerGitHubProject{Token: reply.Token}}
			_, r := restworker.CheckPublication(scanAttempt(ctx, c, claim), worktree, sentBase(ctx, ws, d.Published), d.Commit, change, false)
			if !r.Clean() {
				report = &r
			}
		}
		const ref = "refs/factory/published"
		publisher = countedPublisher{publisher, func(commit string) error {
			return remoteChangesGit(ctx, worktree, nil, "update-ref", "--no-deref", ref, commit).Run()
		}, func() (string, error) {
			return remoteChangesOutput(remoteChangesGit(ctx, worktree, nil, "rev-parse", "--verify", ref))
		}}
	}
	if ready && report == nil {
		out, absent, failure = runDelivery(ctx, publisher, d, worktree)
	}
	result := map[string]any{"worker_id": c.workerID, "boot_id": c.bootID, "owner_token": d.OwnerToken, "job_id": d.JobID, "version": d.Version, "absent": absent}
	workflowDenied := failure == restjobs.FailureWorkflowPermission
	if workflowDenied {
		result["workflow_denied"] = true
	} else if failure.ReviewRefused() {
		result["failure"] = failure
	}
	if report != nil && c.secretCheck.Load() {
		result["secret_check"] = report
	}
	if out != nil {
		result["outcome"] = out
	}
	if out != nil && held != "" {
		// The work is sent. A lost answer is found again by job and commit.
		_ = os.Remove(held)
	}
	// Retry only the acknowledgement. Never repeat a provider write after losing its answer.
	for parent.Err() == nil {
		status, err := c.do(parent, http.MethodPost, path, result, nil)
		if status == http.StatusBadRequest && workflowDenied {
			delete(result, "workflow_denied")
			workflowDenied = false
			continue
		}
		var retry remoteWorkerRetryableError
		if !errors.As(err, &retry) || !waitRemoteWorkerRetry(parent) {
			return
		}
	}
}

// heldDescription is the file that keeps the description on this computer, or
// empty when the description came with the task.
func deliveryCommitAvailable(ctx context.Context, worktree, commit string, change restprovider.Change) bool {
	head, err := remoteChangesOutput(remoteChangesGit(ctx, worktree, nil, "rev-parse", "--verify", "HEAD^{commit}"))
	if err != nil || head == commit {
		return err == nil
	}
	// A clean update leaves HEAD at the ticket commit, not the checked merge.
	if change.ReviewBase == "" || head != change.ReviewHead {
		return false
	}
	parents, err := remoteChangesOutput(remoteChangesGit(ctx, worktree, nil, "--no-replace-objects", "show", "-s", "--format=%P", commit))
	return err == nil && parents == head+" "+change.ReviewBase
}

func heldDescription(d restjobs.DeliveryTask, worktree string) string {
	var local struct {
		Digest string `json:"digest"`
	}
	if json.Unmarshal(d.Text, &local) != nil || len(local.Digest) != 64 || strings.Trim(local.Digest, "0123456789abcdef") != "" {
		return ""
	}
	return filepath.Join(filepath.Dir(worktree), "held-"+local.Digest)
}

// restoreDescription reads the held description. When that file is lost, the
// approved commit still goes out, with a plain title instead.
func restoreDescription(d *restjobs.DeliveryTask, held string) (change restprovider.Change, ok bool) {
	if held != "" {
		text, err := os.ReadFile(held)
		if err != nil || "held-"+fmt.Sprintf("%x", sha256.Sum256(text)) != filepath.Base(held) {
			var metadata restjobs.HeldPublication
			if json.Unmarshal(d.Text, &metadata) != nil {
				return change, false
			}
			change = restprovider.Change{JobID: d.JobID, ReviewHead: metadata.ReviewHead, ReviewBase: metadata.ReviewBase}
			d.Text, _ = json.Marshal(change)
			return change, true
		}
		d.Text = text
	}
	return change, json.Unmarshal(d.Text, &change) == nil && change.JobID == d.JobID
}

func runDelivery(ctx context.Context, p restprovider.Publisher, d restjobs.DeliveryTask, worktree string) (*restjobs.ProviderOutcome, bool, restjobs.Failure) {
	// A check only reads, and finds the work by its job and commit.
	change := restprovider.Change{JobID: d.JobID}
	if !d.Check && (json.Unmarshal(d.Text, &change) != nil || change.JobID != d.JobID) {
		return nil, false, ""
	}
	request := change.Describe(restprovider.PublishRequest{JobID: d.JobID, Worktree: worktree, Branch: d.Policy.TargetBranch(d.JobID), PullNumber: d.Policy.PullNumber, PreviousCommit: d.Policy.PreviousCommit, Commit: d.Commit, Repository: d.Policy.Repository, BaseBranch: d.Policy.BaseBranch})
	var out restprovider.Outcome
	var err error
	if d.Check {
		reader, ok := p.(restprovider.Reconciler)
		if !ok {
			return nil, false, ""
		}
		out, err = reader.Reconcile(ctx, request)
		if err != nil {
			return nil, errors.Is(err, restprovider.ErrPublicationAbsent), ""
		}
	} else {
		out, err = p.Publish(ctx, request)
		if err != nil {
			if errors.Is(err, restprovider.ErrPushRefused) || errors.Is(err, restprovider.ErrDescriptionRefused) {
				return nil, true, refusalReason(err)
			}
			return nil, errors.Is(err, restprovider.ErrNotSent), ""
		}
	}
	return &restjobs.ProviderOutcome{Provider: out.Provider, Repository: out.Repository, Branch: out.Branch, Commit: out.Commit, Number: out.Number, URL: out.URL, State: out.State}, false, ""
}
