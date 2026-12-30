package restworker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restworkspace "github.com/leehosanganson/factory/internal/workspace"
)

func TestTicketWorkspaces(t *testing.T) {
	const (
		ticketID    = "00000001-1111-4111-8111-111111111111"
		earlyID     = "00000002-1111-4111-8111-111111111111"
		unchangedID = "00000003-1111-4111-8111-111111111111"
		checkID     = "00000004-1111-4111-8111-111111111111"
		publishedID = "00000005-1111-4111-8111-111111111111"
		movedID     = "00000006-1111-4111-8111-111111111111"
	)
	ctx := context.Background()
	root, threads, copies := t.TempDir(), filepath.Join(t.TempDir(), "threads"), filepath.Join(t.TempDir(), "copies")
	for _, dir := range []string{threads, copies} {
		if err := os.Chmod(filepath.Dir(dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=T", "-c", "user.email=t@example.org"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(dir, name string) string {
		data, _ := os.ReadFile(filepath.Join(dir, name))
		return string(data)
	}
	manager := func(results string) *restworkspace.Manager {
		t.Helper()
		m, err := restworkspace.New(restworkspace.Config{RepositoryRoot: root, ResultsRoot: results})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	git(root, "init", "-q", "-b", "main")
	write(root, "recipe.md", "flour\n")
	write(root, "old.md", "old\n")
	git(root, "add", "-A")
	git(root, "commit", "-qm", "start")
	tickets, checks := manager(threads), manager(copies)

	if _, err := OpenTicket(ctx, tickets, ticketID, true, false, copies); err == nil {
		t.Fatal("a missing ticket folder was replaced by a clean copy")
	}
	if _, ok := TicketWorkCopy(ctx, checks, root, threads, ticketID, earlyID); ok {
		t.Fatal("copied a ticket without a folder")
	}
	built, err := OpenTicket(ctx, tickets, ticketID, false, false, copies)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := TicketWorkCopy(ctx, checks, root, threads, ticketID, unchangedID); ok {
		t.Fatal("copied a ticket without changes")
	}
	write(built.WorktreePath, "recipe.md", "flour\nwater\n")
	write(built.WorktreePath, "new.bin", "\x00\x01new")
	if err := os.Remove(filepath.Join(built.WorktreePath, "old.md")); err != nil {
		t.Fatal(err)
	}
	again, err := OpenTicket(ctx, tickets, ticketID, true, false, copies)
	if err != nil || again.WorktreePath != built.WorktreePath || read(again.WorktreePath, "new.bin") != "\x00\x01new" {
		t.Fatalf("resumed %+v, %v", again, err)
	}

	check, ok := TicketWorkCopy(ctx, checks, root, threads, ticketID, checkID)
	if !ok || check.WorktreePath == built.WorktreePath {
		t.Fatalf("no copy of its own: %v %+v", ok, check)
	}
	_, missing := os.Stat(filepath.Join(check.WorktreePath, "old.md"))
	if read(check.WorktreePath, "recipe.md") != "flour\nwater\n" || read(check.WorktreePath, "new.bin") != "\x00\x01new" || !os.IsNotExist(missing) {
		t.Fatal("the copy lacks a change, a new file or a deletion")
	}
	write(check.WorktreePath, "recipe.md", "checker\n")
	if read(built.WorktreePath, "recipe.md") != "flour\nwater\n" {
		t.Fatal("the checker changed the builder's files")
	}

	head := git(root, "rev-parse", "HEAD")
	published, err := PublishedCheck(ctx, checks, publishedID, &restjobs.StepReview{Branch: "factory/result", Commit: head})
	if err != nil || git(published.WorktreePath, "branch", "--show-current") != "factory/result" {
		t.Fatalf("published check: %+v, %v", published, err)
	}
	if _, err := PublishedCheck(ctx, checks, movedID, &restjobs.StepReview{Branch: "factory/result", Commit: strings.Repeat("a", 40)}); err == nil {
		t.Fatal("opened another commit than the one to check")
	}

	base, env, cleanup, err := DownloadIndex(ctx, built.WorktreePath, "")
	if err != nil || base != head {
		t.Fatalf("index of the folder: %q, %v", base, err)
	}
	if names, err := RemoteChangesOutput(RemoteChangesGit(ctx, built.WorktreePath, env, "diff", "--cached", "--name-only", base)); err != nil || names != "new.bin\nold.md\nrecipe.md" {
		t.Fatalf("changed files %q, %v", names, err)
	}
	cleanup()
	_, env, cleanup, err = DownloadIndex(ctx, built.WorktreePath, head)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if names, err := RemoteChangesOutput(RemoteChangesGit(ctx, built.WorktreePath, env, "diff", "--cached", "--name-only", head)); err != nil || names != "" {
		t.Fatalf("index of the commit has changes %q, %v", names, err)
	}
	if _, _, _, err := DownloadIndex(ctx, t.TempDir(), ""); err == nil {
		t.Fatal("made an index outside a repository")
	}
}
