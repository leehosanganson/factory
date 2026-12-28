package runtime

import (
	"cmp"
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
	} else if publisher == nil || c.publicationConfig.RemotePublicationPolicy(reply.Alias) != d.Policy {
		return
	}
	base, err := serverResultsBase()
	if err != nil {
		return
	}
	worktree := filepath.Join(base, aliasDirectory(reply.Alias), "threads", reply.Thread, "worktree")
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	var report *secretscan.Result
	if !d.Check {
		m, err := restworkspace.New(restworkspace.Config{RepositoryRoot: root, ResultsRoot: filepath.Join(base, aliasDirectory(reply.Alias), "threads")})
		if err != nil {
			return
		}
		ws, err := m.RetainedWorkspace(reply.Thread)
		if err != nil {
			return
		}
		worktree = ws.WorktreePath
		head, err := remoteChangesOutput(remoteChangesGit(ctx, worktree, nil, "rev-parse", "--verify", "HEAD^{commit}"))
		if err != nil || head != d.Commit {
			return
		}
		if !restoreDescription(&d, worktree) {
			return
		}
		if !d.Allowed {
			var change restprovider.Change
			if json.Unmarshal(d.Text, &change) != nil || change.JobID != d.JobID {
				return
			}
			_, r := restworker.CheckPublication(ctx, worktree, cmp.Or(d.Published, ws.SourceRevision.Commit), d.Commit, change, false)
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
	var out *restjobs.ProviderOutcome
	absent := true
	if report == nil {
		out, absent = runDelivery(ctx, publisher, d, worktree)
	}
	result := map[string]any{"worker_id": c.workerID, "boot_id": c.bootID, "owner_token": d.OwnerToken, "job_id": d.JobID, "version": d.Version, "absent": absent}
	if report != nil && c.secretCheck.Load() {
		result["secret_check"] = report
	}
	if out != nil {
		result["outcome"] = out
	}
	// Retry only the acknowledgement. Never repeat a provider write after losing its answer.
	for parent.Err() == nil {
		_, err = c.do(parent, http.MethodPost, path, result, nil)
		var retry remoteWorkerRetryableError
		if !errors.As(err, &retry) || !waitRemoteWorkerRetry(parent) {
			return
		}
	}
}

func restoreDescription(d *restjobs.DeliveryTask, worktree string) bool {
	var local struct {
		Digest string `json:"digest"`
	}
	if json.Unmarshal(d.Text, &local) != nil {
		return false
	}
	if local.Digest == "" {
		return true
	}
	if len(local.Digest) != 64 || strings.Trim(local.Digest, "0123456789abcdef") != "" {
		return false
	}
	text, err := os.ReadFile(filepath.Join(filepath.Dir(worktree), "held-"+local.Digest))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(text)) != local.Digest {
		return false
	}
	d.Text = text
	return true
}

func runDelivery(ctx context.Context, p restprovider.Publisher, d restjobs.DeliveryTask, worktree string) (*restjobs.ProviderOutcome, bool) {
	if d.Check && !restoreDescription(&d, worktree) {
		return nil, false
	}
	var change restprovider.Change
	if json.Unmarshal(d.Text, &change) != nil || change.JobID != d.JobID {
		return nil, false
	}
	request := change.Describe(restprovider.PublishRequest{JobID: d.JobID, Worktree: worktree, Branch: restprovider.JobBranch(d.JobID), Commit: d.Commit, Repository: d.Policy.Repository, BaseBranch: d.Policy.BaseBranch})
	var out restprovider.Outcome
	var err error
	if d.Check {
		reader, ok := p.(restprovider.Reconciler)
		if !ok {
			return nil, false
		}
		out, err = reader.Reconcile(ctx, request)
		if err != nil {
			return nil, errors.Is(err, restprovider.ErrPublicationAbsent)
		}
	} else {
		out, err = p.Publish(ctx, request)
		if err != nil {
			return nil, errors.Is(err, restprovider.ErrPushRefused)
		}
	}
	return &restjobs.ProviderOutcome{Provider: out.Provider, Repository: out.Repository, Branch: out.Branch, Commit: out.Commit, Number: out.Number, URL: out.URL, State: out.State}, false
}
