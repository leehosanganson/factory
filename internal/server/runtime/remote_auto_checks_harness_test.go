package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const skippedUnchanged = "No project files changed. Checks skipped."

func TestForceAddedIgnoredFileRunsChecksBeforePublication(t *testing.T) {
	checkPublishedPage(t, "*.html\n", `git add -f index.html`)
}

func TestCaseInsensitiveIgnoreExceptionRunsChecksBeforePublication(t *testing.T) {
	checkPublishedPage(t, "*.html\n!INDEX.HTML\n", `git config core.ignoreCase true`)
}

func checkPublishedPage(t *testing.T, ignore, command string) {
	t.Helper()
	thread := newAskThread(t)
	mustWrite(t, filepath.Join(thread.root, ".gitignore"), ignore, 0o600)
	testGit(t, thread.root, "add", ".gitignore")
	testGit(t, thread.root, "commit", "-m", "ignore generated pages")
	finish := thread.run(scriptAgent{script: `echo '<a href="missing.html">Missing</a>' > index.html; ` + command})
	if finish.Status != restjobs.StatusSucceeded || thread.publisher.calls != 1 {
		t.Fatalf("status %s, publications %d", finish.Status, thread.publisher.calls)
	}
	published := thread.publisher.last
	testGit(t, published.Worktree, "cat-file", "-e", published.Commit+":index.html")
	checks := finish.Evidence.Checks
	if len(checks) != 1 || checks[0].Name != restjobs.VerificationCheckWebsite || checks[0].Outcome != restjobs.VerificationFailed || containsLimitation(finish.Evidence.Limitations, skippedUnchanged) {
		t.Fatalf("published an unchecked page: %v, %v", checks, finish.Evidence.Limitations)
	}
}

func TestPublicationPreservesWorkingTreeEncoding(t *testing.T) {
	thread := newAskThread(t)
	// Workspace creation rejects checkout transformations, so introduce one in the run.
	finish := thread.run(scriptAgent{script: `
		echo 'note.txt working-tree-encoding=UTF-16' > .gitattributes
		printf '\377\376h\000i\000\n\000' > note.txt
		git add .gitattributes note.txt
		git -c user.name=Test -c user.email=test@example.org commit -m 'encoded note'
		echo change > other.txt
	`})
	if finish.Status != restjobs.StatusSucceeded || thread.publisher.calls != 1 {
		t.Fatalf("status %s, publications %d", finish.Status, thread.publisher.calls)
	}
	published := thread.publisher.last
	testGit(t, published.Worktree, "cat-file", "-e", published.Commit+":other.txt")
	if got := gitOutput(t, published.Worktree, "show", published.Commit+"^:note.txt"); got != "hi\n" {
		t.Fatalf("expected a UTF-8 blob, got %q", got)
	}
	if got := gitOutput(t, published.Worktree, "show", published.Commit+":note.txt"); got != "hi\n" {
		t.Fatalf("publication changed the untouched blob to %q", got)
	}
}

func TestProjectChecksDoNotSkipAnUnknownRevision(t *testing.T) {
	root := resolvedTempDir(t)
	initE2ERepository(t, root)
	mustWrite(t, filepath.Join(root, "index.html"), "<p>Hello</p>", 0600)
	testGit(t, root, "add", "index.html")
	testGit(t, root, "commit", "-m", "website")
	check := projectChecks(true, func(string) (string, error) { return restjobs.ProjectChecksWebsite, nil }, t.TempDir(), nil)
	for _, revision := range []string{"HEAD", "missing"} {
		result, err := check(t.Context(), restjobs.Snapshot{}, root, revision)
		if err != nil || (revision == "missing") != (len(result.Evidence.Checks) == 1) || (revision == "HEAD") != containsLimitation(result.Evidence.Limitations, skippedUnchanged) {
			t.Fatalf("revision %s: %+v, %v", revision, result, err)
		}
	}
}

func TestProjectChecksRunWhenGitCannotReadIgnoreRules(t *testing.T) {
	root := resolvedTempDir(t)
	initE2ERepository(t, root)
	mustWrite(t, filepath.Join(root, "index.html"), "<p>Hello</p>", 0600)
	rules := filepath.Join(t.TempDir(), "rules")
	if err := os.Symlink("rules", rules); err != nil {
		t.Fatal(err)
	}
	testGit(t, root, "add", "index.html")
	testGit(t, root, "commit", "-m", "website")
	testGit(t, root, "config", "core.excludesFile", rules)
	check := projectChecks(true, func(string) (string, error) { return restjobs.ProjectChecksWebsite, nil }, t.TempDir(), nil)
	result, err := check(t.Context(), restjobs.Snapshot{}, root, "HEAD")
	if err != nil || len(result.Evidence.Checks) != 1 || containsLimitation(result.Evidence.Limitations, skippedUnchanged) {
		t.Fatalf("expected a website check when Git warns about unreadable rules: %+v, %v", result, err)
	}
}

func TestAnswerChecksOnlyProjectChanges(t *testing.T) {
	for script, changed := range map[string]bool{
		"true": false,
		"echo edit > README.md; echo baseline > README.md": false,
		"echo new > new.txt":                        true,
		"rm README.md":                              true,
		"mv README.md moved":                        true,
		"chmod +x README.md":                        true,
		"touch one two " + strings.Repeat("x", 200): true,
	} {
		t.Run(script, func(t *testing.T) {
			thread := newAskThread(t)
			marker := filepath.Join(t.TempDir(), "started")
			mustWrite(t, filepath.Join(thread.root, "Makefile"), "test:\n\t@touch "+marker+"\n", 0600)
			testGit(t, thread.root, "add", "Makefile")
			testGit(t, thread.root, "commit", "-m", "test target")
			finish := thread.run(scriptAgent{script: script})
			_, err := os.Stat(marker)
			if finish.Status != restjobs.StatusSucceeded || changed != (err == nil) || changed != (len(finish.Evidence.Checks) == 1) || changed == containsLimitation(finish.Evidence.Limitations, skippedUnchanged) {
				t.Fatalf("check marker: %v, finish: %+v", err, finish)
			}
			if changed {
				if err := os.Remove(marker); err != nil {
					t.Fatal(err)
				}
				answer := thread.run(scriptAgent{script: "true"})
				if _, err := os.Stat(marker); !os.IsNotExist(err) || !containsLimitation(answer.Evidence.Limitations, skippedUnchanged) {
					t.Fatalf("answer: %+v", answer)
				}
			}
		})
	}
}

func TestProjectChecksRunAfterLocalCommit(t *testing.T) {
	thread := newAskThread(t)
	mustWrite(t, filepath.Join(thread.root, "index.html"), "<p>Hello</p>", 0600)
	testGit(t, thread.root, "add", "index.html")
	testGit(t, thread.root, "commit", "-m", "website")
	finish := thread.run(scriptAgent{script: `git -c user.name=Test -c user.email=test@example.org commit --allow-empty -m local`})
	if len(finish.Evidence.Checks) != 1 || finish.Evidence.Checks[0].Outcome != restjobs.VerificationPassed || containsLimitation(finish.Evidence.Limitations, skippedUnchanged) {
		t.Fatalf("expected website check after HEAD moved: %+v", finish)
	}
}

func TestCheckEarlierDraftAndUndo(t *testing.T) {
	for _, followup := range []string{"true", "rm draft"} {
		thread := newAskThread(t)
		mustWrite(t, filepath.Join(thread.root, "index.html"), "<p>Hello</p>", 0600)
		testGit(t, thread.root, "add", "index.html")
		testGit(t, thread.root, "commit", "-m", "website")
		failed := thread.run(scriptAgent{script: "echo one > draft; exit 1"})
		if failed.Status != restjobs.StatusFailed || containsLimitation(failed.Evidence.Limitations, skippedUnchanged) {
			t.Fatalf("failure: %+v", failed)
		}
		finish := thread.run(scriptAgent{script: followup})
		if len(finish.Evidence.Checks) != 1 || finish.Evidence.Checks[0].Name != restjobs.VerificationCheckWebsite {
			t.Fatalf("draft: %+v", finish)
		}
		answer := thread.run(scriptAgent{script: "true"})
		if !containsLimitation(answer.Evidence.Limitations, skippedUnchanged) {
			t.Fatalf("answer: %+v", answer)
		}
	}
}

// runAutoCheckHarness runs one harness attempt in a repository whose Makefile
// defines a test target. A fake make on PATH records its environment, writes
// build output into the worktree, and exits with exitCode.
func runAutoCheckHarness(t *testing.T, config restserver.RemoteWorkerConfig, exitCode int) (remoteWorkerFinish, *remotePublisherFake, string, error) {
	t.Helper()
	root := resolvedTempDir(t)
	initE2ERepository(t, root)
	if err := os.WriteFile(filepath.Join(root, "Makefile"), []byte("test:\n\t@true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "Makefile"}, {"commit", "-q", "-m", "makefile"}} {
		if output, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	out := t.TempDir()
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nenv > %q\nmkdir -p dist && echo built > dist/app\necho c > coverage.out\nexit %d\n", filepath.Join(out, "env.txt"), exitCode)
	if err := os.WriteFile(filepath.Join(bin, "make"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FACTORY_CHECK_TEST_SECRET", "s3cret-must-not-leak")

	var finished remoteWorkerFinish
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if filepath.Base(r.URL.Path) == "provider-intent" {
			_, _ = w.Write([]byte(`{"status":"recorded"}`))
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
			t.Error(err)
		}
		_, _ = w.Write([]byte(`{"status":"finished"}`))
	}))
	t.Cleanup(server.Close)
	publisher := &remotePublisherFake{}
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", publisher: publisher}
	claim := remoteWorkerClaim{Publication: &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000002"}, Attempt: remoteWorkerAttempt{JobID: "00000000-0000-4000-8000-000000000002", Generation: 1, OwnerToken: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", WorkerID: "worker-a", BootID: "boot-a"}}
	claim.Job.Request.Repository = "widget"
	claim.Job.Request.Task = "add a verified result file"
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{}
	config.CommitName, config.CommitEmail = "Human Operator", "human@example.test"
	err := runRemoteHarnessAttempt(context.Background(), context.Background(), func() {}, heartbeat, config, client, claim, remoteFileRunner{}, root, resolvedTempDir(t), client.publisher, "")
	env, _ := os.ReadFile(filepath.Join(out, "env.txt"))
	return finished, publisher, string(env), err
}

func TestAdvisoryCheckFailureStillPublishesAndKeepsArtifactsOut(t *testing.T) {
	finished, publisher, _, err := runAutoCheckHarness(t, configRemoteWithChecks(nil, nil), 1)
	if err != nil || finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("advisory failure changed job outcome: status=%s err=%v", finished.Status, err)
	}
	if publisher.calls != 1 {
		t.Fatalf("publication calls = %d, want 1", publisher.calls)
	}
	if len(finished.Evidence.Checks) != 1 || untimed(finished.Evidence.Checks)[0] != (restjobs.VerificationCheck{Name: restjobs.VerificationCheckTests, Outcome: restjobs.VerificationFailed}) {
		t.Fatalf("advisory evidence: %+v", finished.Evidence.Checks)
	}
	if !strings.Contains(publisher.last.Summary, "make test") {
		t.Fatalf("pull request omits advisory check command:\n%s", publisher.last.Summary)
	}
	if len(finished.Evidence.Changes) != 1 || finished.Evidence.Changes[0].Path != "verified-result" {
		t.Fatalf("check artifacts reached changes evidence: %+v", finished.Evidence.Changes)
	}
}

func TestAutoChecksRunWithoutSecretsAndDoNotPolluteCommit(t *testing.T) {
	finished, publisher, env, err := runAutoCheckHarness(t, configRemoteWithChecks(nil, nil), 0)
	if err != nil || finished.Status != restjobs.StatusSucceeded || publisher.calls != 1 {
		t.Fatalf("passing auto check: status=%s err=%v calls=%d", finished.Status, err, publisher.calls)
	}
	if finished.Evidence.Checks[0].Outcome != restjobs.VerificationPassed {
		t.Fatalf("auto check outcome: %+v", finished.Evidence.Checks)
	}
	if strings.Contains(env, "s3cret-must-not-leak") || strings.Contains(env, "FACTORY_CHECK_TEST_SECRET") {
		t.Fatal("auto check environment inherited a secret")
	}
	for _, change := range finished.Evidence.Changes {
		if strings.HasPrefix(change.Path, "dist/") || change.Path == "coverage.out" {
			t.Fatalf("check output in changes: %+v", change)
		}
	}
}

func TestConfiguredChecksBeatAutoChecksAndOptOutReportsMissingConfiguration(t *testing.T) {
	finished, _, env, err := runAutoCheckHarness(t, configRemoteWithChecks([][]string{{"test", "-f", "verified-result"}}, nil), 1)
	if err != nil || finished.Status != restjobs.StatusSucceeded || env != "" {
		t.Fatalf("configured checks did not replace auto checks: status=%s err=%v env=%q", finished.Status, err, env)
	}
	if finished.Evidence.Checks[0].Name != "check-01" || finished.Evidence.Checks[0].Outcome != restjobs.VerificationPassed {
		t.Fatalf("configured evidence: %+v", finished.Evidence.Checks)
	}

	off := false
	finished, _, env, err = runAutoCheckHarness(t, configRemoteWithChecks(nil, &off), 1)
	if err != nil || env != "" || len(finished.Evidence.Checks) != 0 {
		t.Fatalf("auto_checks=false ran checks: err=%v env=%q checks=%+v", err, env, finished.Evidence.Checks)
	}
	if !containsLimitation(finished.Evidence.Limitations, restjobs.LimitationNoChecksConfigured) {
		t.Fatalf("opt-out limitation: %+v", finished.Evidence.Limitations)
	}
}

func containsLimitation(limitations []string, want string) bool {
	for _, limitation := range limitations {
		if limitation == want {
			return true
		}
	}
	return false
}
