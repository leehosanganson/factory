package restapi

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestPersonWorkingAccess(t *testing.T) {
	t.Run("memory", func(t *testing.T) { checkPersonWorkingAccess(t, newTestManager(t, managerConfig(4, 8, 8))) })
	t.Run("sqlite", func(t *testing.T) { checkPersonWorkingAccess(t, openLeakDatabase(t)) })
}
func TestPostgresPersonWorkingAccess(t *testing.T) { checkPersonWorkingAccess(t, openLeakDatabase(t)) }

func checkPersonWorkingAccess(t *testing.T, store interface {
	restjobs.Manager
	restjobs.ThreadStore
	restjobs.ProjectAccessStore
	restjobs.NotificationStore
}) {
	people := append([]Person(nil), ownerTestPeople...)
	h := newOwnerTestHandler(t, store, people...)
	ticket, _, err := store.CreateTicketAs("work", "alice", restjobs.Ticket{Repository: "widget", Task: "Read"})
	if err != nil {
		t.Fatal(err)
	}
	id := ticket.Thread.ID
	path := "/v1/threads/" + id
	ask := func(person, method, url, body string, want int, fields ...string) {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if person == "ops" {
			h.ServeAsDashboardOperator(res, req)
		} else {
			h.ServeAsDashboardSubmitter(res, req, restserver.Principal{ID: person, Role: "submitter"})
		}
		if res.Code != want {
			t.Fatalf("%s %s %s = %d %s; want %d", person, method, url, res.Code, res.Body, want)
		}
		for _, field := range fields {
			if !strings.Contains(res.Body.String(), field) {
				t.Fatalf("missing %s in %s", field, res.Body)
			}
		}
	}
	const yes = `{"working":true}`
	const no = `{"working":false}`
	change := path + "/working"
	for _, bad := range []string{`{}`, `{"working":null}`, `{"working":"true"}`, `{"working":true,"owner":"alice"}`} {
		ask("alice", "PUT", change, bad, 400)
	}
	ask("bob", "PUT", change, yes, 404)
	ask("alice", "PUT", change, yes, 200, `"owner":"alice"`, `"owner_mine":true`)
	ask("alice", "PUT", change, yes, 200)
	ask("ops", "PUT", change, yes, 409, "owned_by_other")
	ask("ops", "PUT", change, no, 200, `"owner":"alice"`)
	ask("alice", "PUT", path+"/owner", `{"owner":"bob"}`, 200)
	ask("alice", "PUT", change, yes, 409, "owned_by_other")
	ask("bob", "PUT", change, yes, 200)
	for _, who := range []string{"alice", "bob", "ops"} {
		for _, url := range []string{path, "/v1/threads"} {
			ask(who, "GET", url, "", 200, `"status":"todo"`, `"state":"working"`, `"started_at":"`)
		}
	}
	ask("carol", "GET", path, "", 200, `"state":"working"`, `"started_at":"`)
	ask("carol", "PUT", change, yes, 409, "owned_by_other")
	ask("carol", "PUT", change, no, 404)
	ask("alice", "GET", "/v1/users/person/bob/work", "", 200, `"working":{"tickets":[{`, `"next":{"tickets":[]`, `"started_at":"`)
	got, err := store.GetThread(id)
	if err != nil {
		t.Fatal(err)
	}
	progress := countGoalProgress([]restjobs.ThreadSnapshot{got}, restserver.Principal{ID: "alice", Role: "submitter"})
	row := goalRequestView(got, restserver.Principal{ID: "alice", Role: "submitter"}, true)
	if progress.InProgress != 1 || progress.Todo != 0 || row.StartedAt == nil || row.State != restjobs.ThreadStateWorking {
		t.Fatalf("goal: %+v %+v", progress, row)
	}
	for who, count := range map[string]int{"alice": 0, "bob": 1} {
		notices, err := store.ListNotificationsForPrincipal(t.Context(), who, restjobs.OpenProjects{All: true}, 0, 10)
		if err != nil || len(notices.Notifications) != count {
			t.Fatalf("%s notices: %+v %v", who, notices, err)
		}
	}
	limited, err := store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"alice"}, KnownAliases: []string{"widget"}, ChangedBy: "ops"})
	if err == nil {
		ask("bob", "PUT", change, no, 404)
		ask("carol", "PUT", change, yes, 404)
		ask("alice", "GET", path, "", 200, `"state":"working"`)
		_, err = store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Revision: limited.Revision, KnownAliases: []string{"widget"}, ChangedBy: "ops"})
		if err != nil {
			t.Fatal(err)
		}
	} else if !errors.Is(err, restjobs.ErrProjectAccessUnsupported) {
		t.Fatal(err)
	}
	for i := range people {
		if people[i].ID == "bob" {
			people[i].Enabled = false
		}
	}
	ask("bob", "PUT", change, yes, 404)
	ask("alice", "PUT", change, no, 200, `"owner":"bob"`)
	ask("alice", "PUT", path+"/owner", `{"owner":""}`, 200)
	ask("ops", "PUT", change, yes, 200, `"owner":"ops"`)
	ask("alice", "PUT", "/v1/threads/missing/working", yes, 404)
	if _, err := store.CompleteThreadAs(id, "ops", true); err != nil {
		t.Fatal(err)
	}
	ask("ops", "PUT", change, yes, 409, "not_plain")
	ask("ops", "PUT", change, no, 409, "not_plain")
}
