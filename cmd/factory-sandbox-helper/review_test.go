package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/sandbox"
)

// reviewProject is a project that a build changed: README.md is new text, built.txt is new and lost.txt is gone.
func reviewProject() map[string]string {
	return map[string]string{
		"README.md": "built\n", "built.txt": "built\n", "keep.txt": "same\n", "old.txt": "same\n",
		sandbox.JobBeforeDir + "/README.md": "before\n", sandbox.JobBeforeDir + "/lost.txt": "before\n",
		sandbox.JobChangedFile: "README.md\x00built.txt\x00lost.txt\x00",
	}
}

func reviewJob(prompt string) sandbox.JobSpec {
	spec := agentJob("claude", "anthropic")
	spec.Prompt, spec.Review, spec.NoProof = prompt, true, true
	return spec
}

func assertOnlyWords(t *testing.T, got agentRunResult) {
	t.Helper()
	for _, file := range got.bundle.Files {
		if !strings.HasPrefix(file.Path, "evidence/") && !strings.HasPrefix(file.Path, "logs/") {
			t.Errorf("%s came back from a check", file.Path)
		}
	}
}

// The commit in the sandbox is the project from before the build, so git status and git diff show the build.
func TestReviewShowsTheBuildAndReturnsOnlyWords(t *testing.T) {
	agentEnv(t)
	got := runAgent(t, reviewJob("say the key"), reviewProject(), nil)
	if got.result.Status.Outcome != sandbox.OutcomeSucceeded || !strings.HasSuffix(got.result.Reply, "claude replied") {
		t.Fatalf("result = %+v", got.result)
	}
	assertOnlyWords(t, got)
	out, err := exec.Command("git", "-C", filepath.Join(got.scratch, "project"), "grep", "-h", "-e", "", "HEAD", "--", "README.md", "lost.txt", "keep.txt").CombinedOutput()
	if err != nil || strings.Count(string(out), "before") != 2 || strings.Count(string(out), "same") != 1 {
		t.Errorf("the commit holds %q, %v", out, err)
	}
	names, err := exec.Command("git", "-C", filepath.Join(got.scratch, "project"), "ls-tree", "-r", "--name-only", "HEAD").Output()
	if err != nil || string(names) != "README.md\nkeep.txt\nlost.txt\nold.txt\n" {
		t.Errorf("the commit has %q, %v", names, err)
	}
}

// A test run of the checker can leave more files than a build may return.
func TestReviewIgnoresHowMuchTheCheckerWrote(t *testing.T) {
	agentEnv(t)
	got := runAgent(t, reviewJob("many files, big state, leak the key, reserved folder"), reviewProject(), nil)
	if got.result.Status.Outcome != sandbox.OutcomeSucceeded || got.result.Reply != "claude replied" {
		t.Fatalf("result = %+v", got.result)
	}
	assertOnlyWords(t, got)
}

func TestReviewThatFailsOrStopsReturnsNoFiles(t *testing.T) {
	for prompt, want := range map[string]sandbox.Reason{"fail": sandbox.ReasonAgentFailed, "wait for me": sandbox.ReasonStopped} {
		agentEnv(t)
		got := runAgent(t, reviewJob(prompt), reviewProject(), nil)
		if got.result.Status.Outcome != sandbox.OutcomeFailed || got.result.Status.Reason != want || got.result.Reply != "" {
			t.Errorf("%s: %+v", prompt, got.result)
		}
		assertOnlyWords(t, got)
	}
}
