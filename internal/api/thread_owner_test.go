package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func newOwnerTestHandler(t *testing.T, manager restjobs.Manager, people ...Person) *Handler {
	t.Helper()
	key, err := restserver.LoadAPIKey(writeAPIKey(t, testAPIKey))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, key, Config{
		DashboardOperatorID: "ops",
		MaxRequestBodyBytes: 256,
		MaxTaskBytes:        128,
		RepositoryAliases:   map[string]struct{}{"widget": {}},
		ReadyError:          func(context.Context) error { return nil },
		People:              people,
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

var ownerTestPeople = []Person{
	{ID: "carol", Name: "Carol Chen", Role: "submitter", Enabled: true},
	{ID: "alice", Name: "Alice", Role: "submitter", Enabled: true},
	{ID: "ops", Name: "Ops Lead", Role: "operator", Enabled: true},
	{ID: "bob", Name: "Bob", Role: "submitter", Enabled: true},
	{ID: "gone", Name: "Gone Person", Role: "submitter", Enabled: false},
	{ID: "legacy", Name: "", Role: "submitter", Enabled: true},
}

func TestPeopleListsEnabledSubmittersAndOperatorsSortedByName(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	handler := newOwnerTestHandler(t, manager, ownerTestPeople...)
	want := `{"people":[{"id":"alice","name":"Alice"},{"id":"bob","name":"Bob"},{"id":"carol","name":"Carol Chen"},{"id":"ops","name":"Ops Lead"},{"id":"legacy","name":"legacy"}]}`

	res := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodGet, "/v1/people", nil), restserver.Principal{ID: "alice", Role: "submitter"})
	if res.Code != http.StatusOK || strings.TrimSpace(res.Body.String()) != want {
		t.Fatalf("submitter people = %d %s, want %s", res.Code, res.Body.String(), want)
	}
	for _, forbidden := range []string{"gone", "token", "role", "enabled"} {
		if strings.Contains(res.Body.String(), forbidden) {
			t.Errorf("people list exposes %q: %s", forbidden, res.Body.String())
		}
	}

	res = httptest.NewRecorder()
	handler.ServeAsDashboardOperator(res, httptest.NewRequest(http.MethodGet, "/v1/people", nil))
	if res.Code != http.StatusOK || strings.TrimSpace(res.Body.String()) != want {
		t.Fatalf("operator people = %d %s, want %s", res.Code, res.Body.String(), want)
	}
}

func TestThreadOwnerAssignmentValidatesTargetAndActor(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	created, _, err := manager.AdmitThreadAs("owner-api", "alice", restjobs.Request{Repository: "widget", Task: "owned work"})
	if err != nil {
		t.Fatal(err)
	}
	handler := newOwnerTestHandler(t, manager, ownerTestPeople...)
	path := "/v1/threads/" + created.Thread.ID + "/owner"
	put := func(principal restserver.Principal, body string) *httptest.ResponseRecorder {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeAsDashboardSubmitter(res, req, principal)
		return res
	}
	alice := restserver.Principal{ID: "alice", Role: "submitter"}

	res := put(alice, `{"owner":"bob"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("submitter assigns bob = %d %s", res.Code, res.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil || got["owner"] != "bob" || got["owner_name"] != "Bob" || got["owner_mine"] != false || got["id"] != created.Thread.ID {
		t.Fatalf("assignment response = %s (err %v), want owner bob named Bob, not mine", res.Body.String(), err)
	}
	// alice was the owner before, which is all that may name her.
	if strings.Contains(strings.Replace(res.Body.String(), `"earlier":{"owner":"alice","chosen":true}`, "", 1), "alice") {
		t.Errorf("assignment response exposed the submitter: %s", res.Body.String())
	}

	for _, body := range []string{`{"owner":"nobody"}`, `{"owner":"gone"}`, `{"owner":"  "}`, `{"owner":null}`, `{}`, `{"owner":"bob","extra":1}`, `not json`} {
		if res := put(alice, body); res.Code != http.StatusBadRequest {
			t.Errorf("assign %s = %d %s, want 400", body, res.Code, res.Body.String())
		}
	}
	if res := put(alice, `{"owner":"nobody"}`); !strings.Contains(res.Body.String(), "invalid_owner") {
		t.Errorf("unknown owner body = %s, want invalid_owner", res.Body.String())
	}

	if res := put(restserver.Principal{ID: "carol", Role: "submitter"}, `{"owner":"carol"}`); res.Code != http.StatusNotFound {
		t.Errorf("stranger assignment = %d %s, want 404", res.Code, res.Body.String())
	}
	if res := put(restserver.Principal{ID: "bob", Role: "submitter"}, `{"owner":"bob"}`); res.Code != http.StatusOK {
		t.Errorf("current owner assignment = %d %s, want 200", res.Code, res.Body.String())
	}
	res = put(restserver.Principal{ID: "bob", Role: "submitter"}, `{"owner":""}`)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"earlier":{"owner":"bob","chosen":true}`) || strings.Contains(res.Body.String(), "owner_name") || !strings.Contains(res.Body.String(), `"owner_mine":false`) {
		t.Errorf("current owner clear = %d %s, want 200 with no owner fields", res.Code, res.Body.String())
	}
	if res := put(restserver.Principal{ID: "bob", Role: "submitter"}, `{"owner":"bob"}`); res.Code != http.StatusNotFound {
		t.Errorf("former owner after clear = %d %s, want 404", res.Code, res.Body.String())
	}

	res = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/v1/threads/missing-thread/owner", strings.NewReader(`{"owner":"bob"}`))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeAsDashboardSubmitter(res, req, alice)
	if res.Code != http.StatusNotFound {
		t.Errorf("missing Thread assignment = %d %s, want 404", res.Code, res.Body.String())
	}

	res = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"owner":"ops"}`))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeAsDashboardOperator(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"owner":"ops"`) {
		t.Errorf("operator assignment = %d %s, want owner ops", res.Code, res.Body.String())
	}

	res = httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodGet, path, nil), alice)
	if res.Code == http.StatusOK {
		t.Errorf("GET on the owner route served %d %s", res.Code, res.Body.String())
	}
}

func TestThreadOwnerAssignmentRequiresJSONContentType(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	created, _, err := manager.AdmitThreadAs("owner-type", "alice", restjobs.Request{Repository: "widget", Task: "owned work"})
	if err != nil {
		t.Fatal(err)
	}
	handler := newOwnerTestHandler(t, manager, ownerTestPeople...)
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/v1/threads/"+created.Thread.ID+"/owner", strings.NewReader(`{"owner":"bob"}`))
	req.Header.Set("Content-Type", "text/plain")
	handler.ServeAsDashboardSubmitter(res, req, restserver.Principal{ID: "alice", Role: "submitter"})
	if res.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain assignment = %d %s, want 415", res.Code, res.Body.String())
	}
}

func TestOwnerLabelShowsNameAndMineToOwnerAndOperatorsOnly(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	created, _, err := manager.AdmitThreadAs("owner-label", "alice", restjobs.Request{Repository: "widget", Task: "owned work"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AssignThreadOwnerAs(created.Thread.ID, "alice", false, "carol"); err != nil {
		t.Fatal(err)
	}
	handler := newOwnerTestHandler(t, manager, ownerTestPeople...)

	list := func(path string, principal restserver.Principal) string {
		t.Helper()
		res := httptest.NewRecorder()
		handler.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodGet, path, nil), principal)
		if res.Code != http.StatusOK {
			t.Fatalf("list %s for %s = %d %s", path, principal.ID, res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	if body := list("/v1/threads?scope=project", restserver.Principal{ID: "carol", Role: "submitter"}); !strings.Contains(body, `"owner":"carol","owner_name":"Carol Chen","owner_mine":true`) {
		t.Errorf("new owner's project listing = %s, want owner carol marked mine", body)
	}
	if body := list("/v1/threads", restserver.Principal{ID: "alice", Role: "submitter"}); !strings.Contains(body, `"owner":"carol","owner_name":"Carol Chen","owner_mine":false`) {
		t.Errorf("submitter's listing = %s, want owner carol not marked mine", body)
	}

	res := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(res, httptest.NewRequest(http.MethodGet, "/v1/threads", nil))
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"owner":"carol","owner_name":"Carol Chen"`) {
		t.Errorf("operator listing = %d %s, want owner carol named", res.Code, res.Body.String())
	}
}

func TestTeammateViewNamesOwnerButNeverSubmitter(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	threadID := answeredTeammateThread(t, manager, "alice", "widget", "Public title\nprivate prompt", restjobs.StatusSucceeded)
	if _, err := manager.AssignThreadOwnerAs(threadID, "alice", false, "carol"); err != nil {
		t.Fatal(err)
	}
	handler := newOwnerTestHandler(t, manager, ownerTestPeople...)
	bob := restserver.Principal{ID: "bob", Role: "submitter"}

	detail := teammateGet(t, handler, "/v1/threads/"+threadID, bob).Body.String()
	for _, want := range []string{`"owner":"carol"`, `"owner_name":"Carol Chen"`, `"owner_mine":false`} {
		if !strings.Contains(detail, want) {
			t.Errorf("teammate detail lacks %s: %s", want, detail)
		}
	}
	for _, hidden := range []string{"alice", "submitted_by", "private prompt", "private reply", "private question"} {
		if strings.Contains(detail, hidden) {
			t.Errorf("teammate detail exposes %q: %s", hidden, detail)
		}
	}

	res := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodGet, "/v1/threads?scope=project", nil), bob)
	if res.Code != http.StatusOK {
		t.Fatalf("teammate project listing = %d %s", res.Code, res.Body.String())
	}
	rows := res.Body.String()
	if !strings.Contains(rows, `"owner":"carol","owner_name":"Carol Chen","owner_mine":false`) {
		t.Errorf("teammate listing lacks owner label: %s", rows)
	}
	for _, hidden := range []string{"alice", "submitted_by"} {
		if strings.Contains(rows, hidden) {
			t.Errorf("teammate listing exposes %q: %s", hidden, rows)
		}
	}
}

func TestPersonNameFallsBackToIDWhenUnnamed(t *testing.T) {
	handler := newOwnerTestHandler(t, newTestManager(t, managerConfig(4, 8, 8)), ownerTestPeople...)
	if got := handler.PersonName("legacy"); got != "legacy" {
		t.Errorf("unnamed principal shows %q, want its ID", got)
	}
	if got := handler.PersonName("removed-principal"); got != "removed-principal" {
		t.Errorf("unconfigured owner shows %q, want its ID", got)
	}
}

// After the owner is cleared, a teammate sees neither the submitter nor any
// owner name on the detail or the project listing.
func TestTeammateRowForUnassignedRequestNamesNoOwnerOrSubmitter(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	threadID := answeredTeammateThread(t, manager, "alice", "widget", "Public title\nprivate prompt", restjobs.StatusSucceeded)
	if _, err := manager.AssignThreadOwnerAs(threadID, "alice", false, ""); err != nil {
		t.Fatal(err)
	}
	handler := newOwnerTestHandler(t, manager, ownerTestPeople...)
	bob := restserver.Principal{ID: "bob", Role: "submitter"}

	detail := teammateGet(t, handler, "/v1/threads/"+threadID, bob).Body.String()
	res := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodGet, "/v1/threads?scope=project", nil), bob)
	if res.Code != http.StatusOK {
		t.Fatalf("teammate project listing = %d %s", res.Code, res.Body.String())
	}
	for label, body := range map[string]string{"detail": detail, "listing": res.Body.String()} {
		for _, hidden := range []string{"alice", `"owner":`, "owner_name", "submitted_by"} {
			if strings.Contains(body, hidden) {
				t.Errorf("unassigned teammate %s exposes %q: %s", label, hidden, body)
			}
		}
		if !strings.Contains(body, `"owner_mine":false`) {
			t.Errorf("unassigned teammate %s lacks owner_mine false: %s", label, body)
		}
	}
}

func TestThreadOwnerUndoRestoresThatNobodyHadChosen(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	handler := newOwnerTestHandler(t, manager, ownerTestPeople...)
	created, _, err := manager.CreateTicketAs("owner-undo", "alice", restjobs.Ticket{Repository: "widget", Task: "Undo me"})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Thread.ID
	put := func(body, match string) *httptest.ResponseRecorder {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/v1/threads/"+id+"/owner", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if match != "" {
			req.Header.Set("If-Match", match)
		}
		handler.ServeAsDashboardSubmitter(res, req, restserver.Principal{ID: "alice", Role: "submitter"})
		return res
	}
	change := func(body string) (earlier, match string) {
		t.Helper()
		var saved struct {
			Revision json.Number     `json:"revision"`
			Earlier  json.RawMessage `json:"earlier"`
		}
		res := put(body, "")
		if err := json.Unmarshal(res.Body.Bytes(), &saved); res.Code != http.StatusOK || err != nil || saved.Revision == "" {
			t.Fatalf("%s = %d %s (%v), want a revision", body, res.Code, res.Body.String(), err)
		}
		return string(saved.Earlier), `"` + saved.Revision.String() + `"`
	}

	unchosen, first := change(`{"owner":"bob"}`)
	if unchosen != `{"owner":"","chosen":false}` {
		t.Fatalf("earlier = %s, want that nobody had chosen", unchosen)
	}
	for _, bad := range []struct {
		body, match string
		want        int
	}{
		{unchosen, "", http.StatusPreconditionRequired},
		{unchosen, "1", http.StatusBadRequest},
		{`{"owner":"carol","chosen":true}`, "", http.StatusPreconditionRequired},
		{`{"owner":"bob","chosen":false}`, first, http.StatusBadRequest},
		{unchosen, `"1"`, http.StatusConflict},
	} {
		if res := put(bad.body, bad.match); res.Code != bad.want {
			t.Errorf("%s with If-Match %s = %d %s, want %d", bad.body, bad.match, res.Code, res.Body.String(), bad.want)
		}
	}
	bob, second := change(`{"owner":"carol"}`)
	if bob != `{"owner":"bob","chosen":true}` {
		t.Errorf("earlier = %s, want bob", bob)
	}
	if res := put(unchosen, first); res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "revision_conflict") {
		t.Errorf("undo after another change = %d %s, want 409", res.Code, res.Body.String())
	}
	if res := put(bob, second); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"owner_name":"Bob"`) {
		t.Fatalf("undo to bob = %d %s", res.Code, res.Body.String())
	}

	// Undone to no choice at all: a start then makes alice the owner.
	created, _, err = manager.CreateTicketAs("owner-undo-start", "alice", restjobs.Ticket{Repository: "widget", Task: "Start me"})
	if err != nil {
		t.Fatal(err)
	}
	id = created.Thread.ID
	earlier, match := change(`{"owner":"bob"}`)
	if res := put(earlier, match); res.Code != http.StatusOK || strings.Contains(res.Body.String(), "revision") {
		t.Fatalf("undo = %d %s, want 200 without a revision", res.Code, res.Body.String())
	}
	started, err := manager.AssignThreadAgentAs(id, "", "alice", false, "codex", true)
	if err != nil || started.Thread.Thread.Owner != "alice" {
		t.Fatalf("start after undo = %+v (%v), want alice as owner", started.Thread.Thread, err)
	}
}

// ownerReadFailsOnce answers the first read of a ticket with a passing fault.
type ownerReadFailsOnce struct {
	*restjobs.LocalManager
	failed bool
}

func (m *ownerReadFailsOnce) GetThread(id string) (restjobs.ThreadSnapshot, error) {
	if !m.failed {
		m.failed = true
		return restjobs.ThreadSnapshot{}, errors.New("read failed")
	}
	return m.LocalManager.GetThread(id)
}

func TestThreadOwnerIsNotChangedWhenTheTicketCannotBeRead(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	handler := newOwnerTestHandler(t, &ownerReadFailsOnce{LocalManager: manager}, ownerTestPeople...)
	created, _, err := manager.CreateTicketAs("owner-unread", "alice", restjobs.Ticket{Repository: "widget", Task: "Unread"})
	if err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/v1/threads/"+created.Thread.ID+"/owner", strings.NewReader(`{"owner":"bob"}`))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeAsDashboardOperator(res, req)
	if res.Code < http.StatusInternalServerError {
		t.Errorf("status = %d %s, want a server error: Bob's access to the project was not checked", res.Code, res.Body.String())
	}
	if got, err := manager.GetThread(created.Thread.ID); err != nil || got.Thread.Owner != "" {
		t.Errorf("owner = %q (%v), want nobody", got.Thread.Owner, err)
	}
}
