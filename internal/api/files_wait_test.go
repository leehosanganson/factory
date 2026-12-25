package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// A ticket's next run waits for the computer with the ticket's files, and says so when that one cannot take it.
func TestPostgresTicketSaysItWaitsForTheComputerWithItsFiles(t *testing.T) {
	store, h := newPostgresRemoteWorkerHTTPFixture(t)
	h.config.People = []Person{{ID: "alice", Role: "submitter", Enabled: true}}
	h.config.RepositoryAliases["other"] = struct{}{}
	testChoosableAgents(h, "codex", "claude")
	now := time.Now()
	h.now = func() time.Time { return now }
	claims := 0
	claim := func(worker, projects, more string) string {
		t.Helper()
		claims++
		response := remoteRequest(h, "/v1/worker/claims", fmt.Sprintf(`{"claim_id":"c%d","worker_id":%q,"boot_id":"boot","repositories":[%s],"thread_sessions":true%s}`, claims, worker, projects, more), remoteTestSecret)
		if response.Code == http.StatusNoContent {
			return ""
		}
		var claimed postgresHTTPWorkerClaim
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &claimed) != nil {
			t.Fatalf("claim = %d %s", response.Code, response.Body)
		}
		if finished := remoteRequest(h, "/v1/worker/attempts/"+claimed.Job.ID+"/finish", postgresHTTPFinishBody(claimed), remoteTestSecret); finished.Code != http.StatusOK && finished.Code != http.StatusNoContent {
			t.Fatalf("finish = %d %s", finished.Code, finished.Body)
		}
		return claimed.Job.ID
	}
	const both, ready = `"widget","other"`, `,"ready_agents":["claude","codex"]`
	ticket, _, err := store.AdmitSessionThreadAs("files", "alice", restjobs.Request{Repository: "widget", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if got := claim("one", both, ready); got != ticket.Jobs[0].ID {
		t.Fatalf("the first run went to %q", got)
	}
	_, next, _, err := store.AdmitThreadJobAs(ticket.Thread.ID, "files-next", "alice", restjobs.Request{Repository: "widget", Task: "next", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	says := func(when, want string) {
		t.Helper()
		// The card, the ticket with its run, and the run alone.
		for path, times := range map[string]int{"/v1/threads": 1, "/v1/threads/" + ticket.Thread.ID: 2, "/v1/jobs/" + next.ID: 1} {
			if want == "" {
				times = 0
			}
			recorder := httptest.NewRecorder()
			h.ServeAsDashboardSubmitter(recorder, httptest.NewRequest(http.MethodGet, path, nil), restserver.Principal{ID: "alice", Role: "submitter"})
			body := recorder.Body.String()
			if strings.Count(body, `"waiting":`) != times || want != "" && strings.Count(body, want) != times {
				t.Errorf("%s: %s = %s, want %q", when, path, body, want)
			}
		}
	}
	elsewhere := func() {
		t.Helper()
		if got := claim("two", both, ready+`,"sandboxed":true`); got != "" {
			t.Fatalf("another computer took %q", got)
		}
	}

	elsewhere()
	says("the computer is there", "")
	now = now.Add(filesWorkerLifetime)
	elsewhere()
	says("the computer is away", "The computer with this ticket's files is not available right now. This starts when it is back. If it is gone for good, make a new ticket.")
	if got := claim("one", both, `,"ready_agents":["claude"]`); got != "" {
		t.Fatalf("a computer without the agent took %q", got)
	}
	elsewhere()
	says("the agent is missing there", "Codex is not available on the computer with this ticket's files. This starts when it is back.")
	claim("one", `"other"`, ready)
	says("the project is missing there", "This project is not available on the computer with this ticket's files. This starts when it is back.")
	if _, err := store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"alice"}, KnownAliases: []string{"other"}, ChangedBy: "admin"}); err != nil {
		t.Fatal(err)
	}
	h.live.access.until = time.Time{}
	says("the sandbox is missing there", "This project's runs need the sandbox, which is not available on the computer with this ticket's files. This starts when it is.")
	if got := claim("one", both, ready+`,"sandboxed":true`); got != next.ID {
		t.Fatalf("the computer with the files took %q, want %s", got, next.ID)
	}
}

// A notebook run that failed left nothing, so the next one does not wait. After a result it does.
func TestPostgresNotebookTicketWaitsOnlyForAResult(t *testing.T) {
	store, h := newPostgresRemoteWorkerHTTPFixture(t)
	h.folders.sync(folderSyncRequest{WorkerID: "one", BootID: "boot", Projects: []FolderProject{{Name: "plan", State: "ready", Kind: projectsfolder.NotebookKind, Versioned: true}}})
	request := restjobs.Request{Repository: "plan", Task: "write"}
	ticket, _, err := store.AdmitSessionThreadAs("notebook", "alice", request)
	if err != nil {
		t.Fatal(err)
	}
	for i, test := range []struct {
		ended restjobs.Status
		waits bool
	}{{restjobs.StatusFailed, false}, {restjobs.StatusSucceeded, true}, {restjobs.StatusFailed, true}} {
		claim, err := store.ClaimRemoteAttemptWithFolders(t.Context(), fmt.Sprint("claim-", i), "one", "boot", []string{"widget"},
			restjobs.FolderEligibility{Names: []string{"plan"}, Notebooks: []string{"plan"}}, true, nil, []restjobs.HarnessSelection{{}})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.FinishRemoteAttempt(claim.Attempt, test.ended, restjobs.VerificationEvidence{}); err != nil {
			t.Fatal(err)
		}
		_, next, _, err := store.AdmitThreadJobAs(ticket.Thread.ID, fmt.Sprint("notebook-", i), "alice", request)
		if err != nil {
			t.Fatal(err)
		}
		if got := h.filesWait(next.ID, "", "plan"); (got != "") != test.waits {
			t.Errorf("after a run that %s it says %q, want a reason %v", test.ended, got, test.waits)
		}
	}
}
