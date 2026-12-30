package restprovider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	restworkspace "github.com/leehosanganson/factory/internal/workspace"
)

func TestPublicationRemoteRejectsURLRewrites(t *testing.T) {
	for _, kind := range []string{"insteadOf", "pushInsteadOf"} {
		for _, scope := range []string{"local", "worktree", "included"} {
			for _, origin := range []bool{false, true} {
				name := kind + "/" + scope + "/absent"
				if origin {
					name = kind + "/" + scope + "/present"
				}
				t.Run(name, func(t *testing.T) {
					root := t.TempDir()
					runGit(t, root, "init", "-q")
					if origin {
						runGit(t, root, "remote", "add", "origin", GitHubWebOrigin+"/acme/widget.git")
					}
					key := "url.https://foreign.invalid/." + kind
					switch scope {
					case "local":
						runGit(t, root, "config", key, GitHubWebOrigin+"/")
					case "worktree":
						runGit(t, root, "config", "extensions.worktreeConfig", "true")
						runGit(t, root, "config", "--worktree", key, GitHubWebOrigin+"/")
					case "included":
						included := filepath.Join(t.TempDir(), "config")
						runGit(t, root, "config", "--file", included, key, GitHubWebOrigin+"/")
						runGit(t, root, "config", "include.path", included)
					}
					if _, err := publicationRemote(context.Background(), "acme/widget", root); err == nil {
						t.Fatal("URL rewrite accepted")
					}
				})
			}
		}
	}
}

func TestPublicationRemoteForIsolatedWorkspace(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q")
	if _, err := publicationRemote(context.Background(), "acme/widget", t.TempDir()); err == nil {
		t.Fatal("non-repository accepted")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := publicationRemote(canceled, "acme/widget", root); err == nil {
		t.Fatal("canceled lookup accepted")
	}
	remote, err := publicationRemote(context.Background(), "acme/widget", root)
	if err != nil || remote != GitHubWebOrigin+"/acme/widget.git" {
		t.Fatalf("isolated remote=%q %v", remote, err)
	}
	runGit(t, root, "remote", "add", "origin", GitHubWebOrigin+"/other/repo.git")
	if _, err := publicationRemote(context.Background(), "acme/widget", root); err == nil {
		t.Fatal("foreign origin accepted")
	}
	runGit(t, root, "remote", "set-url", "origin", GitHubWebOrigin+"/acme/widget.git")
	if _, err := publicationRemote(context.Background(), "acme/widget", root); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "remote", "set-url", "--add", "--push", "origin", GitHubWebOrigin+"/acme/widget.git")
	runGit(t, root, "remote", "set-url", "--add", "--push", "origin", GitHubWebOrigin+"/acme/widget.git")
	if _, err := publicationRemote(context.Background(), "acme/widget", root); err == nil {
		t.Fatal("duplicate push URLs accepted")
	}
}

func TestGitPushBranchRejectsForeignAndMultiplePushRemotes(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q")
	if err := os.WriteFile(filepath.Join(root, "seed"), []byte("seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", "seed")
	runGit(t, root, "-c", "user.name=Factory", "-c", "user.email=factory@localhost", "commit", "-m", "seed")
	runGit(t, root, "remote", "add", "origin", GitHubWebOrigin+"/other/repo.git")
	worktree := filepath.Join(t.TempDir(), "worktree")
	runGit(t, root, "worktree", "add", "--detach", "-q", worktree, "HEAD")
	commit := strings.TrimSpace(string(gitOutputForTest(t, worktree, "rev-parse", "HEAD")))
	localGitHubPush(t, "")
	if err := pushGitHubForTest(worktree, commit); err == nil {
		t.Fatal("foreign remote was accepted")
	}
	runGit(t, root, "remote", "set-url", "--add", "--push", "origin", GitHubWebOrigin+"/acme/widget.git")
	runGit(t, root, "remote", "set-url", "--add", "--push", "origin", GitHubWebOrigin+"/other/repo.git")
	if err := pushGitHubForTest(worktree, commit); err == nil {
		t.Fatal("multiple push remotes were accepted")
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}

func TestMatchesGitHubRepositoryRejectsCredentialsAndEscapes(t *testing.T) {
	for _, raw := range []string{"https://token@github.com/acme/widget.git", GitHubWebOrigin + "/acme%2Fwidget.git", GitHubWebOrigin + "/acme/widget.git?token=x", GitHubWebOrigin + "/acme/widget.git/extra"} {
		if MatchesGitHubRepository(raw, "acme/widget") {
			t.Errorf("unsafe URL accepted: %q", raw)
		}
	}
}

func TestProviderGitEnvironmentExcludesCredentials(t *testing.T) {
	env := gitProviderEnvironment([]string{"PATH=/bin", "HOME=/tmp", "GITHUB_TOKEN=secret", "GH_TOKEN=secret", "HTTPS_PROXY=http://proxy", "SSH_AUTH_SOCK=/tmp/agent.sock"})
	for _, value := range env {
		if value == "GITHUB_TOKEN=secret" || value == "GH_TOKEN=secret" || value == "HTTPS_PROXY=http://proxy" {
			t.Errorf("unsafe env retained: %q", value)
		}
	}
	foundSocket := false
	for _, value := range env {
		if value == "SSH_AUTH_SOCK=/tmp/agent.sock" {
			foundSocket = true
		}
	}
	if !foundSocket {
		t.Fatal("SSH agent socket was not preserved")
	}
}

func pushGitHubForTest(worktree, commit string) error {
	return GitPushBranchWithToken(context.Background(), "sensitive-token", "acme/widget", worktree, JobBranch(testJobID), commit)
}

// Route only the canonical GitHub URL to a local repository, never the network.
func localGitHubPush(t *testing.T, beforePush string) (bare, log string) {
	t.Helper()
	bare = t.TempDir()
	runGit(t, bare, "init", "--bare", "-q")
	log = recordGitArgv(t, `export GIT_ALLOW_PROTOCOL=file
case " $* " in
  *' push --porcelain '*)
    test "$FACTORY_GITHUB_TOKEN" = sensitive-token || exit 1
    export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0='url.`+bare+`.insteadOf' GIT_CONFIG_VALUE_0='`+GitHubWebOrigin+`/acme/widget.git'
    bare='`+bare+`'
    `+beforePush+` ;;
  *) test -z "$FACTORY_GITHUB_TOKEN" || exit 1 ;;
esac`)
	return bare, log
}

func TestGitHubPushRecordedCommit(t *testing.T) {
	worktree, commit := gitLabPushWorktree(t)
	runGit(t, worktree, "-c", "user.name=Factory", "-c", "user.email=factory@localhost", "commit", "--allow-empty", "-qm", "later HEAD")
	bare, log := localGitHubPush(t, "")
	if err := pushGitHubForTest(worktree, commit); err != nil {
		t.Fatal(err)
	}
	if got := remoteBranch(t, bare); got != commit {
		t.Fatalf("remote branch = %q, want recorded commit %q", got, commit)
	}
	argv, err := os.ReadFile(log)
	if err != nil || strings.Contains(string(argv), "sensitive-token") || !strings.Contains(string(argv), "credential.helper=") {
		t.Fatal("expected credential helper and token-free git arguments")
	}
}

// A commit-graph file from the agent can add a parent that the commit does not have.
func TestGitHubPushIgnoresCommitGraph(t *testing.T) {
	worktree, base := gitLabPushWorktree(t)
	commit := func(args ...string) string {
		t.Helper()
		args = append([]string{"-c", "user.name=Factory", "-c", "user.email=factory@localhost", "commit-tree", base + "^{tree}"}, args...)
		return strings.TrimSpace(string(gitOutputForTest(t, worktree, args...)))
	}
	hidden := commit("-p", base, "-m", "not for the remote")
	sent := commit("-p", base, "-m", "work")
	merge := commit("-p", base, "-p", hidden, "-m", "merge")
	runGit(t, worktree, "update-ref", "refs/heads/work", sent)
	object := func(id string) string { return filepath.Join(worktree, ".git", "objects", id[:2], id[2:]) }
	if err := os.Rename(object(sent), object(sent)+"-real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(object(merge), object(sent)); err != nil {
		t.Fatal(err)
	}
	runGit(t, worktree, "commit-graph", "write", "--reachable")
	if err := os.Rename(object(sent)+"-real", object(sent)); err != nil {
		t.Fatal(err)
	}
	bare, _ := localGitHubPush(t, "")
	if err := pushGitHubForTest(worktree, sent); err != nil {
		t.Fatal(err)
	}
	if remoteBranch(t, bare) != sent || exec.Command("git", "-C", bare, "cat-file", "-e", hidden).Run() == nil {
		t.Fatal("sent a commit that the pushed commit does not name")
	}
}

func TestGitHubPushFromShallowWorkspaceAfterMainMoved(t *testing.T) {
	t.Run("filtered", testFilteredWorkspacePush)
	t.Run("shallow", testShallowWorkspacePush)
}

func testFilteredWorkspacePush(t *testing.T) {
	source, _ := gitLabPushWorktree(t)
	runGit(t, source, "branch", "-M", "main")
	old := strings.TrimSpace(string(gitOutputForTest(t, source, "rev-parse", "HEAD:file")))
	replace := func(dir, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "file"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, dir, "-c", "user.name=Factory", "-c", "user.email=factory@localhost", "commit", "-qam", text)
	}
	replace(source, "base")
	source, err := filepath.EvalSymlinks(source)
	if err != nil {
		t.Fatal(err)
	}
	results, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(results, 0o700); err != nil {
		t.Fatal(err)
	}
	manager, err := restworkspace.New(restworkspace.Config{RepositoryRoot: source, ResultsRoot: results})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := manager.Create(testJobID)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.PrepareHistory(t.Context(), source, "", "main"); err != nil {
		t.Fatal(err)
	}
	worktree := ws.WorktreePath
	objects := gitOutputForTest(t, worktree, "rev-list", "--objects", "--missing=print", "origin/main")
	if !strings.Contains(string(objects), "?"+old) {
		t.Fatal("expected history without the original file contents")
	}
	replace(worktree, "ticket")
	commit := strings.TrimSpace(string(gitOutputForTest(t, worktree, "rev-parse", "HEAD")))
	replace(source, "upstream")
	seen := filepath.Join(t.TempDir(), "seen")
	bare, _ := localGitHubPush(t, `test ! -e "$2/shallow" || cp "$2/shallow" '`+seen+`'`)
	runGit(t, source, "push", "-q", bare, "HEAD:refs/heads/main")
	if err := pushGitHubForTest(worktree, commit); err != nil {
		t.Fatal(err)
	}
	if got := remoteBranch(t, bare); got != commit {
		t.Fatalf("remote branch = %q, want %q", got, commit)
	}
	runGit(t, bare, "fsck", "--connectivity-only")
	if got, err := os.ReadFile(seen); err != nil || string(got) != ws.SourceRevision.Commit+"\n" {
		t.Fatalf("push boundary = %q (%v), want original checkout %s", got, err, ws.SourceRevision.Commit)
	}
}

func testShallowWorkspacePush(t *testing.T) {
	source, _ := gitLabPushWorktree(t)
	author := []string{"-c", "user.name=Factory", "-c", "user.email=factory@localhost", "commit", "--allow-empty", "-qm"}
	runGit(t, source, append(author, "base")...)
	worktree := filepath.Join(t.TempDir(), "workspace")
	runGit(t, source, "clone", "-q", "--depth=1", "file://"+source, worktree)
	runGit(t, worktree, "remote", "remove", "origin")
	runGit(t, worktree, append(author, "work")...)
	commit := strings.TrimSpace(string(gitOutputForTest(t, worktree, "rev-parse", "HEAD")))
	// The agent can add a commit that is not in the history it sends.
	hidden := strings.TrimSpace(string(gitOutputForTest(t, worktree, append(author[:4:4], "commit-tree", commit+"^{tree}", "-m", "hidden")...)))
	shallow := filepath.Join(worktree, ".git", "shallow")
	base, err := os.ReadFile(shallow)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shallow, []byte(string(base)+hidden+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, source, append(author, "someone else's work")...)
	seen := filepath.Join(t.TempDir(), "seen")
	bare, _ := localGitHubPush(t, `test ! -e "$2/shallow" || cp "$2/shallow" '`+seen+`'`)
	runGit(t, source, "push", "-q", bare, "HEAD:refs/heads/main")
	if err := pushGitHubForTest(worktree, commit); err != nil {
		t.Fatal(err)
	}
	if got := remoteBranch(t, bare); got != commit {
		t.Fatalf("remote branch = %q, want %q", got, commit)
	}
	runGit(t, bare, "fsck", "--connectivity-only")
	if got, err := os.ReadFile(seen); err != nil || string(got) != string(base) {
		t.Fatalf("boundary told to the remote = %q (%v), want only the base %q", got, err, base)
	}
}

// A boundary inside the new work would hide a commit that the remote needs.
func TestGitHubPushDoesNotPublishWorkWithAHiddenParent(t *testing.T) {
	worktree, base := gitLabPushWorktree(t)
	author := []string{"-c", "user.name=Factory", "-c", "user.email=factory@localhost", "commit", "--allow-empty", "-qm"}
	runGit(t, worktree, append(author, "first")...)
	first := strings.TrimSpace(string(gitOutputForTest(t, worktree, "rev-parse", "HEAD")))
	runGit(t, worktree, append(author, "second")...)
	second := strings.TrimSpace(string(gitOutputForTest(t, worktree, "rev-parse", "HEAD")))
	bare, _ := localGitHubPush(t, "")
	runGit(t, worktree, "push", "-q", bare, base+":refs/heads/main")
	if err := os.WriteFile(filepath.Join(worktree, ".git", "shallow"), []byte(first+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pushGitHubForTest(worktree, second); err == nil {
		t.Fatal("reported incomplete work as sent")
	}
	if exec.Command("git", "-C", bare, "rev-parse", "--verify", "refs/heads/"+JobBranch(testJobID)).Run() == nil {
		t.Fatal("the remote has a branch with a missing parent")
	}
}

func TestGitHubPushRejectsUnsafeShallowBoundary(t *testing.T) {
	worktree, commit := gitLabPushWorktree(t)
	shallow := filepath.Join(worktree, ".git", "shallow")
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte(commit+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, plant := range map[string]func() error{
		"link":     func() error { return os.Symlink(secret, shallow) },
		"no ID":    func() error { return os.WriteFile(shallow, []byte("not a commit\n"), 0o600) },
		"too long": func() error { return os.WriteFile(shallow, []byte(strings.Repeat(commit+"\n", 2000)), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			if err := plant(); err != nil {
				t.Fatal(err)
			}
			defer os.Remove(shallow)
			bare, log := localGitHubPush(t, "")
			if err := pushGitHubForTest(worktree, commit); err == nil {
				t.Fatal("accepted an unsafe shallow file")
			}
			if argv, err := os.ReadFile(log); err != nil || strings.Contains(string(argv), " push --porcelain ") {
				t.Fatal("expected rejection before push")
			}
			if exec.Command("git", "-C", bare, "cat-file", "-e", commit).Run() == nil {
				t.Fatal("the remote received the commit")
			}
		})
	}
}

// New Git versions refuse a boundary that names no commit. Older ones ignore it,
// and then Factory leaves it out. The remote must never hear about it.
func TestGitHubPushNeverSendsAMadeUpBoundary(t *testing.T) {
	worktree, commit := gitLabPushWorktree(t)
	if err := os.WriteFile(filepath.Join(worktree, ".git", "shallow"), []byte(strings.Repeat("ab", 20)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	seen := filepath.Join(t.TempDir(), "seen")
	bare, _ := localGitHubPush(t, `test ! -e "$2/shallow" || cp "$2/shallow" '`+seen+`'`)
	err := pushGitHubForTest(worktree, commit)
	if _, told := os.Stat(seen); !errors.Is(told, os.ErrNotExist) {
		t.Fatal("the remote was told about a made-up commit")
	}
	if err != nil {
		if exec.Command("git", "-C", bare, "cat-file", "-e", commit).Run() == nil {
			t.Fatal("the remote received the commit of a refused push")
		}
		return
	}
	if got := remoteBranch(t, bare); got != commit {
		t.Fatalf("remote branch = %q, want %q", got, commit)
	}
	runGit(t, bare, "fsck", "--connectivity-only")
}

func TestGitHubPushRejectsAnnotatedTag(t *testing.T) {
	worktree, _ := gitLabPushWorktree(t)
	runGit(t, worktree, "-c", "user.name=Factory", "-c", "user.email=factory@localhost", "tag", "-a", "release", "-m", "release")
	tag := strings.TrimSpace(string(gitOutputForTest(t, worktree, "rev-parse", "refs/tags/release")))
	_, log := localGitHubPush(t, "")
	if err := pushGitHubForTest(worktree, tag); err == nil {
		t.Fatal("accepted annotated tag")
	}
	if argv, err := os.ReadFile(log); err != nil || strings.Contains(string(argv), " push --porcelain ") {
		t.Fatal("expected rejection before push")
	}
}

func TestGitHubPushIgnoresWorktreeSettings(t *testing.T) {
	root, commit := gitLabPushWorktree(t)
	worktree := filepath.Join(t.TempDir(), "linked")
	runGit(t, root, "worktree", "add", "--detach", worktree, commit)
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	script := filepath.Join(dir, "pre-push")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	included := filepath.Join(dir, "included")
	runGit(t, dir, "config", "--file", included, "protocol.file.allow", "never")
	runGit(t, worktree, "config", "include.path", included)
	runGit(t, worktree, "config", "http.sslVerify", "false")
	runGit(t, worktree, "config", "push.gpgSign", "true")
	runGit(t, worktree, "config", "gpg.program", script)
	runGit(t, worktree, "config", "core.hooksPath", dir)
	runGit(t, worktree, "config", "extensions.worktreeConfig", "true")
	runGit(t, worktree, "config", "--worktree", "core.fsmonitor", script)
	bare, log := localGitHubPush(t, "")
	if err := pushGitHubForTest(worktree, commit); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) || remoteBranch(t, bare) != commit {
		t.Fatal("worktree program ran or commit was not pushed")
	}
	argv, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(argv), "http.sslVerify=true") || !strings.Contains(string(argv), "http.followRedirects=false") {
		t.Fatal("push must verify TLS and refuse redirects")
	}
}

func TestGitHubPushIgnoresHostileHome(t *testing.T) {
	worktree, commit := gitLabPushWorktree(t)
	runGit(t, worktree, "remote", "add", "origin", "git@"+githubWebHost+":acme/widget.git")
	home := t.TempDir()
	runGit(t, home, "config", "--file", filepath.Join(home, ".gitconfig"), "push.gpgSign", "true")
	bare, _ := localGitHubPush(t, `test -d "$HOME" && test "$(dirname "$HOME")" = "$2" || exit 1
    case "$XDG_CONFIG_HOME" in "$HOME"/*) ;; *) exit 1 ;; esac
    case " $* " in *' -c core.attributesFile=/dev/null '*) ;; *) exit 1 ;; esac`)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	if err := pushGitHubForTest(worktree, commit); err != nil || remoteBranch(t, bare) != commit {
		t.Fatalf("push with SSH origin and hostile HOME failed: %v", err)
	}
}

func TestTokenCredentialPushDoesNotReturnTokenInError(t *testing.T) {
	root, commit := gitLabPushWorktree(t)
	localGitHubPush(t, `echo "$FACTORY_GITHUB_TOKEN" >&2; exit 1`)
	if err := pushGitHubForTest(root, commit); err == nil || strings.Contains(err.Error(), "sensitive-token") {
		t.Fatalf("unexpected push error: %v", err)
	}
}

func TestGitDeleteBranchWithTokenUsesLeaseCAS(t *testing.T) {
	for _, race := range []bool{false, true} {
		t.Run(map[bool]string{false: "expected SHA deletes branch", true: "replacement survives stale lease"}[race], func(t *testing.T) {
			repository, worktree, bare, expectedSHA, replacementSHA := setupDeleteBranchRemote(t, race)
			runGit(t, worktree, "config", "push.gpgSign", "true")
			runGit(t, worktree, "config", "core.sshCommand", "false")
			if err := GitDeleteBranchWithToken(context.Background(), "sensitive-token", repository, worktree, "factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb", expectedSHA); (err != nil) != race {
				t.Fatalf("delete error=%v, race=%t", err, race)
			}
			ref, err := exec.Command(testGitExecutable, "--git-dir", bare, "rev-parse", "--verify", "refs/heads/factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb").CombinedOutput()
			if race {
				if err != nil || strings.TrimSpace(string(ref)) != replacementSHA {
					t.Fatalf("replacement ref=%q err=%v, want %s", ref, err, replacementSHA)
				}
			} else if err == nil {
				t.Fatalf("branch still exists at %s", strings.TrimSpace(string(ref)))
			}
		})
	}
}

func TestGitDeleteBranchRejectsInvalidIdentity(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q")
	runGit(t, root, "remote", "add", "origin", GitHubWebOrigin+"/acme/widget.git")
	_, log := localGitHubPush(t, "exit 1")
	for _, tc := range []struct{ repository, branch, sha string }{
		{"other/repo", "factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb", strings.Repeat("a", 40)},
		{"acme/widget", "main", strings.Repeat("a", 40)},
		{"acme/widget", "factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb", "not-a-sha"},
		{"acme/widget", "factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb", "abcdef0"},
	} {
		if err := GitDeleteBranchWithToken(context.Background(), "sensitive-token", tc.repository, root, tc.branch, tc.sha); err == nil {
			t.Errorf("accepted repository=%q branch=%q sha=%q", tc.repository, tc.branch, tc.sha)
		}
	}
	if argv, err := os.ReadFile(log); err != nil || strings.Contains(string(argv), " push --porcelain ") {
		t.Fatal("expected rejection before push")
	}
}

func TestGitDeleteBranchErrorDoesNotLeakToken(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q")
	localGitHubPush(t, `echo "$FACTORY_GITHUB_TOKEN" >&2; exit 1`)
	err := GitDeleteBranchWithToken(context.Background(), "sensitive-token", "acme/widget", root, "factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb", strings.Repeat("a", 40))
	if err == nil || strings.Contains(err.Error(), "sensitive-token") {
		t.Fatalf("unsafe delete error: %v", err)
	}
}

func TestGitDeleteBranchRejectsForeignAndMultipleRemotes(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q")
	runGit(t, root, "remote", "add", "origin", GitHubWebOrigin+"/other/repo.git")
	branch, sha := "factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb", strings.Repeat("a", 40)
	if err := GitDeleteBranchWithToken(context.Background(), "token", "acme/widget", root, branch, sha); err == nil {
		t.Fatal("foreign remote was accepted for branch deletion")
	}
	runGit(t, root, "remote", "set-url", "origin", GitHubWebOrigin+"/acme/widget.git")
	runGit(t, root, "remote", "set-url", "--add", "--push", "origin", GitHubWebOrigin+"/other/repo.git")
	if err := GitDeleteBranchWithToken(context.Background(), "token", "acme/widget", root, branch, sha); err == nil {
		t.Fatal("multiple push remotes were accepted for branch deletion")
	}
}

var testGitExecutable, _ = exec.LookPath("git")

func setupDeleteBranchRemote(t *testing.T, race bool) (repository, worktree, bare, expectedSHA, replacementSHA string) {
	t.Helper()
	root := t.TempDir()
	seed := filepath.Join(root, "seed")
	runGit(t, root, "init", "-q", seed)
	runGit(t, seed, "config", "user.name", "Factory")
	runGit(t, seed, "config", "user.email", "factory@localhost")
	if err := os.WriteFile(filepath.Join(seed, "file"), []byte("expected"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, seed, "add", "file")
	runGit(t, seed, "commit", "-qm", "expected")
	expectedSHA = strings.TrimSpace(string(gitOutputForTest(t, seed, "rev-parse", "HEAD")))
	if err := os.WriteFile(filepath.Join(seed, "file"), []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, seed, "commit", "-qam", "replacement")
	replacementSHA = strings.TrimSpace(string(gitOutputForTest(t, seed, "rev-parse", "HEAD")))
	branch := "factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb"
	worktree = filepath.Join(root, "worktree")
	runGit(t, seed, "worktree", "add", "--detach", "-q", worktree, expectedSHA)
	runGit(t, worktree, "remote", "add", "origin", "git@"+githubWebHost+":acme/widget.git")
	beforePush := `test -d "$2/objects" && test ! -e "$2/objects/info/alternates" && test "$HOME" = "$2/home" || exit 1`
	if race {
		beforePush += "\n    " + testGitExecutable + ` --git-dir="$bare" update-ref refs/heads/` + branch + " " + replacementSHA + " || exit 1"
	}
	bare, _ = localGitHubPush(t, beforePush)
	runGit(t, seed, "push", bare, expectedSHA+":refs/heads/seed", replacementSHA+":refs/heads/replacement")
	runGit(t, bare, "update-ref", "refs/heads/"+branch, expectedSHA)
	return "acme/widget", worktree, bare, expectedSHA, replacementSHA
}

func gitOutputForTest(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	output, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return output
}
