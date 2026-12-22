package restapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// Whoever may open a Thread sees its title, in the lists and the detail. The
// rest of the task stays with the people who hold it.
func TestThreadTitleReachesEveryoneWhoMayOpenIt(t *testing.T) {
	manager := newTestManager(t, managerConfig(8, 16, 16))
	alice, _, err := manager.AdmitThreadAs("title-alice", "alice", restjobs.Request{Repository: "widget", Task: "\n  Alice owned title  \nsecond line"})
	if err != nil {
		t.Fatal(err)
	}
	bob, _, err := manager.AdmitThreadAs("title-bob", "bob", restjobs.Request{Repository: "widget", Task: "bob title\nbob secret details"})
	if err != nil {
		t.Fatal(err)
	}
	operator, _, err := manager.AdmitThreadAs("title-operator", "admin", restjobs.Request{Repository: "widget", Task: "operator own title"})
	if err != nil {
		t.Fatal(err)
	}
	handler := newTestHandler(t, manager, nil)
	handler.config.DashboardOperatorID = "admin"

	serve := func(serveFn func(http.ResponseWriter, *http.Request), path string) string {
		t.Helper()
		res := httptest.NewRecorder()
		serveFn(res, httptest.NewRequest(http.MethodGet, path, nil))
		if res.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	submitter := func(id string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			handler.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: id, Role: "submitter"})
		}
	}

	aliceList := serve(submitter("alice"), "/v1/threads")
	if !strings.Contains(aliceList, `"title":"Alice owned title"`) {
		t.Errorf("owner list omitted its title: %s", aliceList)
	}
	if strings.Contains(aliceList, "bob title") || strings.Contains(aliceList, "operator own title") {
		t.Errorf("submitter list leaked another principal's title: %s", aliceList)
	}

	aliceDetail := serve(submitter("alice"), "/v1/threads/"+alice.Thread.ID)
	if !strings.Contains(aliceDetail, `"title":"Alice owned title"`) {
		t.Errorf("owner detail omitted its title: %s", aliceDetail)
	}

	foreign := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(foreign, httptest.NewRequest(http.MethodGet, "/v1/threads/"+bob.Thread.ID, nil), restserver.Principal{ID: "alice", Role: "submitter"})
	// Same project, so alice may read bob's Thread and sees its title only.
	if foreign.Code != http.StatusOK || !strings.Contains(foreign.Body.String(), `"title":"bob title"`) || strings.Contains(foreign.Body.String(), "bob secret details") || strings.Contains(foreign.Body.String(), `"mine":true`) {
		t.Errorf("alice read bob's Thread: status=%d body=%s", foreign.Code, foreign.Body.String())
	}

	bobList := serve(submitter("bob"), "/v1/threads")
	if !strings.Contains(bobList, `"title":"bob title"`) || strings.Contains(bobList, "Alice owned title") {
		t.Errorf("bob list title scope is wrong: %s", bobList)
	}

	operatorList := serve(func(w http.ResponseWriter, r *http.Request) { handler.ServeAsDashboardOperator(w, r) }, "/v1/threads")
	for _, title := range []string{"operator own title", "Alice owned title", "bob title"} {
		if !strings.Contains(operatorList, `"title":"`+title+`"`) {
			t.Errorf("operator list omitted %q: %s", title, operatorList)
		}
	}
	for _, forbidden := range []string{"bob secret details", "second line"} {
		if strings.Contains(operatorList, forbidden) {
			t.Errorf("operator list leaked %q: %s", forbidden, operatorList)
		}
	}

	operatorOther := serve(func(w http.ResponseWriter, r *http.Request) { handler.ServeAsDashboardOperator(w, r) }, "/v1/threads/"+alice.Thread.ID)
	if !strings.Contains(operatorOther, `"title":"Alice owned title"`) || strings.Contains(operatorOther, "second line") {
		t.Errorf("operator detail of another principal's Thread, want its title only: %s", operatorOther)
	}
	operatorOwn := serve(func(w http.ResponseWriter, r *http.Request) { handler.ServeAsDashboardOperator(w, r) }, "/v1/threads/"+operator.Thread.ID)
	if !strings.Contains(operatorOwn, `"title":"operator own title"`) {
		t.Errorf("operator detail omitted its own title: %s", operatorOwn)
	}
}
