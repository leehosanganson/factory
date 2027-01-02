package restapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestNoPublishTicket(t *testing.T) {
	h, m := ticketHandler(t)
	created := createTicket(t, h, "design", `{"repository":"widget","task":"Design","no_publish":true}`)
	check := func(id string) {
		t.Helper()
		job, err := m.Get(id)
		b, _ := json.Marshal(job.Request)
		if err != nil || !strings.Contains(string(b), `"no_publish":true`) {
			t.Fatal("lost choice", err)
		}
	}
	check(created.Thread.JobIDs[0])
	if _, err := m.Cancel(created.Thread.JobIDs[0]); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		task      string
		noPublish bool
	}{{"Design", true}, {"Build", false}} {
		r := keyedRequest(h, "POST", "/v1/threads/"+created.Thread.ID+"/jobs", `{"repository":"widget","task":"`+tc.task+`"}`, namedPrincipalToken("alice"), tc.task)
		if r.Code != 202 {
			t.Fatal(r.Code, r.Body)
		}
		s, err := m.GetThread(created.Thread.ID)
		if err != nil || s.Jobs[len(s.Jobs)-1].Request.NoPublish != tc.noPublish {
			t.Fatal(tc.task, err)
		}
	}
	draft := createTicket(t, h, "later", `{"repository":"widget","task":"Plan","start":false}`)
	path := "/v1/threads/" + draft.Thread.ID + "/agent"
	for _, body := range []string{`{"agent":"codex","checker":"claude","no_publish":true}`, `{"agent":"codex","start":false,"no_publish":true}`} {
		if r := keyedRequest(h, "PUT", path, body, namedPrincipalToken("alice"), "pair"); r.Code != 400 {
			t.Fatal(r.Code)
		}
	}
	body := `{"agent":"codex","no_publish":true}`
	if r := keyedRequest(h, "PUT", path, body, namedPrincipalToken("bob"), "other"); r.Code < 400 {
		t.Fatal("wrong owner started")
	}
	r := keyedRequest(h, "PUT", path, body, namedPrincipalToken("alice"), "start")
	var result agentAssigned
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &result) != nil || result.Job == nil {
		t.Fatal(r.Code, r.Body)
	}
	check(result.Job.ID)
	assignAgent(t, h, draft.Thread.ID, "codex", namedPrincipalToken("alice"), "start", 409)
}

func noPublishClaim(h http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
	req.Header.Set("Factory-No-Publish", "1")
	r := httptest.NewRecorder()
	h.ServeHTTP(r, req)
	return r
}

func TestNoPublishAccessBeforeValidation(t *testing.T) {
	h, _ := ticketHandler(t)
	ticket := createTicket(t, h, "private", `{"repository":"widget","task":"Plan","start":false}`)
	for _, body := range []string{`{"repository":"widget","task":"Plan","no_publish":null}`, `{"repository":"widget","task":"Plan","no_publish":true,"update_of":"first"}`} {
		r := keyedRequest(h, "POST", "/v1/threads/"+ticket.Thread.ID+"/jobs", body, namedPrincipalToken("bob"), "test")
		if r.Code != 404 {
			t.Errorf("expected hidden ticket, got %d: %s", r.Code, r.Body)
		}
	}
}

func TestNoPublishDraftAndNotebook(t *testing.T) {
	h, _ := ticketHandler(t)
	r := keyedRequest(h, "POST", "/v1/threads", `{"repository":"widget","task":"Plan","start":false,"no_publish":true}`, namedPrincipalToken("alice"), "draft")
	if r.Code != 400 || !strings.Contains(r.Body.String(), "no_publish") {
		t.Fatal(r.Code, r.Body)
	}
	h.folders.sync(folderSyncRequest{WorkerID: "http-worker", BootID: "http-boot", Projects: []FolderProject{{Name: "plan", Title: "Plan", State: "ready", Kind: "notebook", Versioned: true}}})
	if !h.noPublishUnavailable(httptest.NewRequest("POST", "/", nil), "plan") {
		t.Fatal("allowed on notes")
	}
}

type checkoutStore struct{ githubClaimStore }

func (s *checkoutStore) Get(string) (restjobs.Snapshot, error) { return s.claim.Job, nil }

type checkoutTransport struct{ t *testing.T }

func (c checkoutTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	_, pass, ok := r.BasicAuth()
	if !ok || pass != githubTestToken || r.Method != "GET" || r.URL.String() != "https://github.com/octo/gadgets.git/info/refs?service=git-upload-pack" {
		c.t.Fatal("unexpected outbound Git request")
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("refs"))}, nil
}

func TestNoPublishConnectedClaim(t *testing.T) {
	fake := newFakeGitHub(t)
	claim := projectClaimFor("gadgets")
	if err := json.Unmarshal([]byte(`{"no_publish":true}`), &claim.Job.Request); err != nil {
		t.Fatal(err)
	}
	claim.Job.Status = restjobs.StatusRunning
	store := &checkoutStore{githubClaimStore{remoteWorkerStoreFake: remoteWorkerStoreFake{claim: claim}}}
	h := newGitHubTestHandlerWith(t, fake.URL, &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}, true)
	connectGitHub(t, h, githubTestToken)
	if addGitHubProject(h, "octo/gadgets").Code != 201 {
		t.Fatal("connect")
	}
	r := noPublishClaim(h, claimBody(true))
	body := r.Body.String()
	if r.Code != 200 || strings.Contains(body, githubTestToken) || strings.Contains(body, `"publication"`) || store.bound.Provider != "" || !strings.Contains(body, `"no_publish":true`) || !strings.Contains(body, `"github_project"`) {
		t.Fatal("expected checkout without write access", r.Code)
	}
	h.github.client.Transport = checkoutTransport{t}
	read := func(service string) int {
		request := httptest.NewRequest("POST", "/v1/worker/attempts/"+remoteTestJobID+"/checkout", nil)
		request.Header.Set("Authorization", "Bearer "+remoteTestSecret)
		request.Header.Set("Factory-Attempt", `{"generation":1,"owner_token":"`+remoteTestToken+`","worker_id":"worker-1","boot_id":"boot-1"}`)
		request.Header.Set("Factory-Repository", "octo/gadgets")
		request.Header.Set("Factory-Git-Read", service)
		res := httptest.NewRecorder()
		h.ServeHTTP(res, request)
		return res.Code
	}
	if read("refs") != 200 || read("git-receive-pack") != 404 {
		t.Fatal("only reads should pass")
	}
	store.cancellationRequested = true
	if read("refs") != 404 {
		t.Fatal("stopped attempt could still fetch")
	}
}

func TestNoPublishApprovalLeavesOpenPR(t *testing.T) {
	f := newGitHubMergeFixture(t)
	if _, _, _, err := f.manager.AdmitThreadJobAs(f.threadID, "design", "alice", restjobs.Request{Repository: "widget", Task: "Design", NoPublish: true}); err != nil {
		t.Fatal(err)
	}
	claim, err := f.manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	f.finish(t, claim.Attempt, restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Plan", Changes: []restjobs.ChangedFile{{Path: "draft", Added: 1}}})
	res := teammateGet(t, f.handler, "/v1/threads/"+f.threadID, alice)
	if !strings.Contains(res.Body.String(), "Changes to 1 project file were not published.") || !strings.Contains(res.Body.String(), `"can_accept":true`) || strings.Contains(res.Body.String(), `"can_merge":true`) {
		t.Fatal("wrong result or approval option", res.Code)
	}
	lines := threadLines(t, res.Body.Bytes())
	if len(lines) != 1 || lines[0].Group != "changed" || lines[0].Kind != "pull_request" || lines[0].Number != 21 || lines[0].State != "open" {
		t.Errorf("lost earlier pull request: %+v", lines)
	}
	if !strings.Contains(res.Body.String(), `"review":{"state":"waiting"`) {
		t.Error("missing live review on the earlier card")
	}
	if r := f.merge(t, alice, true); r.Code != 200 || f.github.puts.Load() != 0 {
		t.Fatal("approval must accept only", r.Code)
	}
}

func (test *handInTest) noPublishRun() (postgresHTTPWorkerClaim, string) {
	test.Helper()
	source, _, err := test.store.AdmitSessionThreadAs("origin", "alice", restjobs.Request{Repository: "widget", Task: "Plan", Agent: "pi", NoPublish: true})
	if err != nil {
		test.Fatal(err)
	}
	body := `{"claim_id":"design","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"ready_agents":["pi"],"thread_sessions":true,"hand_in":true}`
	r := noPublishClaim(test.h, body)
	var claim postgresHTTPWorkerClaim
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &claim) != nil {
		test.Fatal("claim", r.Code)
	}

	return claim, source.Thread.ID
}

func TestPostgresNoPublishHandIn(t *testing.T) {
	test := newHandInTest(t)
	claim, id := test.noPublishRun()
	target, _, err := test.store.CreateTicketAs("existing", "alice", restjobs.Ticket{Repository: "widget", Task: "Existing", Sessions: true})
	if err != nil {
		t.Fatal(err)
	}
	files := []restjobs.HandInFile{give(test.h.ticketAssetID(id), "Product", "Continue @Product"), give(test.h.ticketAssetID(target.Thread.ID), "Product", "Continue"), give("", "Product", "New")}
	answer := test.finished(claim, files...)
	test.restart()
	test.finished(claim, files...)
	all := test.tickets("")
	if len(all) != 3 {
		t.Fatal(answer)
	}
	for _, s := range all {
		want := 1
		if s.Thread.ID == id {
			want = 2
		}
		if len(s.Jobs) != want || !s.Jobs[want-1].Request.NoPublish {
			t.Errorf("%s: expected %d runs with no publication, got %d; %s", s.Thread.Task, want, len(s.Jobs), answer)
		}
		if replies, err := test.store.ThreadReplies(t.Context(), s.Thread.ID); err != nil || len(replies) != 0 {
			t.Errorf("hand-in comment started a mention reply: %v", err)
		}
	}
}

func TestPostgresNoPublishHandInCannotStartCorrection(t *testing.T) {
	test := newHandInTest(t)
	claim, _ := test.noPublishRun()
	target, _, err := test.store.CreateTicketAs("pair", "alice", restjobs.Ticket{Task: "Build", Repository: "widget", Sessions: true, Criteria: []string{"Works"}})
	if err != nil {
		t.Fatal(err)
	}
	id := target.Thread.ID
	pair, err := test.store.StartTicketSteps(id, "start", "alice", false, "builder", "tester")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := test.store.Cancel(pair.Job.ID); err != nil {
		t.Fatal(err)
	}
	answer := test.finished(claim, give(test.h.ticketAssetID(id), "Product", "Try again"))
	after, err := test.store.GetThread(id)
	if err != nil || len(after.Jobs) != 1 || !strings.Contains(answer, "only a person") {
		t.Fatalf("hand-in changed a stopped pair: %s (%v)", answer, err)
	}
}

func TestPostgresNoPublishNotebookHandIn(t *testing.T) {
	for _, home := range []string{"folder", "database"} {
		t.Run(home, func(t *testing.T) {
			test := newHandInTest(t)
			claim, id := test.noPublishRun()
			// A hand-in is confined to the source alias. Change its kind before finish.
			if home == "folder" {
				test.h.folders.sync(folderSyncRequest{WorkerID: "http-worker", BootID: "http-boot", Projects: []FolderProject{{Name: "widget", Title: "Widget", State: "ready", Kind: "notebook", Versioned: true}}})
			} else {
				if err := test.store.CreateNotebook(t.Context(), "widget", "Widget"); err != nil {
					t.Fatal(err)
				}
				test.h.keepNotebooksIn(test.store)
			}
			answer := test.finished(claim, give("", "Product", "Take notes"))
			made := test.tickets(id)
			if len(made) != 1 || len(made[0].Jobs) != 1 || made[0].Jobs[0].Request.NoPublish {
				t.Errorf("notebook must run normally: %s", answer)
			}
		})
	}
}

func TestPostgresNoPublishFinish(t *testing.T) {
	test := newHandInTest(t)
	var req restjobs.Request
	if err := json.Unmarshal([]byte(`{"repository":"widget","task":"Design","agent":"pi","no_publish":true}`), &req); err != nil {
		t.Fatal(err)
	}
	if _, _, err := test.store.AdmitSessionThreadAs("design", "alice", req); err != nil {
		t.Fatal(err)
	}
	body := `{"claim_id":"design","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"ready_agents":["pi"],"thread_sessions":true,"hand_in":true}`
	if r := remoteRequest(test.h, "/v1/worker/claims", body, remoteTestSecret); r.Code != 204 {
		t.Fatal("old worker", r.Code)
	}
	r := noPublishClaim(test.h, body)
	var claim postgresHTTPWorkerClaim
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &claim) != nil {
		t.Fatal("claim", r.Code)
	}
	test.restart()
	path := "/v1/worker/attempts/" + claim.Job.ID + "/finish"
	forged := strings.Replace(postgresHTTPFinishBody(claim), `"status":`, `"publication":{},"status":`, 1)
	if r := remoteRequest(test.h, path, forged, remoteTestSecret); r.Code < 400 {
		t.Fatal("accepted publication")
	}
	for range 2 {
		if code, msg := test.finish(claim, "succeeded", note("Design", "Plan")); code != 200 {
			t.Fatal(code, msg)
		}
	}
}
