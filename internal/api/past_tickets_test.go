package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// unreadProjects is a PostgreSQL store that cannot answer which projects there are.
type unreadProjects struct{ *restjobs.PostgresStore }

func (unreadProjects) StoredProjectGroups(context.Context) (restjobs.ProjectAccessState, []restjobs.ProjectGroup, error) {
	return restjobs.ProjectAccessState{AllOpen: true}, nil, errors.New("the database is away")
}

const pastWorker = handInWorker + `,"past_tickets":true`

// done makes a finished ticket of person without a run.
func (test *handInTest) done(folder, person, task string) string {
	test.Helper()
	ticket, _, err := test.store.CreateTicketAs(fmt.Sprintf("done-%d", time.Now().UnixNano()), person, restjobs.Ticket{Repository: folder, Task: task})
	if err == nil {
		_, err = test.store.CompleteThreadAs(ticket.Thread.ID, person, false)
	}
	if err != nil {
		test.Fatal(err)
	}
	return ticket.Thread.ID
}

func (test *handInTest) end(claim postgresHTTPWorkerClaim) {
	test.Helper()
	body := strings.Replace(postgresHTTPFinishBody(claim), `"checks":[]`, `"reply":"Done.","checks":[]`, 1)
	if r := remoteRequest(test.h, "/v1/worker/attempts/"+claim.Job.ID+"/finish", body, remoteTestSecret); r.Code != http.StatusOK {
		test.Fatalf("finish %d: %s", r.Code, r.Body)
	}
}

// admit starts a run of person and claims it.
func (test *handInTest) admit(person, extra string) (postgresHTTPWorkerClaim, []remotePastTicketDTO) {
	test.Helper()
	if _, _, err := test.store.AdmitSessionThreadAs(fmt.Sprintf("run-%d", time.Now().UnixNano()), person, restjobs.Request{Repository: "widget", Task: "Paint it", Agent: "pi"}); err != nil {
		test.Fatal(err)
	}
	claim, body := test.claimAs(fmt.Sprintf("claim-%d", time.Now().UnixNano()), extra)
	return claim, test.pastTickets(body)
}

func (test *handInTest) pastTickets(body string) []remotePastTicketDTO {
	test.Helper()
	var answer struct {
		PastTickets []remotePastTicketDTO `json:"past_tickets"`
	}
	if err := json.Unmarshal([]byte(body), &answer); err != nil {
		test.Fatal(err)
	}
	return answer.PastTickets
}

func TestPostgresGitHubIssueWithoutRunIsNotInProjectNotes(t *testing.T) {
	test := newHandInTest(t)
	report := restjobs.GitHubIssue{Repository: "octo/widget", Number: 12, Title: "August", Version: "v1", State: "open"}
	ticket, _, err := test.store.CreateTicketAs("import", "alice", restjobs.Ticket{Repository: "widget", Task: "August", GitHub: &report})
	if err != nil {
		t.Fatal(err)
	}
	id := ticket.Thread.ID
	if _, err := test.store.CompleteThreadAs(id, "alice", false); err != nil {
		t.Fatal(err)
	}
	edited := report
	edited.Title, edited.Version = "September", "v2"
	if err := test.store.RefreshGitHubTicket(t.Context(), id, report, edited, "September"); err != nil {
		t.Fatal(err)
	}
	claim, tickets := test.admit("alice", pastWorker)
	if len(tickets) != 0 {
		t.Errorf("claim contains imported ticket without a reviewed run: %+v", tickets)
	}
	test.end(claim)
}

// Everyone of the project reads the title and the answer of a finished ticket. What was asked is for its people and
// administrators, as it is on the ticket itself.
func TestPostgresPastTicketsInTheClaim(t *testing.T) {
	test := newHandInTest(t)
	claim, tickets := test.admit("alice", pastWorker)
	if tickets != nil {
		t.Errorf("a project without finished tickets gives %+v", tickets)
	}
	test.end(claim)
	first := claim.Job
	if _, err := test.store.CompleteThreadAs(first.ThreadID, "alice", false); err != nil {
		t.Fatal(err)
	}
	test.done("plan", "bob", "Choose the paint\n\nThe secret budget")

	titles := func(tickets []remotePastTicketDTO) (list []string) {
		for _, ticket := range tickets {
			list = append(list, ticket.Title+"="+ticket.Request+"="+ticket.Answer)
		}
		return list
	}
	want := func(step string, tickets []remotePastTicketDTO, list ...string) {
		t.Helper()
		if got := titles(tickets); !slices.Equal(got, list) {
			t.Errorf("%s: %q, want %q", step, got, list)
		}
	}
	const bobs = "Choose the paint\n\nThe secret budget"
	claim, tickets = test.admit("alice", pastWorker)
	want("a run of alice", tickets, "Choose the paint==", "Paint it=Paint it=Done.")
	if len(tickets) == 2 && (tickets[0].ID == tickets[1].ID || !strings.HasPrefix(tickets[0].ID, "A-") || tickets[0].Finished.IsZero()) {
		t.Errorf("tickets are %+v, want their IDs and dates", tickets)
	}
	test.end(claim)
	claim, tickets = test.admit("bob", pastWorker)
	want("a run of bob", tickets, "Choose the paint="+bobs+"=", "Paint it==Done.")
	test.end(claim)
	claim, tickets = test.admit("admin", pastWorker)
	want("a run of an administrator", tickets, "Choose the paint="+bobs+"=", "Paint it=Paint it=Done.")
	test.end(claim)
	claim, tickets = test.admit("alice", handInWorker)
	want("a Worker from before past tickets", tickets)
	test.end(claim)

	// The mention is by bob, on the ticket that alice finished, so that one is left out.
	reply := restjobs.AttemptClaim{
		Job: restjobs.Snapshot{ID: remoteTestJobID, Submitter: "alice", CreatedAt: time.Now(), Request: restjobs.Request{Repository: "widget",
			Reply: &restjobs.ReplyRef{ThreadID: first.ThreadID, Agent: "pi", AgentName: "Pi", RequestedBy: "bob"}}},
		Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 1, OwnerToken: remoteTestToken, WorkerID: "http-worker", BootID: "http-boot"},
	}
	test.h.config.RemoteWorkerAPI.Store = &followupClaimStore{claim: reply}
	_, body := test.claim(pastWorker)
	want("a mention by bob", test.pastTickets(body), "Choose the paint="+bobs+"=")
	test.h.config.RemoteWorkerAPI.Store = test.store

	if _, err := test.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "plan", Limited: true, Members: []string{"bob"}, KnownAliases: []string{"widget", "plan"}, ChangedBy: "admin"}); err != nil {
		t.Fatal(err)
	}
	claim, tickets = test.admit("bob", pastWorker)
	want("a folder that is limited now", tickets, "Paint it==Done.")
	test.end(claim)

	// The projects cannot be read: the Worker asks again and then gets the run.
	if _, _, err := test.store.AdmitSessionThreadAs("away", "alice", restjobs.Request{Repository: "widget", Task: "Paint it", Agent: "pi"}); err != nil {
		t.Fatal(err)
	}
	test.h.manager = unreadProjects{test.store}
	ask := `{"claim_id":"claim-1","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"ready_agents":["pi"],"thread_sessions":true` + pastWorker + `}`
	if r := remoteRequest(test.h, "/v1/worker/claims", ask, remoteTestSecret); r.Code != http.StatusServiceUnavailable {
		t.Errorf("projects cannot be read: %d %s", r.Code, r.Body)
	}
	test.h.manager = test.store
	_, body = test.claim(pastWorker)
	want("asked again", test.pastTickets(body), "Paint it=Paint it=Done.")
}

// Of fifty long tickets the newest come, as many as fit in the claim's own part for them.
func TestPostgresPastTicketsFitInTheClaim(t *testing.T) {
	test := newHandInTest(t)
	for n := range restjobs.MaxPastTickets {
		test.done("widget", "alice", fmt.Sprintf("Ticket %d\n", n)+strings.Repeat("<", 1000))
	}
	// "<" takes six bytes in the claim, so not all of them fit.
	_, tickets := test.admit("alice", pastWorker)
	written, err := json.Marshal(tickets)
	if err != nil || len(written) > restjobs.MaxPastTicketsBytes || len(tickets) < 20 || len(tickets) == restjobs.MaxPastTickets || tickets[0].Title != fmt.Sprintf("Ticket %d", restjobs.MaxPastTickets-1) {
		t.Errorf("%d tickets in %d bytes, %v", len(tickets), len(written), err)
	}
}

func TestPastTextIsCutOnAWholeCharacter(t *testing.T) {
	const most = restjobs.MaxPastTicketBytes / 2
	for _, before := range []string{"", "x", "xx"} {
		text := cutPastText(before + strings.Repeat("語", most))
		if len(text) > most || len(text) < most-3 || !utf8.ValidString(text) || !strings.HasSuffix(text, "語\n[The rest is left out.]") {
			t.Errorf("%d bytes end in %q", len(text), text[len(text)-40:])
		}
	}
	if whole := strings.Repeat("x", most); cutPastText(whole) != whole {
		t.Error("a text that fits was cut")
	}
}

// The memory store and SQLite have no list, so the agent works as before.
func TestAStoreWithoutPastTicketsGivesNone(t *testing.T) {
	_, sqlite := newSQLiteWebhookHandler(t, 4096, 2048)
	for _, handler := range []*Handler{noteSourcesHandler(t), sqlite} {
		if tickets, err := handler.pastTickets(t.Context(), restjobs.Snapshot{Request: restjobs.Request{Repository: "widget"}}); err != nil || tickets != nil {
			t.Errorf("%T gives %v, %v", handler.manager, tickets, err)
		}
	}
}
