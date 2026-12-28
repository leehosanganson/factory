package restapi

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestReassignedJobsMemory(t *testing.T) {
	checkReassignedJobs(t, newTestManager(t, managerConfig(4, 16, 8)))
}

func TestReassignedJobsSQLite(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "jobs.db"), managerConfig(4, 16, 8))
	if err != nil {
		t.Fatal(err)
	}
	defer s.CloseStore()
	checkReassignedJobs(t, s)
}

func TestPostgresReassignedJobs(t *testing.T) {
	s, _ := newPostgresRemoteWorkerHTTPFixture(t)
	checkReassignedJobs(t, s)
}

func checkReassignedJobs(t *testing.T, s interface {
	restjobs.ThreadStore
	restjobs.EntryStore
}) {
	h := ownerControlHandler(t, s)
	downloads, err := newJobDownloads(filepath.Join(t.TempDir(), "downloads"))
	if err != nil {
		t.Fatal(err)
	}
	h.downloads = downloads
	zip := testChangeFilesZip(t, map[string][]byte{"index.html": []byte("private")})
	for _, repo := range []string{"retired", "widget"} {
		t.Run(repo, func(t *testing.T) {
			ticket, _, err := s.CreateTicketAs(repo, "alice", restjobs.Ticket{Repository: repo, Task: "Work", Owner: "bob"})
			if err != nil {
				t.Fatal(err)
			}
			id := ticket.Thread.ID
			_, err = s.AddComment(t.Context(), restjobs.Comment{ThreadID: id, Key: "ask", Author: "bob", Body: "@pi private discussion", Directory: restjobs.MentionDirectory{{Mention: restjobs.Mention{Kind: "agent", ID: "pi"}}}, Reply: &restjobs.ReplyPolicy{Repository: repo, ReadyAgents: []string{"pi"}}})
			if err != nil {
				t.Fatal(err)
			}
			replies, err := s.ThreadReplies(t.Context(), id)
			if err != nil || len(replies) != 1 {
				t.Fatalf("replies: %+v %v", replies, err)
			}
			job := replies[0].JobID
			path := "/v1/jobs/" + job
			check := func(method, suffix string, want int) {
				t.Helper()
				res := keyedRequest(h, method, path+suffix, "", namedPrincipalToken("bob"), "")
				if res.Code != want {
					t.Errorf("%s %s: %d want %d", method, suffix, res.Code, want)
				}
			}
			check("GET", "", 200)
			if _, err := s.AssignThreadOwnerAs(id, "alice", false, "dana"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.GetForPrincipal(job, "bob"); !errors.Is(err, restjobs.ErrNotFound) {
				t.Errorf("store allowed former holder without project grant: %v", err)
			}
			want := 404
			if repo == "widget" {
				want = 200
			}
			check("GET", "", want)
			if want == 404 {
				check("POST", "/cancel", 404)
			}
			var claim restjobs.AttemptClaim
			pg, remote := s.(*restjobs.PostgresStore)
			if remote {
				claim, err = pg.ClaimRemoteAttemptWithHarness(t.Context(), "claim-"+repo, "worker-one", "boot-one", []string{repo}, false, []string{"pi"}, []restjobs.HarnessSelection{{Agent: "pi", Revision: 1, Provider: "local", Model: "test"}})
			} else {
				claim, err = s.ClaimNextAttempt()
			}
			if err != nil || claim.Job.ID != job {
				t.Fatalf("claim: %s %v", claim.Job.ID, err)
			}
			check("GET", "", want)
			evidence := restjobs.VerificationEvidence{Reply: "answer"}
			if remote {
				err = pg.FinishRemoteAttempt(claim.Attempt, restjobs.StatusSucceeded, evidence)
			} else if err = s.RecordVerificationEvidenceForAttempt(claim.Attempt, evidence); err == nil {
				err = s.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := downloads.save(t.Context(), job, zip); err != nil {
				t.Fatal(err)
			}
			for _, suffix := range []string{"", "/history", "/events", "/download"} {
				check("GET", suffix, want)
			}
			check("GET", "/files?path=index.html", 404)
			res := keyedRequest(h, "GET", "/v1/jobs", "", namedPrincipalToken("bob"), "")
			if res.Code != 200 || strings.Contains(res.Body.String(), job) {
				t.Errorf("reply listed: %d %s", res.Code, res.Body)
			}
			res = keyedRequest(h, "GET", "/v1/threads/"+id+"/entries", "", namedPrincipalToken("alice"), "")
			if res.Code != 200 || !strings.Contains(res.Body.String(), "answer") {
				t.Errorf("discussion: %d %s", res.Code, res.Body)
			}
		})
	}
	t.Run("operator", func(t *testing.T) {
		ticket, _, err := s.CreateTicketAs("op", "alice", restjobs.Ticket{Repository: "widget", Task: "Work"})
		if err != nil {
			t.Fatal(err)
		}
		id := ticket.Thread.ID
		first, err := s.AssignThreadAgentAs(id, "first", "admin", true, restjobs.AgentAutomatic, true)
		if err != nil {
			t.Fatal(err)
		}
		finish := func(job string) {
			t.Helper()
			if _, err := s.ClaimNext(); err != nil {
				t.Fatal(err)
			}
			if err := s.RecordVerificationEvidence(job, restjobs.VerificationEvidence{Changes: []restjobs.ChangedFile{{Path: "index.html", Added: 1}}}); err != nil {
				t.Fatal(err)
			}
			if err := s.Finish(job, restjobs.StatusSucceeded); err != nil {
				t.Fatal(err)
			}
			if err := downloads.save(t.Context(), job, zip); err != nil {
				t.Fatal(err)
			}
		}
		finish(first.Job.ID)
		if _, err := s.AssignThreadOwnerAs(id, "alice", false, "admin"); err != nil {
			t.Fatal(err)
		}
		_, later, _, err := s.AdmitThreadJobAs(id, "again", "admin", restjobs.Request{Repository: "widget", Task: "More"})
		if err != nil {
			t.Fatal(err)
		}
		finish(later.ID)
		if _, err := s.AssignThreadOwnerAs(id, "alice", false, "dana"); err != nil {
			t.Fatal(err)
		}
		for job, want := range map[string]int{first.Job.ID: 200, later.ID: 404} {
			for _, suffix := range []string{"/download", "/files?path=index.html"} {
				res := keyedRequest(h, "GET", "/v1/jobs/"+job+suffix, "", namedPrincipalToken("admin"), "")
				if res.Code != want {
					t.Errorf("%s: %d want %d", suffix, res.Code, want)
				}
			}
		}
	})
}
