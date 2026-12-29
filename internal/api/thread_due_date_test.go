package restapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// The due date route takes only a real calendar day; anything else is refused before the store is reached.
func TestDueDateRouteRejectsInvalidDates(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	admitted, _, err := manager.AdmitThreadAs("due-invalid", "alice", restjobs.Request{Repository: "widget", Task: "dated work"})
	if err != nil {
		t.Fatal(err)
	}
	handler := ownerControlHandler(t, manager)
	path := "/v1/threads/" + admitted.Thread.ID + "/due-date"
	bodies := []string{
		`{}`,
		`{"due_date":"2026-02-30"}`,
		`{"due_date":"2026-13-01"}`,
		`{"due_date":"15/12/2026"}`,
		`{"due_date":"2026-1-5"}`,
		`{"due_date":"2026-12-15T00:00:00Z"}`,
		`{"due_date":" 2026-12-15"}`,
		`{"due_date":20261215}`,
		`{"due_date":["2026-12-15"]}`,
		`{"due_date":"2026-12-15","extra":true}`,
		`{"start_date":"2026-12-15"}`,
		`{"due_date":"2026-12-15","start_date":"2026-02-30"}`,
		`{"due_date":"2026-12-15","start_date":20261215}`,
	}
	for _, body := range bodies {
		res := jsonRequest(handler, http.MethodPut, path, body, namedPrincipalToken("alice"))
		if res.Code != http.StatusBadRequest {
			t.Errorf("body %s = %d %s, want 400", body, res.Code, res.Body.String())
		}
	}
	if res := jsonRequest(handler, http.MethodPut, path, `{"due_date":"2026-02-30"}`, namedPrincipalToken("alice")); !strings.Contains(res.Body.String(), `"invalid_request"`) {
		t.Errorf("invalid date error = %s, want invalid_request", res.Body.String())
	}
	snapshot, err := manager.GetThread(admitted.Thread.ID)
	if err != nil || snapshot.Thread.DueDate != "" {
		t.Fatalf("refused bodies changed the due date to %q (err %v)", snapshot.Thread.DueDate, err)
	}
}

// The submitter, the current owner and an operator may set or clear the due date; a teammate may not.
func TestDueDateRoutePermissionsMatchOwnerLabel(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	admitted, _, err := manager.AdmitThreadAs("due-perm", "alice", restjobs.Request{Repository: "widget", Task: "dated work"})
	if err != nil {
		t.Fatal(err)
	}
	handler := ownerControlHandler(t, manager)
	path := "/v1/threads/" + admitted.Thread.ID + "/due-date"

	if res := jsonRequest(handler, http.MethodPut, path, `{"due_date":"2026-12-15"}`, namedPrincipalToken("dana")); res.Code != http.StatusNotFound {
		t.Errorf("teammate sets due date = %d %s, want 404", res.Code, res.Body.String())
	}
	if res := jsonRequest(handler, http.MethodPut, "/v1/threads/"+admitted.Thread.ID+"/owner", `{"owner":"bob"}`, namedPrincipalToken("alice")); res.Code != http.StatusOK {
		t.Fatalf("submitter assigns bob = %d %s", res.Code, res.Body.String())
	}
	res := jsonRequest(handler, http.MethodPut, path, `{"due_date":"2026-12-15"}`, namedPrincipalToken("bob"))
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"due_date":"2026-12-15"`) {
		t.Errorf("owner sets due date = %d %s, want 200 with the date", res.Code, res.Body.String())
	}
	if res := jsonRequest(handler, http.MethodPut, path, `{"due_date":"2027-01-04"}`, namedPrincipalToken("admin")); res.Code != http.StatusOK {
		t.Errorf("operator sets due date = %d %s, want 200", res.Code, res.Body.String())
	}
	if res := jsonRequest(handler, http.MethodPut, path, `{"due_date":"2027-01-04"}`, namedPrincipalToken("dana")); res.Code != http.StatusNotFound {
		t.Errorf("teammate repeats same date = %d %s, want 404", res.Code, res.Body.String())
	}
}

// Null and an empty string both clear the date, and the response then omits it.
func TestDueDateRouteClearsWithNullOrEmpty(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	admitted, _, err := manager.AdmitThreadAs("due-clear", "alice", restjobs.Request{Repository: "widget", Task: "dated work"})
	if err != nil {
		t.Fatal(err)
	}
	handler := ownerControlHandler(t, manager)
	path := "/v1/threads/" + admitted.Thread.ID + "/due-date"
	alice := namedPrincipalToken("alice")
	for _, clearBody := range []string{`{"due_date":null}`, `{"due_date":""}`} {
		if res := jsonRequest(handler, http.MethodPut, path, `{"due_date":"2026-12-15"}`, alice); res.Code != http.StatusOK {
			t.Fatalf("set before %s = %d %s", clearBody, res.Code, res.Body.String())
		}
		res := jsonRequest(handler, http.MethodPut, path, clearBody, alice)
		if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "due_date") {
			t.Errorf("clear %s = %d %s, want 200 without due_date", clearBody, res.Code, res.Body.String())
		}
	}
}

// Both dates are saved together. Without the start_date key the start stays, and it never stands after the due date.
func TestDueDateRouteSetsTheStartDate(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	admitted, _, err := manager.AdmitThreadAs("due-start", "alice", restjobs.Request{Repository: "widget", Task: "dated work"})
	if err != nil {
		t.Fatal(err)
	}
	handler := ownerControlHandler(t, manager)
	id := admitted.Thread.ID
	const after = `{"error":{"code":"invalid_request","message":"The start date must not be after the due date."}}`
	for _, step := range []struct {
		body string
		code int
		want string
	}{
		{`{"due_date":"2026-12-30","start_date":"2026-12-28"}`, 200, `{"id":"` + id + `","due_date":"2026-12-30","start_date":"2026-12-28"}`},
		{`{"due_date":"2026-12-29"}`, 200, `{"id":"` + id + `","due_date":"2026-12-29","start_date":"2026-12-28"}`},
		{`{"due_date":"2026-12-27"}`, 400, after},
		{`{"due_date":"2026-12-29","start_date":"2026-12-30"}`, 400, after},
		{`{"due_date":""}`, 200, `{"id":"` + id + `","start_date":"2026-12-28"}`},
		{`{"due_date":"2026-12-29","start_date":""}`, 200, `{"id":"` + id + `","due_date":"2026-12-29"}`},
	} {
		res := jsonRequest(handler, http.MethodPut, "/v1/threads/"+id+"/due-date", step.body, namedPrincipalToken("alice"))
		if res.Code != step.code || strings.TrimSpace(res.Body.String()) != step.want {
			t.Errorf("%s = %d %s, want %d %s", step.body, res.Code, res.Body.String(), step.code, step.want)
		}
	}
}

// The submitter sees the dates on their request, and a teammate sees it read-only on the project listing and detail, with no submitter.
func TestDueDateProjectsToSubmitterAndTeammateViews(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	threadID := answeredTeammateThread(t, manager, "alice", "widget", "private prompt", restjobs.StatusSucceeded)
	start := "2026-12-14"
	if _, err := manager.AssignThreadDatesAs(threadID, "alice", false, "2026-12-15", &start); err != nil {
		t.Fatal(err)
	}
	handler := newOwnerTestHandler(t, manager, ownerTestPeople...)
	bob := restserver.Principal{ID: "bob", Role: "submitter"}

	detail := teammateGet(t, handler, "/v1/threads/"+threadID, bob).Body.String()
	if !strings.Contains(detail, `"due_date":"2026-12-15","start_date":"2026-12-14"`) {
		t.Errorf("teammate detail lacks due date: %s", detail)
	}
	if !strings.Contains(detail, `"owner":"alice"`) || strings.Contains(detail, `"submitted_by"`) {
		t.Errorf("teammate detail exposes the submitter: %s", detail)
	}

	res := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodGet, "/v1/threads?scope=project", nil), bob)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"due_date":"2026-12-15","start_date":"2026-12-14"`) {
		t.Errorf("teammate project listing = %d %s, want the due date", res.Code, res.Body.String())
	}

	own := teammateGet(t, handler, "/v1/threads/"+threadID, restserver.Principal{ID: "alice", Role: "submitter"}).Body.String()
	if !strings.Contains(own, `"due_date":"2026-12-15","start_date":"2026-12-14"`) {
		t.Errorf("submitter detail lacks due date: %s", own)
	}
}
