package restprovider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowPushRefused(t *testing.T) {
	ref := "abc:refs/heads/factory/job/test"
	output := "To https://github.com/a/b.git\n!\t" + ref + "\t[remote rejected] (refusing to allow a GitHub App to create or update workflow `.github/workflows/build.yml` without `workflows` permission)\nDone\n"
	if pushRefusal(1, output, "", "https://github.com/a/b.git", ref) != ErrWorkflowPermission {
		t.Fatal("workflow rejection treated as possible write")
	}
	for _, other := range []string{output + "extra\n", strings.Replace(output, ref, "wrong", 1), strings.Replace(output, "[remote rejected]", "[remote failure]", 1)} {
		if pushRefusal(1, other, output, "https://github.com/a/b.git", ref) != nil {
			t.Fatal("ambiguous response treated as proof of refusal")
		}
	}
}

func TestPublishPushRefusal(t *testing.T) {
	for _, name := range []string{"local", "workflow", "hook", "missing", "non-fast-forward", "locked", "killed", "unknown"} {
		t.Run(name, func(t *testing.T) {
			worktree, commit := gitLabPushWorktree(t)
			bare := t.TempDir()
			runGit(t, bare, "init", "--bare", "-q")
			want := ErrPushRefused
			switch name {
			case "local":
				commit = strings.Repeat("a", 40)
				want = ErrNotSent
			case "workflow":
				want = ErrWorkflowPermission
				recordGitArgv(t, `case " $* " in *' push --porcelain '*) for ref do :; done; printf 'To github\n!\t%s\t[remote rejected] (refusing to allow a GitHub App to create or update workflow \140.github/workflows/sensitive-message.yml\140 without \140workflows\140 permission)\nDone\n' "$ref"; exit 1 ;; esac`)
			case "hook":
				if err := os.WriteFile(filepath.Join(bare, "hooks", "pre-receive"), []byte("#!/bin/sh\necho sensitive-message >&2\nexit 1\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			case "missing":
				bare = filepath.Join(bare, "missing")
			case "non-fast-forward":
				runGit(t, worktree, "-c", "user.name=Factory", "-c", "user.email=factory@localhost", "commit", "--allow-empty", "-qm", "later")
				runGit(t, worktree, "push", "-q", bare, "HEAD:refs/heads/"+JobBranch(testJobID))
			case "locked":
				lock := filepath.Join(bare, "refs", "heads", JobBranch(testJobID)+".lock")
				if err := os.MkdirAll(filepath.Dir(lock), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(lock, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				want = ErrUncertain
			case "killed":
				// The wrapper execs Git, so the hook kills the actual push process.
				recordGitArgv(t, `export FACTORY_TEST_PUSH_PID=$$`)
				if err := os.WriteFile(filepath.Join(bare, "hooks", "pre-receive"), []byte("#!/bin/sh\nkill -KILL \"$FACTORY_TEST_PUSH_PID\"\nexit 1\n"), 0o700); err != nil {
					t.Fatal(err)
				}
				want = ErrUncertain
			case "unknown":
				recordGitArgv(t, `case " $* " in *' push --porcelain '*) echo 'remote: permission denied sensitive-message' >&2; exit 128 ;; esac`)
				want = ErrUncertain
			}
			p := newGitHubPublisher("secret", http.DefaultClient, "http://localhost", func(ctx context.Context, repo, dir, branch string) error {
				return GitPushBranchToClone(ctx, "secret", bare, repo, dir, branch, commit)
			})
			r := gitLabTestRequest()
			r.Repository, r.Worktree, r.Commit = "acme/widget", worktree, commit
			_, err := p.Publish(t.Context(), r)
			if !errors.Is(err, want) || strings.Contains(err.Error(), bare) || strings.Contains(err.Error(), "sensitive-message") {
				t.Errorf("wanted a redacted %v", want)
			}
		})
	}
}

func TestPushHTTPRefusal(t *testing.T) {
	for _, code := range []int{403, 404, 500} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "private", code)
		}))
		defer server.Close()
		dir, commit := gitLabPushWorktree(t)
		err := GitPushBranchToClone(t.Context(), "", server.URL+"/repo.git", "acme/widget", dir, JobBranch(testJobID), commit)
		if err == nil || errors.Is(err, ErrPushRefused) != (code != 500) {
			t.Errorf("unexpected result for HTTP %d", code)
		}
	}
}

func TestGitLabPublishLoginRefused(t *testing.T) {
	git := newFakeGitLabGit(t)
	r := gitLabTestRequest()
	r.Worktree, r.Commit = gitLabPushWorktree(t)
	p := newGitLabPublisher(git.server.URL, "wrong", git.server.Client(), func(ctx context.Context, token, repo, dir, branch, commit string) (string, error) {
		return pushGitLabBranch(ctx, git.remote(git.caFile), token, repo, dir, branch, commit)
	})
	if _, err := p.Publish(t.Context(), r); err != ErrPushRefused {
		t.Fatal("expected a fixed refusal error")
	}
}

func TestPublishLostAPIResponseAfterPush(t *testing.T) {
	for _, name := range []string{"github", "gitlab"} {
		for _, rMethod := range []string{http.MethodGet, http.MethodPost} {
			t.Run(name+"/"+rMethod, func(t *testing.T) {
				serve := httptest.NewTLSServer
				if name == "github" {
					serve = httptest.NewServer
				}
				lost := make(chan string, 1)
				server := serve(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if req.Method == http.MethodGet && rMethod == http.MethodPost {
						_, _ = w.Write([]byte("[]"))
						return
					}
					select {
					case lost <- req.Method:
					default:
						t.Error("provider request repeated")
					}
					panic(http.ErrAbortHandler)
				}))
				defer server.Close()
				bare := t.TempDir()
				runGit(t, bare, "init", "--bare", "-q")
				r := gitLabTestRequest()
				r.Repository = "acme/widget"
				r.Worktree, r.Commit = gitLabPushWorktree(t)
				push := func(ctx context.Context, token, repo, dir, branch, commit string) error {
					return GitPushBranchToClone(ctx, token, bare, repo, dir, branch, commit)
				}
				var p Publisher = newGitLabPublisher(server.URL, "secret", server.Client(), func(ctx context.Context, token, repo, dir, branch, commit string) (string, error) {
					return "", push(ctx, token, repo, dir, branch, commit)
				})
				if name == "github" {
					p = NewGitHubPublisherWithTokenPushAt(server.URL, "secret", server.Client(), push)
				}
				if _, err := p.Publish(t.Context(), r); !errors.Is(err, ErrUncertain) || remoteBranch(t, bare) != r.Commit {
					t.Fatalf("lost response after push: %v", err)
				}
				if len(lost) != 1 || <-lost != rMethod {
					t.Fatal("did not reach the expected provider call")
				}
			})
		}
	}
}
