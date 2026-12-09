package runtime

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// githubProjectGitBase and githubProjectAPIBase are the GitHub origins for
// connected projects. Production never changes them; tests point them at a
// local bare repository and an httptest server.
var (
	githubProjectGitBase = restprovider.GitHubWebOrigin
	githubProjectAPIBase = restprovider.GitHubAPIOrigin
)

var remoteProjectAliasPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}$`)
var remoteProjectBranchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)

var remoteProjectLocks = struct {
	mu      sync.Mutex
	byAlias map[string]*sync.Mutex
}{byAlias: map[string]*sync.Mutex{}}

// servesGitHubProjects reports whether this Worker can clone connected projects
// and publish their changes: it needs a native coding agent, which is the only
// kind that publishes. Project commits use the connected person's identity from
// the claim, so the Worker needs no commit identity of its own.
func servesGitHubProjects(config restserver.RemoteWorkerConfig) bool {
	for _, profile := range config.HarnessProfiles {
		if isNativeAdapter(profile.Adapter) {
			return true
		}
	}
	return false
}

// remoteWorkerGitHubProject is a connected project the Controller assigned with
// a claim. Token is held in memory for one attempt and is never logged or
// written to disk.
type remoteWorkerGitHubProject struct {
	Alias      string `json:"alias"`
	Repository string `json:"repository"`
	BaseBranch string `json:"base_branch"`
	Token      string `json:"token"`
	// CommitName and CommitEmail are the connected person's commit identity,
	// used for this project's commits instead of the Worker's own identity.
	CommitName  string `json:"commit_name"`
	CommitEmail string `json:"commit_email"`
}

func validRemoteWorkerGitHubProject(project remoteWorkerGitHubProject) bool {
	return remoteProjectAliasPattern.MatchString(project.Alias) && restprovider.ValidRepository(project.Repository) && validRemoteProjectBranch(project.BaseBranch) && project.Token != "" && validRemoteProjectIdentity(project.CommitName, project.CommitEmail)
}

// validRemoteProjectIdentity checks the commit identity the Controller sent for
// a project. Values are written to commit author lines, so they must be plain.
func validRemoteProjectIdentity(name, email string) bool {
	return strings.TrimSpace(name) != "" && len(name) <= 100 && !strings.ContainsAny(name, "<>\x00\r\n") && email != "" && len(email) <= 254 && !strings.ContainsAny(email, "<> \x00\r\n")
}

func validRemoteProjectBranch(branch string) bool {
	return remoteProjectBranchPattern.MatchString(branch) && !strings.Contains(branch, "..") && !strings.Contains(branch, "//") && !strings.HasSuffix(branch, "/")
}

// remoteProjectsRoot is the Worker-owned directory that holds one clone per
// project alias, under the Worker's state directory.
func remoteProjectsRoot() (string, error) {
	base, err := serverResultsBase()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "projects"), nil
}

// prepareRemoteProject makes <projects root>/<alias> a clean checkout of the
// project's base branch and returns its path. The first use clones; later uses
// fetch and reset the base branch. A clone that cannot be updated is removed and
// cloned again. Calls for one alias are serialized.
func prepareRemoteProject(ctx context.Context, project remoteWorkerGitHubProject) (string, error) {
	if !validRemoteWorkerGitHubProject(project) {
		return "", errors.New("project claim is invalid")
	}
	root, err := remoteProjectsRoot()
	if err != nil {
		return "", errors.New("project directory is unavailable")
	}
	path := filepath.Join(root, project.Alias)
	if rel, err := filepath.Rel(root, path); err != nil || rel != project.Alias {
		return "", errors.New("project directory escapes the projects root")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", errors.New("project directory is unavailable")
	}
	unlock := lockRemoteProject(project.Alias)
	defer unlock()
	origin := githubProjectGitBase + "/" + project.Repository + ".git"
	if info, err := os.Lstat(path); err == nil && info.IsDir() {
		if updateRemoteProject(ctx, project, path, origin) == nil {
			return path, nil
		}
		log.Printf("project %s checkout could not be updated; cloning it again", project.Alias)
	}
	if err := os.RemoveAll(path); err != nil {
		return "", errors.New("broken project directory could not be removed")
	}
	if err := cloneRemoteProject(ctx, project, root, path, origin); err != nil {
		return "", err
	}
	return path, nil
}

func lockRemoteProject(alias string) func() {
	remoteProjectLocks.mu.Lock()
	lock, ok := remoteProjectLocks.byAlias[alias]
	if !ok {
		lock = &sync.Mutex{}
		remoteProjectLocks.byAlias[alias] = lock
	}
	remoteProjectLocks.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

func updateRemoteProject(ctx context.Context, project remoteWorkerGitHubProject, path, origin string) error {
	if err := restprovider.VerifyCloneOrigin(ctx, path, origin); err != nil {
		return err
	}
	if err := restprovider.GitRunWithToken(ctx, project.Token, path, "fetch", "--no-tags", "origin", project.BaseBranch); err != nil {
		return err
	}
	if err := restprovider.GitRunWithToken(ctx, "", path, "checkout", "--force", "-B", project.BaseBranch, "origin/"+project.BaseBranch); err != nil {
		return err
	}
	return restprovider.GitRunWithToken(ctx, "", path, "clean", "-ffdx")
}

// cloneRemoteProject clones into a temporary directory in the projects root and
// renames it into place, so an interrupted clone never leaves a half-made alias
// directory behind.
func cloneRemoteProject(ctx context.Context, project remoteWorkerGitHubProject, root, path, origin string) error {
	temp, err := os.MkdirTemp(root, ".clone-"+project.Alias+"-")
	if err != nil {
		return errors.New("project clone could not start")
	}
	defer os.RemoveAll(temp)
	if err := restprovider.GitRunWithToken(ctx, project.Token, root, "clone", "--single-branch", "--branch", project.BaseBranch, origin, temp); err != nil {
		return errors.New("project clone failed")
	}
	if err := os.Rename(temp, path); err != nil {
		return errors.New("project clone could not be placed")
	}
	return nil
}

// projectPublisher publishes a project job's branch and pull request with the
// claim's token. Pushes use the clone's own origin, so no GitHub URL or token is
// stored in the checkout.
func projectPublisher(project remoteWorkerGitHubProject) *restprovider.GitHubPublisher {
	origin := githubProjectGitBase + "/" + project.Repository + ".git"
	push := func(ctx context.Context, token, repository, worktree, branch string) error {
		return restprovider.GitPushBranchToClone(ctx, token, origin, repository, worktree, branch)
	}
	return restprovider.NewGitHubPublisherWithTokenPushAt(githubProjectAPIBase, project.Token, &http.Client{Timeout: 20 * time.Second}, push)
}
