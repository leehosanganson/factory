package runtime

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestTicketStepWithoutSandbox(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Factory-Ticket-Steps") != "1" || r.Header.Get("Factory-Ticket-Files") != "1" {
			t.Error("steps not offered")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
	id := "00000009-0000-4000-8000-000000000011"
	claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: id, ThreadID: "00000007-0000-4000-8000-000000000011", ThreadPosition: 2}, Review: &restjobs.StepReview{}, Attempt: remoteWorkerAttempt{JobID: id, Generation: 1, OwnerToken: strings.Repeat("a", 64)}}
	if _, err := client.validateClaim(&claim); err != nil {
		t.Error(err)
	}
	claim.PriorWork = new(false)
	if claim.ticketStart(false).Source() != restjobs.ProjectFiles || claim.ticketStart(true).Source() != restjobs.ProjectFiles {
		t.Error("answer to standalone Check must not reuse a workspace")
	}
	claim.PriorWork = nil
	claim.Job.ThreadPosition = 1
	if _, err := client.validateClaim(&claim); err != nil {
		t.Error("check without a build", err)
	}
	claim.Review.Files = true
	if _, err := client.validateClaim(&claim); err == nil {
		t.Error("accepted a missing build's files")
	}
	claim.Review.Files = false
	claim.Job.ThreadPosition = 2
	claim.HandIn = true
	if _, err := client.validateClaim(&claim); err == nil {
		t.Error("accepted hand-in")
	}
	claim.HandIn = false
	claim.Publication = &restjobs.RemotePublicationPolicy{}
	if _, err := client.validateClaim(&claim); err == nil {
		t.Error("accepted publication")
	}
	if _, err := client.do(t.Context(), http.MethodPost, "/v1/worker/claims", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestTicketStepReport(t *testing.T) {
	p := newReplyProject(t)
	claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: "00000009-0000-4000-8000-000000000011", ThreadID: "00000007-0000-4000-8000-000000000011", ThreadPosition: 2}, Review: &restjobs.StepReview{}}
	claim.Job.Request.Task = "Check the page"
	proof := strings.Repeat("x", 2000)
	report := `{"answer":"good","results":[{"id":"one","passed":true,"proof":"` + proof + `"},{"id":"two","passed":true,"proof":"` + proof + `"}]}`
	before := p.state()
	finished := p.run(codexReply+`echo changed > page.txt
case "$prompt" in *"8192 bytes"*) say '`+report+`';; *) say 'missing limit';; esac`, claim)
	if finished.Status != restjobs.StatusSucceeded || finished.Evidence.Reply != report || finished.Evidence.ReplyTruncated {
		t.Errorf("check returned %d bytes, want %d", len(finished.Evidence.Reply), len(report))
	}
	if p.state() != before || finished.Publication != nil || finished.HandIn != nil {
		t.Fatal("retained check changes")
	}
	if files, err := os.ReadDir(filepath.Join(p.base, "replies")); err != nil || len(files) != 0 {
		t.Fatal("copy not removed")
	}
}

func TestTicketStepMissingCommit(t *testing.T) {
	p := newReplyProject(t)
	claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: "00000009-0000-4000-8000-000000000011", ThreadID: "00000007-0000-4000-8000-000000000011", ThreadPosition: 2}, Review: &restjobs.StepReview{Commit: strings.Repeat("a", 40), Branch: "factory/job/00000009-0000-4000-8000-000000000011"}}
	claim.Job.Request.Task = "Check the page"
	finished := p.run(codexReply+`say 'wrong files'`, claim)
	if finished.Status != restjobs.StatusFailed || finished.Evidence.Failure != "check_commit" {
		t.Fatalf("missing commit: %s %s", finished.Status, finished.Evidence.Failure)
	}
	claim.Review.Commit = ""
	if got := p.run(codexReply+`say 'wrong files'`, claim); got.Evidence.Failure != "check_commit" {
		t.Fatal("checked local files without a published commit")
	}
}

func TestTicketStepPublishedCopy(t *testing.T) {
	remotes, builder := projectRemote(t)
	const branch = "factory/job/00000009-0000-4000-8000-000000000011"
	projectGit(t, builder, "checkout", "-qb", branch)
	mustWrite(t, filepath.Join(builder, "page.txt"), "published", 0600)
	projectGit(t, builder, "add", "page.txt")
	projectGit(t, builder, "commit", "-qm", "built")
	mustWrite(t, filepath.Join(builder, "page.txt"), "outside edit", 0600)
	projectGit(t, builder, "commit", "-qam", "outside edit")
	sha := projectGit(t, builder, "rev-parse", "HEAD")
	projectGit(t, builder, "commit", "--allow-empty", "-qm", "newer")
	projectGit(t, builder, "push", "-q", filepath.Join(remotes, "octo", "widget.git"), branch)
	if err := os.RemoveAll(builder); err != nil {
		t.Fatal(err)
	}
	p := newReplyProject(t)
	useProjectGitHub(t, remotes, "http://127.0.0.1:1")
	project := testProject("site")
	claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: "00000009-0000-4000-8000-000000000011", ThreadID: "00000007-0000-4000-8000-000000000011", ThreadPosition: 2}, GitHubProject: &project, Review: &restjobs.StepReview{Commit: sha, Branch: branch}}
	claim.Job.Request.Task = "Check published page"
	finished := p.run(codexReply+`say "$(git branch --show-current) $(git rev-parse HEAD) $(cat page.txt)"`, claim)
	if finished.Status != restjobs.StatusSucceeded || finished.Evidence.Reply != branch+" "+sha+" outside edit" {
		t.Fatalf("published copy: %s %s %q", finished.Status, finished.Evidence.Failure, finished.Evidence.Reply)
	}
	claim.Review.Commit = strings.Repeat("0", 40)
	if got := p.run(codexReply+`say 'wrong files'`, claim); got.Status != restjobs.StatusFailed || got.Evidence.Failure != "check_commit" {
		t.Fatal("used another commit")
	}
}
