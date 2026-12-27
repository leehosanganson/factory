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

// filesTicket is a ticket in widget whose first run ended on the computer "one".
type filesTicket struct {
	t      *testing.T
	store  *restjobs.PostgresStore
	h      *Handler
	now    time.Time
	claims int
	thread string
	next   string
}

const bothProjects, bothAgents = `"widget","other"`, `,"ready_agents":["claude","codex"]`

func newFilesTicket(t *testing.T) *filesTicket {
	store, h := newPostgresRemoteWorkerHTTPFixture(t)
	h.config.People = []Person{{ID: "alice", Role: "submitter", Enabled: true}}
	h.config.RepositoryAliases["other"] = struct{}{}
	testChoosableAgents(h, "codex", "claude")
	f := &filesTicket{t: t, store: store, h: h, now: time.Now()}
	h.now = func() time.Time { return f.now }
	ticket, _, err := store.AdmitSessionThreadAs("files", "alice", restjobs.Request{Repository: "widget", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	f.thread = ticket.Thread.ID
	f.takes("one", bothProjects, bothAgents, ticket.Jobs[0].ID)
	return f
}

// follow queues the next run.
func (f *filesTicket) follow(project, agent string) {
	f.t.Helper()
	_, next, _, err := f.store.AdmitThreadJobAs(f.thread, fmt.Sprint("files-next-", f.claims), "alice", restjobs.Request{Repository: project, Task: "next", Agent: agent})
	if err != nil {
		f.t.Fatal(err)
	}
	f.next = next.ID
}

// takes lets a computer ask for a run, and finishes the one it gets.
func (f *filesTicket) takes(worker, projects, more, want string) {
	f.t.Helper()
	f.claims++
	response := remoteRequest(f.h, "/v1/worker/claims", fmt.Sprintf(`{"claim_id":"c%d","worker_id":%q,"boot_id":"boot","repositories":[%s],"thread_sessions":true%s}`, f.claims, worker, projects, more), remoteTestSecret)
	var claimed postgresHTTPWorkerClaim
	if response.Code == http.StatusOK && json.Unmarshal(response.Body.Bytes(), &claimed) == nil {
		if finished := remoteRequest(f.h, "/v1/worker/attempts/"+claimed.Job.ID+"/finish", postgresHTTPFinishBody(claimed), remoteTestSecret); finished.Code != http.StatusOK && finished.Code != http.StatusNoContent {
			f.t.Fatalf("finish = %d %s", finished.Code, finished.Body)
		}
	} else if response.Code != http.StatusNoContent {
		f.t.Fatalf("claim = %d %s", response.Code, response.Body)
	}
	if claimed.Job.ID != want {
		f.t.Fatalf("%s took %q, want %q", worker, claimed.Job.ID, want)
	}
}

func (f *filesTicket) elsewhere() {
	f.t.Helper()
	f.takes("two", bothProjects, bothAgents+`,"sandboxed":true`, "")
}

func (f *filesTicket) says(when, want string) {
	f.t.Helper()
	// The card, the ticket with its run, and the run alone.
	for path, times := range map[string]int{"/v1/threads": 1, "/v1/threads/" + f.thread: 2, "/v1/jobs/" + f.next: 1} {
		if want == "" {
			times = 0
		}
		recorder := httptest.NewRecorder()
		f.h.ServeAsDashboardSubmitter(recorder, httptest.NewRequest(http.MethodGet, path, nil), restserver.Principal{ID: "alice", Role: "submitter"})
		body := recorder.Body.String()
		if strings.Count(body, `"waiting":`) != times || want != "" && strings.Count(body, want) != times {
			f.t.Errorf("%s: %s = %s, want %q", when, path, body, want)
		}
	}
}

const computerAway = "The computer with this ticket's files is not available right now. This starts when it is back. If it is gone for good, make a new ticket."

// A ticket's next run waits for the computer with the ticket's files, and says so when that one cannot take it.
func TestPostgresTicketSaysItWaitsForTheComputerWithItsFiles(t *testing.T) {
	f := newFilesTicket(t)
	f.follow("widget", "codex")
	f.elsewhere()
	f.says("the computer is there", "")
	f.now = f.now.Add(filesWorkerLifetime)
	f.elsewhere()
	f.says("the computer is away", computerAway)
	f.takes("one", bothProjects, `,"ready_agents":["claude"]`, "")
	f.elsewhere()
	f.says("the agent is missing there", "Codex is not available on the computer with this ticket's files. This starts when it is back.")
	f.takes("one", `"other"`, bothAgents, "")
	f.says("the project is missing there", "This project is not available on the computer with this ticket's files. This starts when it is back.")
	if _, err := f.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"alice"}, KnownAliases: []string{"other"}, ChangedBy: "admin"}); err != nil {
		t.Fatal(err)
	}
	f.h.live.access.until = time.Time{}
	f.says("the sandbox is missing there", "This project's runs need the sandbox, which is not available on the computer with this ticket's files. This starts when it is.")
	f.takes("one", bothProjects, bothAgents+`,"sandboxed":true`, f.next)
}

// A computer with a long run asks for no other one. It is still there, and the ticket is simply next.
func TestPostgresTicketDoesNotCallABusyComputerAway(t *testing.T) {
	f := newFilesTicket(t)
	if _, _, err := f.store.AdmitSessionThreadAs("long", "alice", restjobs.Request{Repository: "other", Task: "long"}); err != nil {
		t.Fatal(err)
	}
	response := remoteRequest(f.h, "/v1/worker/claims", `{"claim_id":"long","worker_id":"one","boot_id":"boot","repositories":[`+bothProjects+`],"thread_sessions":true`+bothAgents+`}`, remoteTestSecret)
	var long postgresHTTPWorkerClaim
	if err := json.Unmarshal(response.Body.Bytes(), &long); err != nil || long.Job.ID == "" {
		t.Fatalf("claim = %d %s", response.Code, response.Body)
	}
	beat := func() {
		t.Helper()
		body := fmt.Sprintf(`{"generation":%d,"owner_token":%q,"worker_id":"one","boot_id":"boot"}`, long.Attempt.Generation, long.Attempt.OwnerToken)
		if response := remoteRequest(f.h, "/v1/worker/attempts/"+long.Job.ID+"/heartbeat", body, remoteTestSecret); response.Code != http.StatusOK {
			t.Fatalf("heartbeat = %d %s", response.Code, response.Body)
		}
	}
	f.follow("widget", "codex")
	for range 2 * int(workerIsolationLifetime/filesWorkerLifetime) {
		f.now = f.now.Add(filesWorkerLifetime)
		beat()
		f.elsewhere()
		// The other computer reports its agents, which forgets silent ones.
		f.h.harness.mu.Lock()
		f.h.recordWorkerLocked(harnessReport{WorkerID: "two"}, nil, f.now)
		f.h.harness.mu.Unlock()
		f.says("the computer is busy", "")
	}
	f.now = f.now.Add(filesWorkerLifetime)
	f.elsewhere()
	f.says("the busy computer went silent", computerAway)
}

func TestPostgresTicketSaysNoAgentIsOnTheComputerWithItsFiles(t *testing.T) {
	f := newFilesTicket(t)
	f.follow("widget", "")
	f.takes("one", bothProjects, `,"ready_agents":[]`, "")
	f.elsewhere()
	f.says("no agent is there", "No agent is available on the computer with this ticket's files. This starts when one is back.")
}

// The next run can be in another project than the ticket's first one. The computer is asked about that project.
func TestPostgresTicketWaitsForTheProjectOfItsLatestRun(t *testing.T) {
	f := newFilesTicket(t)
	f.follow("other", "codex")
	f.takes("one", bothProjects, bothAgents, f.next)
	f.follow("other", "codex")
	f.takes("one", `"widget"`, bothAgents, "")
	f.says("the latest run's project is missing there", "This project is not available on the computer with this ticket's files. This starts when it is back.")
}

// The computer with the files can have a new ID, after a restore for example.
func TestPostgresTicketFindsTheComputerUnderItsFormerID(t *testing.T) {
	const renamed = bothAgents + `,"former_worker_ids":["zero","one"]`
	f := newFilesTicket(t)
	f.follow("widget", "codex")

	// While a computer is connected under the ID itself, that one has the files.
	f.takes("new", `"other"`, renamed, "")
	f.says("the computer with the ID is there", "")
	f.takes("new", bothProjects, renamed, "")

	f.now = f.now.Add(filesWorkerLifetime)
	f.elsewhere()
	f.says("no computer has or had the ID", computerAway)
	f.takes("new", `"other"`, renamed, "")
	f.says("the renamed computer has no such project", "This project is not available on the computer with this ticket's files. This starts when it is back.")
	f.takes("new", bothProjects, `,"ready_agents":["claude"],"former_worker_ids":["one"]`, "")
	f.says("the renamed computer has no such agent", "Codex is not available on the computer with this ticket's files. This starts when it is back.")
	f.elsewhere()
	f.takes("new", bothProjects, renamed, f.next)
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
