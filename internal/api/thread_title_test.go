package restapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// TestThreadTitleIsOwnerOnly proves that a Thread title reaches only the
// principal that submitted the Thread's first Job, in the submitter list, the
// submitter detail, the operator list, and the operator detail.
func TestThreadTitleIsOwnerOnly(t *testing.T) {
	manager := newTestManager(t, managerConfig(8, 16, 16))
	alice, _, err := manager.AdmitThreadAs("title-alice", "alice", restjobs.Request{Repository: "widget", Task: "\n  Alice owned title  \nsecond line"})
	if err != nil {
		t.Fatal(err)
	}
	bob, _, err := manager.AdmitThreadAs("title-bob", "bob", restjobs.Request{Repository: "widget", Task: "bob secret title"})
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
	if strings.Contains(aliceList, "bob secret title") || strings.Contains(aliceList, "operator own title") {
		t.Errorf("submitter list leaked another principal's title: %s", aliceList)
	}

	aliceDetail := serve(submitter("alice"), "/v1/threads/"+alice.Thread.ID)
	if !strings.Contains(aliceDetail, `"title":"Alice owned title"`) {
		t.Errorf("owner detail omitted its title: %s", aliceDetail)
	}

	foreign := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(foreign, httptest.NewRequest(http.MethodGet, "/v1/threads/"+bob.Thread.ID, nil), restserver.Principal{ID: "alice", Role: "submitter"})
	// Same project, so alice may read bob's Thread; the title is withheld because it is the whole task.
	if foreign.Code != http.StatusOK || strings.Contains(foreign.Body.String(), "bob secret title") || strings.Contains(foreign.Body.String(), `"mine":true`) {
		t.Errorf("alice read bob's Thread: status=%d body=%s", foreign.Code, foreign.Body.String())
	}

	bobList := serve(submitter("bob"), "/v1/threads")
	if !strings.Contains(bobList, `"title":"bob secret title"`) || strings.Contains(bobList, "Alice owned title") {
		t.Errorf("bob list title scope is wrong: %s", bobList)
	}

	operatorList := serve(func(w http.ResponseWriter, r *http.Request) { handler.ServeAsDashboardOperator(w, r) }, "/v1/threads")
	if !strings.Contains(operatorList, `"title":"operator own title"`) {
		t.Errorf("operator list omitted the operator's own title: %s", operatorList)
	}
	for _, forbidden := range []string{"Alice owned title", "bob secret title", "second line"} {
		if strings.Contains(operatorList, forbidden) {
			t.Errorf("operator list leaked %q: %s", forbidden, operatorList)
		}
	}

	operatorOther := serve(func(w http.ResponseWriter, r *http.Request) { handler.ServeAsDashboardOperator(w, r) }, "/v1/threads/"+alice.Thread.ID)
	if strings.Contains(operatorOther, "Alice owned title") || strings.Contains(operatorOther, `"title"`) {
		t.Errorf("operator detail of another principal's Thread carried a title: %s", operatorOther)
	}
	operatorOwn := serve(func(w http.ResponseWriter, r *http.Request) { handler.ServeAsDashboardOperator(w, r) }, "/v1/threads/"+operator.Thread.ID)
	if !strings.Contains(operatorOwn, `"title":"operator own title"`) {
		t.Errorf("operator detail omitted its own title: %s", operatorOwn)
	}
}
