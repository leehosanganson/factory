package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type scheduleAssigneeFixture struct {
	t       *testing.T
	handler *Handler
	store   *restjobs.SQLiteStore
}

func newScheduleAssigneeFixture(t *testing.T) scheduleAssigneeFixture {
	store := openRunNowStore(t)
	people := []Person{{ID: "alice", Name: "Alice Ray", Role: "submitter", Enabled: true}, {ID: "bob", Name: "Bob Lee", Role: "submitter", Enabled: true}}
	handler := newPrincipalTestHandlerWithPeople(t, store, people,
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true},
	)
	testChoosableAgents(handler, "claude")
	return scheduleAssigneeFixture{t, handler, store}
}

func (f scheduleAssigneeFixture) send(method, path, body, key, match string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+namedPrincipalToken("alice"))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	if match != "" {
		r.Header.Set("If-Match", match)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

const scheduleFields = `"cron":"0 9 * * *","repository":"widget","task":"Check inventory"`

func (f scheduleAssigneeFixture) create(key, assignee string) *httptest.ResponseRecorder {
	return f.send(http.MethodPost, "/v1/schedules", `{`+scheduleFields+assignee+`}`, key, "")
}

type scheduleAssigneeBody struct {
	Schedule struct {
		ID            string                    `json:"id"`
		Assignee      restjobs.ScheduleAssignee `json:"assignee"`
		NeedsAssignee bool                      `json:"needs_assignee"`
	} `json:"schedule"`
}

func (f scheduleAssigneeFixture) schedule(w *httptest.ResponseRecorder, status int) scheduleAssigneeBody {
	f.t.Helper()
	var body scheduleAssigneeBody
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &body) != nil {
		f.t.Fatalf("status=%d body=%s, want %d", w.Code, w.Body.String(), status)
	}
	if body.Schedule.ID == "" && json.Unmarshal(w.Body.Bytes(), &body.Schedule) != nil { // GET and PATCH answer with the schedule itself.
		f.t.Fatalf("body=%s", w.Body.String())
	}
	return body
}

const toBob = `,"assignee":{"kind":"person","owner":"bob"}`

func TestScheduleAssigneeOmittedFieldKeepsOlderClientsWorking(t *testing.T) {
	f := newScheduleAssigneeFixture(t)
	if got := f.schedule(f.create("old", ""), http.StatusCreated); got.Schedule.Assignee.Kind != "automatic" {
		t.Fatalf("omitted on create=%+v, want automatic", got.Schedule.Assignee)
	}
	created := f.schedule(f.create("bob", toBob), http.StatusCreated)
	path := "/v1/schedules/" + created.Schedule.ID
	edited := f.schedule(f.send(http.MethodPatch, path, `{"action":"edit",`+scheduleFields+`}`, "", `"1"`), http.StatusOK)
	if edited.Schedule.Assignee.Owner != "bob" {
		t.Fatalf("omitted on edit=%+v, want bob kept", edited.Schedule.Assignee)
	}
	automatic := f.schedule(f.send(http.MethodPatch, path, `{"action":"edit",`+scheduleFields+`,"assignee":{"kind":"automatic"}}`, "", `"2"`), http.StatusOK)
	if automatic.Schedule.Assignee != (restjobs.ScheduleAssignee{Kind: "automatic"}) {
		t.Fatalf("explicit automatic=%+v", automatic.Schedule.Assignee)
	}
}

func TestScheduleAssigneeRefusesUnknownChoices(t *testing.T) {
	f := newScheduleAssigneeFixture(t)
	for _, assignee := range []string{
		`{"kind":"person","owner":"ghost"}`,
		`{"kind":"person"}`,
		`{"kind":"agent","agent":"ghost"}`,
		`{"kind":"agent"}`,
		`{"kind":"agent","agent":"claude","owner":"bob"}`,
		`{"kind":"team"}`,
		`{"kind":"automatic","extra":true}`,
	} {
		if w := f.create("bad", `,"assignee":`+assignee); w.Code != http.StatusBadRequest {
			t.Errorf("%s status=%d body=%s, want 400", assignee, w.Code, w.Body.String())
		}
	}
}

// A teammate's schedule needs no agent. Work for an agent is refused, as a request is.
func TestSchedulePersonWorksWhileNoAgentIsReady(t *testing.T) {
	f := newScheduleAssigneeFixture(t)
	agent := f.schedule(f.create("agent", `,"assignee":{"kind":"agent","agent":"claude"}`), http.StatusCreated)
	f.handler.config.ExecutionReady = func() bool { return false }
	if w := f.create("automatic", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("automatic status=%d body=%s, want 503", w.Code, w.Body.String())
	}
	if w := f.send(http.MethodPost, "/v1/schedules/"+agent.Schedule.ID+"/run", "", "", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("agent run status=%d body=%s, want 503", w.Code, w.Body.String())
	}
	person := f.schedule(f.create("person", toBob), http.StatusCreated)
	path := "/v1/schedules/" + person.Schedule.ID
	w := f.send(http.MethodPost, path+"/run", "", "", "")
	var run scheduleRunResponse
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &run) != nil || run.ThreadID == "" || run.ThreadURL != "/v1/threads/"+run.ThreadID || strings.Contains(w.Body.String(), "job_") {
		t.Fatalf("person run status=%d body=%s, want a ticket and no Job", w.Code, w.Body.String())
	}
	ticket, err := f.store.GetThread(run.ThreadID)
	if err != nil || ticket.Thread.Owner != "bob" || ticket.Thread.Status != restjobs.ThreadStatusTodo {
		t.Fatalf("ticket=%+v err=%v", ticket.Thread, err)
	}
	if history := f.send(http.MethodGet, path+"/runs", "", "", ""); !strings.Contains(history.Body.String(), run.ThreadURL) {
		t.Fatalf("history has no ticket link: %s", history.Body.String())
	}
}

func TestScheduleOfRemovedPersonAsksForAnotherAndCreatesUnassignedTicket(t *testing.T) {
	f := newScheduleAssigneeFixture(t)
	path := "/v1/schedules/" + f.schedule(f.create("bob", toBob), http.StatusCreated).Schedule.ID
	f.handler.config.People = f.handler.config.People[:1]
	if got := f.schedule(f.send(http.MethodGet, path, "", "", ""), http.StatusOK); !got.Schedule.NeedsAssignee {
		t.Fatalf("schedule=%+v, want needs_assignee", got)
	}
	w := f.send(http.MethodPost, path+"/run", "", "", "")
	var run scheduleRunResponse
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &run) != nil {
		t.Fatalf("run status=%d body=%s", w.Code, w.Body.String())
	}
	if ticket, err := f.store.GetThread(run.ThreadID); err != nil || ticket.Thread.Owner != "" {
		t.Fatalf("ticket=%+v err=%v, want no assignee", ticket.Thread, err)
	}
	// The text can still be edited without picking someone new first.
	f.schedule(f.send(http.MethodPatch, path, `{"action":"edit",`+scheduleFields+`}`, "", `"1"`), http.StatusOK)
}

func TestScheduledWorkForAnUnavailableAgentSaysWhyItWaits(t *testing.T) {
	f := newScheduleAssigneeFixture(t)
	f.handler.config.DashboardOperatorID = "alice"
	path := "/v1/schedules/" + f.schedule(f.create("agent", `,"assignee":{"kind":"agent","agent":"claude"}`), http.StatusCreated).Schedule.ID
	if w := f.send(http.MethodPost, path+"/run", "", "", ""); w.Code != http.StatusCreated {
		t.Fatalf("run status=%d body=%s", w.Code, w.Body.String())
	}
	f.handler.harness.agents["claude"].settings.Revision = 1 // Set up, but its check has not passed.
	w := httptest.NewRecorder()
	f.handler.handleDashboardScheduleRuns(w, httptest.NewRequest(http.MethodGet, path+"/runs?limit=5", nil), strings.TrimPrefix(path, "/v1/schedules/"), restserver.Principal{ID: "alice", Role: "operator"})
	if !strings.Contains(w.Body.String(), "is not available right now. This starts when it is back.") {
		t.Fatalf("runs=%s, want the reason", w.Body.String())
	}
}
