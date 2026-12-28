package projectsfolder

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestApplyUndoApplyBringsResultBack(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	job, commit := jobRepo(t, dir, "result.txt")
	if err := folder.PublishFrom(ctx, "site", job, commit, "ab12cd34", mainBranch(t, dir)); err != nil {
		t.Fatal(err)
	}
	present := filepath.Join(dir, "result.txt")

	for round := 1; round <= 2; round++ {
		if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
			t.Fatalf("round %d apply: %v", round, err)
		}
		if _, err := os.Stat(present); err != nil {
			t.Fatalf("round %d: result missing after apply: %v", round, err)
		}
		if err := folder.Apply(ctx, "site", "ab12cd34"); err != ErrAlreadyApplied {
			t.Fatalf("round %d: second apply got %v", round, err)
		}
		if err := folder.Undo(ctx, "site", "ab12cd34"); err != nil {
			t.Fatalf("round %d undo: %v", round, err)
		}
		if _, err := os.Stat(present); !os.IsNotExist(err) {
			t.Fatalf("round %d: result still present after undo", round)
		}
	}

	// After two undo rounds the merge is still in history, so the next apply must
	// bring the result back by cherry-picking it, and undo must remove it again.
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
		t.Fatalf("apply after two undo rounds: %v", err)
	}
	if _, err := os.Stat(present); err != nil {
		t.Fatalf("result missing after the cherry-pick apply: %v", err)
	}
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != nil {
		t.Fatalf("undo after the cherry-pick apply: %v", err)
	}
	if _, err := os.Stat(present); !os.IsNotExist(err) {
		t.Fatal("result still present after the final undo")
	}
	writeFile(t, filepath.Join(dir, "later.txt"), "later\n")
	testGit(t, dir, "add", "--all")
	testGit(t, dir, "commit", "--quiet", "-m", "Later")
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != ErrNotLatest {
		t.Fatalf("undo after a later commit: got %v", err)
	}
}

func TestApplyRefusedWhenMergeWouldOverwriteIgnoredFile(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	writeFile(t, filepath.Join(dir, ".gitignore"), "out.txt\n")
	testGit(t, dir, "add", "--all")
	testGit(t, dir, "commit", "--quiet", "-m", "Ignore out")
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	job, commit := jobRepo(t, dir, "out.txt")
	if err := folder.PublishFrom(ctx, "site", job, commit, "ab12cd34", mainBranch(t, dir)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "out.txt"), "my ignored notes\n")
	headBefore := testGit(t, dir, "rev-parse", "HEAD")
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != ErrWouldOverwrite {
		t.Fatalf("apply over ignored file: got %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "out.txt")); string(data) != "my ignored notes\n" {
		t.Fatalf("ignored file was overwritten: %q", data)
	}
	if got := testGit(t, dir, "rev-parse", "HEAD"); got != headBefore {
		t.Fatal("refused apply moved HEAD")
	}
}

// After an undo the result's file is gone, so a person can have an ignored file of the same name there.
func TestApplyAgainRefusedWhenItWouldOverwriteIgnoredFile(t *testing.T) {
	for _, later := range []bool{false, true} {
		root := t.TempDir()
		dir := newProject(t, root, "site")
		writeFile(t, filepath.Join(dir, ".gitignore"), "out.txt\n")
		testGit(t, dir, "add", "--all")
		testGit(t, dir, "commit", "--quiet", "-m", "Ignore out")
		folder := openFolder(t, root, plentyLimits())
		ctx := context.Background()
		job, commit := jobRepo(t, dir, "out.txt")
		if err := folder.PublishFrom(ctx, "site", job, commit, "ab12cd34", mainBranch(t, dir)); err != nil {
			t.Fatal(err)
		}
		if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
			t.Fatal(err)
		}
		if err := folder.Undo(ctx, "site", "ab12cd34"); err != nil {
			t.Fatal(err)
		}
		if later {
			testGit(t, dir, "commit", "--quiet", "--allow-empty", "-m", "Later")
		}
		writeFile(t, filepath.Join(dir, "out.txt"), "my ignored notes\n")
		if err := folder.Apply(ctx, "site", "ab12cd34"); err != ErrWouldOverwrite {
			t.Fatalf("later commit %v: apply over an ignored file: got %v", later, err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "out.txt")); err != nil || string(got) != "my ignored notes\n" {
			t.Fatalf("later commit %v: the ignored file now holds %q, %v", later, got, err)
		}
	}
}

func TestTrackedSecretsBlockProjectWithoutChangingIt(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	writeFile(t, filepath.Join(dir, ".env"), "TOKEN=x\n")
	writeFile(t, filepath.Join(dir, ".aws", "credentials"), "x\n")
	testGit(t, dir, "add", "-f", "--all")
	testGit(t, dir, "commit", "--quiet", "-m", "Oops")
	headBefore := testGit(t, dir, "rev-parse", "HEAD")
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()

	secrets, err := folder.TrackedSecrets(ctx, "site")
	if err != nil {
		t.Fatal(err)
	}
	if len(secrets) != 2 {
		t.Fatalf("tracked secrets = %v, want .env and .aws/credentials", secrets)
	}
	if got := stateOf(t, folder, "site").State; got != StateSecretsTracked {
		t.Fatalf("state = %s, want secrets_tracked", got)
	}
	if got := testGit(t, dir, "rev-parse", "HEAD"); got != headBefore {
		t.Fatal("scanning changed the project history")
	}
	if _, err := os.Stat(filepath.Join(dir, ".env")); err != nil {
		t.Fatalf("scanning removed a tracked secret file: %v", err)
	}
}

func TestIsSecretPath(t *testing.T) {
	cases := map[string]bool{
		".env":                true,
		"config/.env.local":   true,
		"keys/server.pem":     true,
		"id_ed25519":          true,
		".aws/config":         true,
		".npmrc":              true,
		"src/main.go":         false,
		"docs/environment.md": false,
	}
	for name, want := range cases {
		if got := isSecretPath(name); got != want {
			t.Errorf("isSecretPath(%q) = %v, want %v", name, got, want)
		}
	}
}

// A follow-up can take back one of its ticket's earlier edits. What is left still waits, although the
// follow-up's own commit changes nothing that differs from the project.
func TestApplyBringsEarlierChangesOfAFollowUp(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	job, _ := jobRepo(t, dir, "kept.txt")
	writeFile(t, filepath.Join(job, "taken-back.txt"), "no\n")
	testGit(t, job, "add", "--all")
	testGit(t, job, "commit", "--quiet", "--amend", "--no-edit")
	testGit(t, job, "rm", "--quiet", "taken-back.txt")
	testGit(t, job, "commit", "--quiet", "-m", "Take one file back")
	if err := folder.PublishFrom(context.Background(), "site", job, testGit(t, job, "rev-parse", "HEAD"), "ab12cd34", mainBranch(t, dir)); err != nil {
		t.Fatal(err)
	}
	if err := folder.Apply(context.Background(), "site", "ab12cd34"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "kept.txt")); err != nil {
		t.Fatal(err)
	}
	if err := folder.Apply(context.Background(), "site", "ab12cd34"); err != ErrAlreadyApplied {
		t.Fatalf("second apply: %v", err)
	}
}

// A follow-up's own commit can match the project while the earlier changes that came with it are gone. Applying must
// bring those back rather than say they are already there, also when the undo is no longer the last commit.
func TestApplyAfterUndoBringsBackEveryChangeOfAFollowUp(t *testing.T) {
	for _, later := range []bool{false, true} {
		root := t.TempDir()
		dir := newProject(t, root, "site")
		folder := openFolder(t, root, plentyLimits())
		ctx := context.Background()
		job, _ := jobRepo(t, dir, "kept.txt")
		writeFile(t, filepath.Join(job, "taken-back.txt"), "no\n")
		testGit(t, job, "add", "--all")
		testGit(t, job, "commit", "--quiet", "--amend", "--no-edit")
		testGit(t, job, "rm", "--quiet", "taken-back.txt")
		testGit(t, job, "commit", "--quiet", "-m", "Take one file back")
		if err := folder.PublishFrom(ctx, "site", job, testGit(t, job, "rev-parse", "HEAD"), "ab12cd34", mainBranch(t, dir)); err != nil {
			t.Fatal(err)
		}
		kept := filepath.Join(dir, "kept.txt")
		if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
			t.Fatal(err)
		}
		for round := 1; round <= 3; round++ {
			if err := folder.Undo(ctx, "site", "ab12cd34"); err != nil {
				t.Fatalf("later commit %v, round %d undo: %v", later, round, err)
			}
			if _, err := os.Stat(kept); !os.IsNotExist(err) {
				t.Fatalf("later commit %v, round %d: undo left the change in the project", later, round)
			}
			if later {
				testGit(t, dir, "commit", "--quiet", "--allow-empty", "-m", "Later")
			}
			if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
				t.Fatalf("later commit %v, round %d apply: %v", later, round, err)
			}
			if _, err := os.Stat(kept); err != nil {
				t.Fatalf("later commit %v, round %d: %v", later, round, err)
			}
			if err := folder.Apply(ctx, "site", "ab12cd34"); err != ErrAlreadyApplied {
				t.Fatalf("later commit %v, round %d second apply: %v", later, round, err)
			}
		}
	}
}

// Work that goes on in the project does not hide that a change is still there, and a change removed by hand is not there.
func TestApplyJudgesAnAppliedResultByItsContent(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	job, _ := jobRepo(t, dir, "one.txt")
	writeFile(t, filepath.Join(job, "two.txt"), "two\n")
	testGit(t, job, "add", "--all")
	testGit(t, job, "commit", "--quiet", "-m", "Second run")
	if err := folder.PublishFrom(ctx, "site", job, testGit(t, job, "rev-parse", "HEAD"), "ab12cd34", mainBranch(t, dir)); err != nil {
		t.Fatal(err)
	}
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "README.md"), "more\n")
	testGit(t, dir, "commit", "--quiet", "--all", "-m", "Later")
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != ErrAlreadyApplied {
		t.Fatalf("apply after other work: %v", err)
	}
	testGit(t, dir, "rm", "--quiet", "one.txt")
	testGit(t, dir, "commit", "--quiet", "-m", "Remove the first run's file")
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
		t.Fatalf("apply after a removal by hand: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "one.txt")); err != nil {
		t.Fatal(err)
	}
}
