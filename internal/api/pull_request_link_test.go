package restapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// The owner's dashboard link to a published pull request appears only after
// success, and never for an operator looking at another principal's Thread.
func TestDashboardPullRequestLinkIsOwnerOnlyAndSuccessOnly(t *testing.T) {
	const link = "https://github.com/example/widget/pull/9"
	finished := func(t *testing.T, status restjobs.Status) (*restjobs.LocalManager, string) {
		t.Helper()
		manager := newTestManager(t, managerConfig(4, 8, 8))
		created, _, err := manager.AdmitThreadAs("pr-link-"+string(status), "alice", restjobs.Request{Repository: "widget", Task: "alice task"})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := manager.ClaimNextAttemptForWorker("worker", "boot")
		if err != nil {
			t.Fatal(err)
		}
		if err := manager.RecordProviderOutcomeForAttempt(claim.Attempt, restjobs.ProviderOutcome{
			Provider: "github", Repository: "example/widget", Number: 9, URL: link, Branch: "factory/branch", Commit: "abc123", State: "open",
		}); err != nil {
			t.Fatal(err)
		}
		if err := manager.FinishAttempt(claim.Attempt, status); err != nil {
			t.Fatal(err)
		}
		return manager, created.Thread.ID
	}
	view := func(t *testing.T, manager *restjobs.LocalManager, threadID string, principal *restserver.Principal) string {
		t.Helper()
		handler := newTestHandler(t, manager, nil)
		handler.config.DashboardOperatorID = "admin"
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/threads/"+threadID, nil)
		if principal == nil {
			handler.ServeAsDashboardOperator(res, req)
		} else {
			handler.ServeAsDashboardSubmitter(res, req, *principal)
		}
		if res.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	alice := &restserver.Principal{ID: "alice", Role: "submitter"}

	manager, threadID := finished(t, restjobs.StatusSucceeded)
	if body := view(t, manager, threadID, alice); !strings.Contains(body, `"pull_request":{"url":"`+link+`","number":9}`) {
		t.Errorf("owner of a succeeded Job did not get its pull request link: %s", body)
	}
	if body := view(t, manager, threadID, nil); strings.Contains(body, "pull_request") || strings.Contains(body, link) {
		t.Errorf("operator saw another principal's pull request link: %s", body)
	}

	manager, threadID = finished(t, restjobs.StatusFailed)
	if body := view(t, manager, threadID, alice); strings.Contains(body, "pull_request") || strings.Contains(body, link) {
		t.Errorf("owner of a failed Job got a pull request link: %s", body)
	}
}
