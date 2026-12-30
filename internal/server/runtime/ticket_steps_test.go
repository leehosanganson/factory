package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restworkspace "github.com/leehosanganson/factory/internal/workspace"
)

func TestTicketStepPublishedCopy(t *testing.T) {
	p := newReplyProject(t)
	const ticket = "00000007-0000-4000-8000-000000000011"
	threads, err := restworkspace.New(restworkspace.Config{RepositoryRoot: p.project, ResultsRoot: filepath.Join(p.base, "threads")})
	if err != nil {
		t.Fatal(err)
	}
	earlier, err := threads.Create(ticket)
	if err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(earlier.WorktreePath, "page.txt")
	mustWrite(t, page, "published", 0600)
	folderTestGit(t, earlier.WorktreePath, "-c", "user.name=A", "-c", "user.email=a@example.invalid", "commit", "-qam", "built")
	sha := folderTestGit(t, earlier.WorktreePath, "rev-parse", "HEAD")
	mustWrite(t, page, "not published", 0600)
	copies, err := restworkspace.New(restworkspace.Config{RepositoryRoot: p.project, ResultsRoot: filepath.Join(p.base, "replies")})
	if err != nil {
		t.Fatal(err)
	}
	claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: "00000009-0000-4000-8000-000000000011"}, ProjectReply: &remoteWorkerProjectReply{ThreadID: ticket}, Review: &restjobs.StepReview{Commit: sha, Branch: "factory/job/example"}}
	ws, ok := ticketWorkCopy(t.Context(), p.config, claim, p.project, p.base, copies)
	if !ok {
		t.Fatal("cannot open published work")
	}
	data, err := os.ReadFile(filepath.Join(ws.WorktreePath, "page.txt"))
	if err != nil || string(data) != "published" || folderTestGit(t, ws.WorktreePath, "branch", "--show-current") != claim.Review.Branch || folderTestGit(t, ws.WorktreePath, "rev-parse", "HEAD") != sha {
		t.Fatal("check didn't get published branch and commit")
	}
	claim.Job.ID = "00000010-0000-4000-8000-000000000011"
	claim.Review.Commit = strings.Repeat("0", 40)
	if _, ok := ticketWorkCopy(t.Context(), p.config, claim, p.project, p.base, copies); ok {
		t.Fatal("used another commit")
	}
}
