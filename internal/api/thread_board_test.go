package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func boardThread(t *testing.T, manager restjobs.Manager, submitter, key string) string {
	t.Helper()
	admitted, _, err := manager.(restjobs.ThreadStore).AdmitThreadAs(key, submitter, restjobs.Request{Repository: "widget", Task: "secret " + key})
	if err != nil {
		t.Fatal(err)
	}
	return admitted.Thread.ID
}

func TestBoardRoutesRejectInvalidBodies(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	id, other := boardThread(t, manager, "alice", "one"), boardThread(t, manager, "alice", "two")
	handler := ownerControlHandler(t, manager)
	before, err := manager.GetThread(id)
	if err != nil {
		t.Fatal(err)
	}
	for route, bodies := range map[string][]string{
		"priority": {`{}`, `{"priority":"soon"}`, `{"priority":"High"}`, `{"priority":3}`, `{"priority":["high"]}`},
		"labels":   {`{}`, `{"labels":null}`, `{"labels":"Design"}`, `{"labels":[null]}`, `{"labels":[""]}`, `{"labels":["a","A"]}`, `{"labels":["a","b","c","d","e","f"]}`, `{"labels":["a\nb"]}`, `{"labels":["` + strings.Repeat("x", 25) + `"]}`},
		"position": {`{}`, `{"above":null,"below":null}`, `{"above":""}`, `{"above":7}`, `{"above":"` + id + `"}`, `{"above":"` + other + `","below":"` + other + `"}`},
	} {
		for _, body := range bodies {
			res := jsonRequest(handler, http.MethodPut, "/v1/threads/"+id+"/"+route, body, namedPrincipalToken("alice"))
			if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), `"invalid_request"`) {
				t.Errorf("%s %s = %d %s, want 400 invalid_request", route, body, res.Code, res.Body.String())
			}
		}
		if res := jsonRequest(handler, http.MethodPut, "/v1/threads/"+id+"/"+route, `{"extra":1}`, namedPrincipalToken("alice")); res.Code != http.StatusBadRequest {
			t.Errorf("%s with an unknown field = %d, want 400", route, res.Code)
		}
	}
	after, err := manager.GetThread(id)
	if err != nil || after.Thread.Priority != "" || after.Thread.Labels != nil || after.Thread.Position != before.Thread.Position {
		t.Fatalf("refused bodies changed the ticket to %+v (err %v)", after.Thread, err)
	}
}

// The submitter, the current owner and an operator may change the board fields; a teammate gets 404.
func TestBoardRoutePermissionsAndAnswers(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	bottom := boardThread(t, manager, "bob", "bobs")
	id, top := boardThread(t, manager, "alice", "one"), boardThread(t, manager, "bob", "top")
	if _, err := manager.AssignThreadOwnerAs(id, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	handler := ownerControlHandler(t, manager)
	for _, route := range []struct{ name, body, want string }{
		{"priority", `{"priority":"urgent"}`, `"priority":"urgent"`},
		{"labels", `{"labels":[" Design ","bug"]}`, `"labels":["Design","bug"]`},
		{"position", `{"above":"` + bottom + `"}`, `"position":`},
	} {
		path := "/v1/threads/" + id + "/" + route.name
		for _, caller := range []string{"bob", "admin"} {
			res := jsonRequest(handler, http.MethodPut, path, route.body, namedPrincipalToken(caller))
			if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), route.want) || !strings.Contains(res.Body.String(), `"id":"`+id+`"`) {
				t.Errorf("%s by %s = %d %s, want 200 with %s", route.name, caller, res.Code, res.Body.String(), route.want)
			}
		}
		if res := jsonRequest(handler, http.MethodPut, path, route.body, namedPrincipalToken("dana")); res.Code != http.StatusNotFound {
			t.Errorf("%s by a teammate = %d %s, want 404", route.name, res.Code, res.Body.String())
		}
	}
	alice := namedPrincipalToken("alice")
	for _, body := range []string{`{"priority":null}`, `{"priority":""}`} {
		if res := jsonRequest(handler, http.MethodPut, "/v1/threads/"+id+"/priority", body, alice); res.Code != http.StatusOK || strings.Contains(res.Body.String(), "priority") {
			t.Errorf("clear with %s = %d %s, want 200 without a priority", body, res.Code, res.Body.String())
		}
	}
	if res := jsonRequest(handler, http.MethodPut, "/v1/threads/"+id+"/labels", `{"labels":[]}`, alice); res.Code != http.StatusOK || strings.Contains(res.Body.String(), "labels") {
		t.Errorf("clear labels = %d %s, want 200 without labels", res.Code, res.Body.String())
	}
	page, err := manager.ListThreads(t.Context(), 0, 0, 10)
	if err != nil || len(page.Threads) != 3 || page.Threads[0].ID != top || page.Threads[1].ID != bottom || page.Threads[2].ID != id {
		t.Fatalf("board after the move=(%+v,%v)", page.Threads, err)
	}
}

// Naming a ticket the caller cannot see gives the same answer as naming one that does not exist, and
// does not move anything.
func TestMoveBesideHiddenTicketIsNotFound(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	hidden, id, own := boardThread(t, manager, "alice", "hidden"), boardThread(t, manager, "bob", "mine"), boardThread(t, manager, "bob", "other")
	retired, _, err := manager.AdmitThreadAs("retired", "alice", restjobs.Request{Repository: "retired", Task: "gone project"})
	if err != nil {
		t.Fatal(err)
	}
	before, _ := manager.GetThread(id)
	handler := ownerControlHandler(t, manager)
	bob := restserver.Principal{ID: "bob", Role: "submitter"}
	dashboard := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPut, "/v1/threads/"+id+"/position", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeAsDashboardSubmitter(response, request, bob)
		return response
	}
	bearer := func(body string) *httptest.ResponseRecorder {
		return jsonRequest(handler, http.MethodPut, "/v1/threads/"+id+"/position", body, namedPrincipalToken("bob"))
	}
	// A bearer client sees only its own tickets. The dashboard also shows the projects it may submit to.
	for name, tc := range map[string]struct {
		send   func(string) *httptest.ResponseRecorder
		hidden string
	}{"bearer client": {bearer, hidden}, "dashboard": {dashboard, retired.Thread.ID}} {
		for _, format := range []string{`{"above":"%s"}`, `{"below":"%s"}`, `{"above":"` + own + `","below":"%s"}`} {
			seen, missing := tc.send(fmt.Sprintf(format, tc.hidden)), tc.send(fmt.Sprintf(format, "missing"))
			if seen.Code != http.StatusNotFound || missing.Code != http.StatusNotFound || seen.Body.String() != missing.Body.String() {
				t.Errorf("%s: move beside hidden %s = %d %s, want the 404 of a missing one %d %s", name, format, seen.Code, seen.Body.String(), missing.Code, missing.Body.String())
			}
		}
	}
	if after, _ := manager.GetThread(id); after.Thread.Position != before.Thread.Position {
		t.Fatal("a refused move changed the position")
	}
	if res := dashboard(`{"above":"` + hidden + `"}`); res.Code != http.StatusOK {
		t.Fatalf("move beside a teammate's ticket on the shared board = %d %s, want 200", res.Code, res.Body.String())
	}
}

// Everyone who sees a ticket sees its board fields, in the list and in the detail, and the order is shared.
func TestBoardFieldsReachEveryView(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	id, plain := boardThread(t, manager, "alice", "one"), boardThread(t, manager, "alice", "two")
	if _, err := manager.SetThreadPriorityAs(id, "alice", false, "low"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.SetThreadLabelsAs(id, "alice", false, []string{"Design"}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.MoveThreadAs(id, "alice", false, "", plain, nil); err != nil {
		t.Fatal(err)
	}
	handler := ownerControlHandler(t, manager)
	handler.config.DashboardOperatorID = "admin"
	type fields struct {
		ID       string          `json:"id"`
		Priority string          `json:"priority"`
		Labels   []string        `json:"labels"`
		Position json.RawMessage `json:"position"`
	}
	check := func(view string, row fields) {
		t.Helper()
		if row.ID != id || row.Priority != "low" || !slices.Equal(row.Labels, []string{"Design"}) || len(row.Position) == 0 {
			t.Errorf("%s = %+v, want low, Design and a position", view, row)
		}
	}
	asDashboard := func(id string) func(string) *httptest.ResponseRecorder {
		return func(path string) *httptest.ResponseRecorder {
			return teammateGet(t, handler, path, restserver.Principal{ID: id, Role: "submitter"})
		}
	}
	asBearer := func(id string) func(string) *httptest.ResponseRecorder {
		return func(path string) *httptest.ResponseRecorder {
			return principalRequest(handler, http.MethodGet, path, "", namedPrincipalToken(id))
		}
	}
	for _, view := range []struct {
		name, list string
		get        func(string) *httptest.ResponseRecorder
	}{
		{"submitter", "/v1/threads", asDashboard("alice")},
		{"teammate", "/v1/threads?scope=project", asDashboard("bob")},
		{"operator", "/v1/threads", func(path string) *httptest.ResponseRecorder {
			response := httptest.NewRecorder()
			handler.ServeAsDashboardOperator(response, httptest.NewRequest(http.MethodGet, path, nil))
			return response
		}},
		{"bearer submitter", "/v1/threads", asBearer("alice")},
		{"bearer operator", "/v1/threads", asBearer("admin")},
	} {
		var list struct{ Threads []fields }
		if err := json.Unmarshal(view.get(view.list).Body.Bytes(), &list); err != nil || len(list.Threads) != 2 {
			t.Fatalf("%s list = %+v (%v)", view.name, list, err)
		}
		check(view.name+" list", list.Threads[0])
		if row := list.Threads[1]; row.Priority != "" || row.Labels != nil || len(row.Position) == 0 {
			t.Errorf("%s plain row = %+v, want only a position", view.name, row)
		}
		var detail struct{ Thread fields }
		response := view.get("/v1/threads/" + id)
		if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil {
			t.Fatal(err)
		}
		check(view.name+" detail", detail.Thread)
	}
}
