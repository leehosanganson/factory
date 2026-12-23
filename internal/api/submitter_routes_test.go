package restapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestSubmitterPostRoutesStayLimitedToCancel(t *testing.T) {
	denied := []string{"/v1/jobs/x/reconcile", "/v1/jobs/x/cancel/extra", "/v1/jobs/x"}
	for _, path := range denied {
		if routeAllowed(submitterToken, path, http.MethodPost) || routeAllowed(dashboardSubmitter, path, http.MethodPost) {
			t.Errorf("submitter POST %s is allowed, want only job cancel", path)
		}
	}
	if !routeAllowed(submitterToken, "/v1/jobs/x/cancel", http.MethodPost) || !routeAllowed(dashboardSubmitter, "/v1/jobs/x/cancel", http.MethodPost) {
		t.Fatal("submitter POST cancel is not allowed")
	}
	handler := newPrincipalTestHandler(t, newTestManager(t, managerConfig(2, 2, 8)),
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
	)
	for _, path := range denied {
		response := httptest.NewRecorder()
		handler.ServeAsDashboardSubmitter(response, httptest.NewRequest(http.MethodPost, path, nil), restserver.Principal{ID: "alice", Role: "submitter"})
		if response.Code != http.StatusNotFound {
			t.Errorf("dashboard submitter POST %s = %d %s, want 404", path, response.Code, response.Body.String())
		}
	}
}
