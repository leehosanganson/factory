package restworker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPrepareRemoteProviderBranchUsesHumanIdentity(t *testing.T) {
	_, workspace, _ := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
	if err := os.WriteFile(filepath.Join(workspace.workspace.WorktreePath, "human-result"), []byte("checked"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareRemoteProviderBranch(context.Background(), workspace.workspace.WorktreePath, executorJobID, "Human Operator", "human@example.test", "Add human result\n\n# kept\nFactory-Job: "+executorJobID+"\n"); err != nil {
		t.Fatal(err)
	}
	identity, err := exec.Command("git", "-C", workspace.workspace.WorktreePath, "show", "-s", "--format=%an <%ae>|%cn <%ce>", "HEAD").Output()
	if err != nil || string(identity) != "Human Operator <human@example.test>|Human Operator <human@example.test>\n" {
		t.Fatalf("wrong commit identity: %s %v", identity, err)
	}
	message, err := exec.Command("git", "-C", workspace.workspace.WorktreePath, "show", "-s", "--format=%B", "HEAD").Output()
	if err != nil || string(message) != "Add human result\n\n# kept\nFactory-Job: "+executorJobID+"\n\n" {
		t.Fatalf("commit message was not kept verbatim: %q %v", message, err)
	}
}

func TestPrepareRemoteProviderBranchRejectsInvalidIdentityWithoutMutation(t *testing.T) {
	for _, identity := range [][2]string{
		{"", "human@example.test"},
		{"Human", " "},
		{"Human\nOther", "human@example.test"},
		{"Human", "human@example.test\rOther"},
		{"Human\x00Other", "human@example.test"},
	} {
		t.Run(identity[0]+"/"+identity[1], func(t *testing.T) {
			_, workspace, _ := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
			worktree := workspace.workspace.WorktreePath
			if err := os.WriteFile(filepath.Join(worktree, "identity-result"), []byte("uncommitted"), 0600); err != nil {
				t.Fatal(err)
			}
			git := func(args ...string) string {
				t.Helper()
				output, err := exec.Command("git", append([]string{"-C", worktree}, args...)...).Output()
				if err != nil {
					t.Fatal(err)
				}
				return string(output)
			}
			beforeHead, beforeStatus := git("rev-parse", "HEAD"), git("status", "--porcelain")
			if _, err := PrepareRemoteProviderBranch(context.Background(), worktree, executorJobID, identity[0], identity[1], "Change files"); err == nil {
				t.Fatal("invalid identity accepted")
			}
			if git("rev-parse", "HEAD") != beforeHead || git("status", "--porcelain") != beforeStatus || git("branch", "--list", "factory/job/"+executorJobID) != "" {
				t.Fatal("identity rejection changed checkout or created a branch")
			}
		})
	}
}

func TestPrepareRemoteProviderBranchPreservesEarlierThreadCommit(t *testing.T) {
	_, workspace, _ := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
	worktree := workspace.workspace.WorktreePath
	file := filepath.Join(worktree, "followup-result")
	if err := os.WriteFile(file, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := PrepareRemoteProviderBranch(context.Background(), worktree, executorJobID, "Human Operator", "human@example.test", "Change files")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	const nextJob = "00000000-0000-4000-8000-000000000099"
	second, err := PrepareRemoteProviderBranch(context.Background(), worktree, nextJob, "Human Operator", "human@example.test", "Change files")
	if err != nil || first == second {
		t.Fatalf("followup commit: %q %v", second, err)
	}
	previous, err := exec.Command("git", "-C", worktree, "rev-parse", "factory/job/"+executorJobID).Output()
	if err != nil || string(previous) != first+"\n" {
		t.Fatalf("earlier job branch moved: %s %v", previous, err)
	}
	parent, err := exec.Command("git", "-C", worktree, "rev-parse", "HEAD^").Output()
	if err != nil || string(parent) != first+"\n" {
		t.Fatalf("followup lost history: %s %v", parent, err)
	}
}

func TestPrepareProviderBranchRejectsEmptyChanges(t *testing.T) {
	_, workspace, _ := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
	if _, err := prepareProviderBranch(context.Background(), workspace.workspace.WorktreePath, executorJobID, "Change files"); err == nil {
		t.Fatal("empty changes committed")
	}
}

func TestPrepareProviderBranchCommitsInWorktreeOnly(t *testing.T) {
	_, workspace, repository := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
	if err := os.WriteFile(filepath.Join(workspace.workspace.WorktreePath, "provider-result"), []byte("verified"), 0o600); err != nil {
		t.Fatal(err)
	}
	commit, err := prepareProviderBranch(context.Background(), workspace.workspace.WorktreePath, executorJobID, "Change files")
	if err != nil {
		t.Fatal(err)
	}
	branch, err := exec.Command("git", "-C", workspace.workspace.WorktreePath, "branch", "--show-current").Output()
	if err != nil || string(branch) != "factory/job/"+executorJobID+"\n" {
		t.Fatalf("branch=%q err=%v", branch, err)
	}
	if len(commit) < 7 || len(commit) > 64 {
		t.Fatalf("commit=%q", commit)
	}
	status, err := exec.Command("git", "-C", repository, "status", "--porcelain").Output()
	if err != nil || len(status) != 0 {
		t.Fatalf("base checkout changed: %q err=%v", status, err)
	}
}

func TestPrepareProviderBranchPreservesExistingBranch(t *testing.T) {
	_, workspace, _ := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
	branch := "factory/job/" + executorJobID
	if output, err := exec.Command("git", "-C", workspace.root, "branch", branch).CombinedOutput(); err != nil {
		t.Fatalf("create branch: %v: %s", err, output)
	}
	if err := os.WriteFile(filepath.Join(workspace.workspace.WorktreePath, "provider-result"), []byte("verified"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareProviderBranch(context.Background(), workspace.workspace.WorktreePath, executorJobID, "Change files"); err == nil {
		t.Fatal("existing branch overwritten")
	}
}

func TestPrepareProviderBranchUsesServiceIdentity(t *testing.T) {
	_, workspace, _ := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
	if err := os.WriteFile(filepath.Join(workspace.workspace.WorktreePath, "provider-result"), []byte("verified"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareProviderBranch(context.Background(), workspace.workspace.WorktreePath, executorJobID, "Change files"); err != nil {
		t.Fatal(err)
	}
	identity, err := exec.Command("git", "-C", workspace.workspace.WorktreePath, "log", "-1", "--format=%an <%ae>").Output()
	if err != nil || string(identity) != "Factory <factory@localhost>\n" {
		t.Fatalf("identity=%q err=%v", identity, err)
	}
}

func TestPrepareProviderBranchSuppressesConfiguredHooks(t *testing.T) {
	_, workspace, _ := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
	hooksDir := filepath.Join(workspace.root, "hooks")
	if err := os.Mkdir(hooksDir, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(workspace.root, "hook marker with spaces")
	hook := filepath.Join(hooksDir, "pre-commit")
	script := "#!/bin/sh\nprintf 'ran\\n' > \"" + marker + "\"\nexit 1\n"
	if err := os.WriteFile(hook, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("git", "-C", workspace.workspace.WorktreePath, "config", "core.hooksPath", hooksDir).CombinedOutput(); err != nil {
		t.Fatalf("configure shared hooks path: %v: %s", err, output)
	}

	if output, err := exec.Command("git", "-C", workspace.workspace.WorktreePath, "commit", "--allow-empty", "-m", "verify configured hook").CombinedOutput(); err == nil {
		t.Fatalf("ordinary empty commit succeeded despite failing hook: %s", output)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("ordinary commit did not run pre-commit hook: %v", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	change := []byte("provider change")
	if err := os.WriteFile(filepath.Join(workspace.workspace.WorktreePath, "provider-result"), change, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareProviderBranch(context.Background(), workspace.workspace.WorktreePath, executorJobID, "Change files"); err != nil {
		t.Fatalf("prepare provider branch: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("provider commit ran configured hook (stat error: %v)", err)
	}
	committed, err := exec.Command("git", "-C", workspace.workspace.WorktreePath, "show", "HEAD:provider-result").Output()
	if err != nil || string(committed) != string(change) {
		t.Fatalf("committed provider change=%q err=%v", committed, err)
	}
}

func TestProviderCommitDoesNotWriteCompletionMarker(t *testing.T) {
	_, workspace, _ := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
	if err := os.WriteFile(filepath.Join(workspace.workspace.WorktreePath, "provider-result"), []byte("verified"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareProviderBranch(context.Background(), workspace.workspace.WorktreePath, executorJobID, "Change files"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(workspace.workspace.WorktreePath), ".completion.json")); err == nil {
		t.Fatal("completion marker exists before provider result")
	}
}
