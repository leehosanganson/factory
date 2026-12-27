package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// ownerControlHandler serves an operator, the submitter alice, the owner bob and the teammate dana, each with a named token.
func ownerControlHandler(t *testing.T, manager restjobs.Manager) *Handler {
	t.Helper()
	return newPrincipalTestHandlerWithPeople(t, manager, ownerTestPeople,
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "dana", Role: "submitter", Enabled: true},
	)
}

// jsonRequest sends a JSON body as the named principal, through the same routes a client uses.
func jsonRequest(handler http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", "owner-control-"+method+path)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, r)
	return res
}

// The assigned owner reads the request, follows up and completes it, but another person's run stays theirs.
func TestAssignedOwnerWorksTheRequestButNotAnothersRun(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	admitted, _, err := manager.AdmitThreadAs("owner-control", "alice", restjobs.Request{Repository: "widget", Task: "owned work"})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := manager.GetThread(admitted.Thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	jobID := snapshot.Jobs[0].ID
	handler := ownerControlHandler(t, manager)
	threadPath := "/v1/threads/" + admitted.Thread.ID

	if res := jsonRequest(handler, http.MethodPut, threadPath+"/owner", `{"owner":"bob"}`, namedPrincipalToken("alice")); res.Code != http.StatusOK {
		t.Fatalf("submitter assigns bob = %d %s", res.Code, res.Body.String())
	}

	bob := namedPrincipalToken("bob")
	if res := jsonRequest(handler, http.MethodGet, threadPath, ``, bob); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"title":"owned work"`) || strings.Contains(res.Body.String(), `"task":"o`) {
		t.Errorf("assigned owner reads = %d %s, want 200 with the title and without the submitter's run", res.Code, res.Body.String())
	}
	for _, control := range []struct {
		name, method, path, body string
		want                     int
	}{
		{"stop", http.MethodPost, "/v1/jobs/" + jobID + "/cancel", `{}`, http.StatusNotFound},
		{"download", http.MethodGet, "/v1/jobs/" + jobID + "/download", ``, http.StatusNotFound},
		{"follow-up", http.MethodPost, threadPath + "/jobs", `{"repository":"widget","task":"follow up"}`, http.StatusAccepted},
		{"complete", http.MethodPost, threadPath + "/complete", ``, http.StatusOK},
	} {
		if res := jsonRequest(handler, control.method, control.path, control.body, namedPrincipalToken("dana")); res.Code != http.StatusNotFound {
			t.Errorf("unrelated %s = %d %s, want 404", control.name, res.Code, res.Body.String())
		}
		if res := jsonRequest(handler, control.method, control.path, control.body, bob); res.Code != control.want {
			t.Errorf("assigned owner %s = %d %s, want %d", control.name, res.Code, res.Body.String(), control.want)
		}
	}
	snapshot, err = manager.GetThread(admitted.Thread.ID)
	if err != nil || len(snapshot.Jobs) != 2 || snapshot.Jobs[1].Submitter != "bob" || snapshot.Thread.CompletedBy != "bob" {
		t.Errorf("stored Thread = %+v (%v), want bob's follow-up and completion under bob's name", snapshot, err)
	}
}

// The page and the card offer Stop to exactly the people whose stop the server accepts.
func TestStopIsOfferedToThoseWhoMayStop(t *testing.T) {
	t.Run("memory", func(t *testing.T) { testStopOffer(t, newTestManager(t, managerConfig(4, 64, 8))) })
	t.Run("sqlite", func(t *testing.T) { testStopOffer(t, openRunNowStore(t)) })
}

func TestPostgresStopIsOfferedToThoseWhoMayStop(t *testing.T) {
	store, _ := newPostgresRemoteWorkerHTTPFixture(t)
	testStopOffer(t, store)
}

func testStopOffer(t *testing.T, store approvalStore) {
	h := newTestHandler(t, store, nil)
	created, _, err := store.AdmitThreadAs("stop-offer", "alice", restjobs.Request{Repository: "local", Task: "Tidy the notes"})
	if err != nil {
		t.Fatal(err)
	}
	id, jobID := created.Thread.ID, created.Jobs[0].ID
	if _, err := store.AssignThreadOwnerAs(id, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	runs := 1
	offered := func(who string) (page, card, listed bool) {
		t.Helper()
		caller := restserver.Principal{ID: who, Role: "submitter"}
		var detail struct {
			Thread struct {
				CanStop bool `json:"can_stop"`
			} `json:"thread"`
			Jobs []struct {
				CanStop bool `json:"can_stop"`
			} `json:"jobs"`
		}
		res := teammateGet(t, h, "/v1/threads/"+id, caller)
		if err := json.Unmarshal(res.Body.Bytes(), &detail); err != nil || res.Code != http.StatusOK || len(detail.Jobs) != runs {
			t.Fatalf("%s reads the request = %d %s (%v)", who, res.Code, res.Body.String(), err)
		}
		list := teammateGet(t, h, "/v1/threads", caller)
		return detail.Jobs[runs-1].CanStop, detail.Thread.CanStop, strings.Contains(list.Body.String(), `"can_stop":true`)
	}
	if page, card, listed := offered("alice"); !page || !card || !listed {
		t.Errorf("alice started the run: page %v, card %v, list %v, want all true", page, card, listed)
	}
	if page, card, listed := offered("bob"); page || card || listed {
		t.Errorf("bob did not start the run: page %v, card %v, list %v, want all false", page, card, listed)
	}
	stop := func(who, job string) int {
		t.Helper()
		res := httptest.NewRecorder()
		h.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodPost, "/v1/jobs/"+job+"/cancel", nil), restserver.Principal{ID: who, Role: "submitter"})
		return res.Code
	}
	if code := stop("bob", jobID); code != http.StatusNotFound {
		t.Errorf("bob stops alice's run = %d, want 404", code)
	}
	if code := stop("alice", jobID); code != http.StatusOK {
		t.Fatalf("alice stops the queued run = %d, want 200", code)
	}
	if page, card, listed := offered("alice"); page || card || listed {
		t.Errorf("the run ended: page %v, card %v, list %v, want all false", page, card, listed)
	}
	_, next, _, err := store.AdmitThreadJobAs(id, "stop-offer-next", "bob", restjobs.Request{Repository: "local", Task: "Tidy the links"})
	if err != nil {
		t.Fatal(err)
	}
	runs = 2
	for _, who := range []string{"alice", "bob"} {
		if page, card, listed := offered(who); !page || !card || !listed {
			t.Errorf("%s may stop bob's run: page %v, card %v, list %v, want all true", who, page, card, listed)
		}
	}
	// An operator holds no ticket by role, so the ticket offers no Stop, but cancels any Job.
	h.config.DashboardOperatorID = "admin"
	operator := func(method, path string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		h.ServeAsDashboardOperator(res, httptest.NewRequest(method, path, nil))
		return res
	}
	if res := operator(http.MethodGet, "/v1/threads/"+id); res.Code != http.StatusOK || strings.Contains(res.Body.String(), `"can_stop"`) {
		t.Errorf("operator reads the ticket = %d %s, want no can_stop", res.Code, res.Body.String())
	}
	if res := operator(http.MethodPost, "/v1/jobs/"+next.ID+"/cancel"); res.Code != http.StatusOK {
		t.Errorf("operator stops bob's run = %d %s, want 200", res.Code, res.Body.String())
	}
	// Their own ticket offers it as anyone's does.
	own, _, err := store.AdmitThreadAs("stop-offer-operator", "admin", restjobs.Request{Repository: "local", Task: "Tidy the shed"})
	if err != nil {
		t.Fatal(err)
	}
	if res := operator(http.MethodGet, "/v1/threads/"+own.Thread.ID); res.Code != http.StatusOK || strings.Count(res.Body.String(), `"can_stop":true`) != 2 {
		t.Errorf("operator reads their own ticket = %d %s, want can_stop on the ticket and its run", res.Code, res.Body.String())
	}
	if res := operator(http.MethodGet, "/v1/threads?limit=50"); strings.Count(res.Body.String(), `"can_stop":true`) != 1 {
		t.Errorf("operator lists tickets = %d %s, want can_stop on their own only", res.Code, res.Body.String())
	}
}

func TestOwnerAssignmentRejectsOversizedBody(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	created, _, err := manager.AdmitThreadAs("owner-size", "alice", restjobs.Request{Repository: "widget", Task: "owned work"})
	if err != nil {
		t.Fatal(err)
	}
	handler := newOwnerTestHandler(t, manager, ownerTestPeople...)
	body := `{"owner":"` + strings.Repeat("a", 512) + `"}`
	req := httptest.NewRequest(http.MethodPut, "/v1/threads/"+created.Thread.ID+"/owner", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(res, req, restserver.Principal{ID: "alice", Role: "submitter"})
	if res.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized owner body = %d %s, want 413", res.Code, res.Body.String())
	}
}

func TestPeopleAndOwnerRoutesThroughKeyAuthSubmitterRoutes(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	admitted, _, err := manager.AdmitThreadAs("owner-key", "alice", restjobs.Request{Repository: "widget", Task: "owned work"})
	if err != nil {
		t.Fatal(err)
	}
	handler := ownerControlHandler(t, manager)

	people := jsonRequest(handler, http.MethodGet, "/v1/people", ``, namedPrincipalToken("alice"))
	if people.Code != http.StatusOK || !strings.Contains(people.Body.String(), `"id":"bob"`) {
		t.Errorf("submitter people = %d %s, want 200 with bob", people.Code, people.Body.String())
	}
	assign := jsonRequest(handler, http.MethodPut, "/v1/threads/"+admitted.Thread.ID+"/owner", `{"owner":"bob"}`, namedPrincipalToken("alice"))
	if assign.Code != http.StatusOK || !strings.Contains(assign.Body.String(), `"owner":"bob"`) {
		t.Errorf("submitter owner route = %d %s, want owner bob", assign.Code, assign.Body.String())
	}
	if res := jsonRequest(handler, http.MethodPut, "/v1/threads/"+admitted.Thread.ID+"/owner", `{"owner":"carol"}`, namedPrincipalToken("dana")); res.Code != http.StatusNotFound {
		t.Errorf("teammate owner route = %d %s, want 404", res.Code, res.Body.String())
	}
}

// The digest shows the owner label the board shows: the name for an assigned request, and no owner for an unassigned one.
func TestDigestOwnerLabelFollowsBoardProjection(t *testing.T) {
	handler := &Handler{config: Config{People: []Person{{ID: "bob", Name: "Bob Lee", Role: "submitter", Enabled: true}}}}
	inWeek := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	summaries := []restjobs.ThreadSummary{
		{ID: "assigned", Status: restjobs.ThreadStatusDone, Submitter: "alice", Owner: "bob", Title: "Assigned work", CreatedAt: inWeek, UpdatedAt: inWeek},
		{ID: "unassigned", Status: restjobs.ThreadStatusDone, Submitter: "alice", Title: "Unassigned work", CreatedAt: inWeek, UpdatedAt: inWeek},
	}
	digest, err := buildDigest(restserver.Principal{ID: "alice", Role: "submitter"}, digestTestWindow(t), summaries, nil, handler.threadOwner, digestAllOpen, digestSnapshotFor(nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(digest.Review) != 2 {
		t.Fatalf("review items = %+v, want 2", digest.Review)
	}
	assigned, unassigned := digest.Review[0], digest.Review[1]
	if assigned.Owner != "bob" || assigned.OwnerName != "Bob Lee" || assigned.OwnerMine {
		t.Errorf("assigned item owner = %+v, want bob named Bob Lee, not mine", assigned.threadOwnerFields)
	}
	if unassigned.Owner != "" || unassigned.OwnerName != "" || unassigned.OwnerMine {
		t.Errorf("unassigned item owner = %+v, want none", unassigned.threadOwnerFields)
	}
	body, err := json.Marshal(digest)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), `"owner":""`) || strings.Count(string(body), `"owner_mine":false`) != 2 || !strings.Contains(string(body), `"owner_name":"Bob Lee"`) {
		t.Errorf("digest JSON owner fields = %s", body)
	}
}
