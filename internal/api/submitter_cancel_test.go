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

func TestSubmitterCancelIsLimitedToOwnJobs(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	request := restjobs.Request{Repository: "widget", Task: "owner task"}
	running, _, err := manager.AdmitAs("cancel-running", "alice", request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	bobJob, _, err := manager.AdmitAs("cancel-bob", "bob", request)
	if err != nil {
		t.Fatal(err)
	}
	queued, _, err := manager.AdmitAs("cancel-queued", "alice", request)
	if err != nil {
		t.Fatal(err)
	}
	handler := newPrincipalTestHandler(t, manager,
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
	)
	aliceToken, bobToken := namedPrincipalToken("alice"), namedPrincipalToken("bob")
	cancelPath := func(id string) string { return "/v1/jobs/" + id + "/cancel" }

	unknown := principalRequest(handler, http.MethodPost, cancelPath("not-a-job"), "", bobToken)
	for _, probe := range []struct{ id, token string }{{running.ID, bobToken}, {bobJob.ID, aliceToken}} {
		other := principalRequest(handler, http.MethodPost, cancelPath(probe.id), "", probe.token)
		if other.Code != http.StatusNotFound || other.Body.String() != unknown.Body.String() {
			t.Fatalf("non-owner cancel of %s = %d %s, want the same 404 as unknown (%d %s)", probe.id, other.Code, other.Body.String(), unknown.Code, unknown.Body.String())
		}
	}
	if got, err := manager.Get(running.ID); err != nil || got.CancellationRequested {
		t.Fatalf("non-owner cancel mutated running job: %+v err=%v", got, err)
	}
	if got, err := manager.Get(bobJob.ID); err != nil || got.Status != restjobs.StatusQueued {
		t.Fatalf("non-owner cancel mutated bob job: %+v err=%v", got, err)
	}

	queuedCancel := principalRequest(handler, http.MethodPost, cancelPath(queued.ID), "", aliceToken)
	if queuedCancel.Code != http.StatusOK || !strings.Contains(queuedCancel.Body.String(), `"status":"canceled"`) {
		t.Fatalf("owner queued cancel = %d %s, want 200 canceled", queuedCancel.Code, queuedCancel.Body.String())
	}
	if strings.Contains(queuedCancel.Body.String(), "owner task") {
		t.Fatalf("owner cancel response exposed the task: %s", queuedCancel.Body.String())
	}
	assertError(t, principalRequest(handler, http.MethodPost, cancelPath(queued.ID), "", aliceToken), http.StatusConflict, "job_not_cancelable")

	for range 2 {
		response := principalRequest(handler, http.MethodPost, cancelPath(running.ID), "", aliceToken)
		if response.Code != http.StatusAccepted || !strings.Contains(response.Body.String(), `"stopping":true`) {
			t.Fatalf("owner running cancel = %d %s, want 202 with stopping", response.Code, response.Body.String())
		}
	}
	history, err := manager.History(running.ID)
	if err != nil {
		t.Fatal(err)
	}
	cancelEvents := 0
	for _, event := range history.Events {
		if event.Type == "cancel_requested" {
			cancelEvents++
		}
	}
	if cancelEvents != 1 {
		t.Fatalf("repeated owner cancel recorded %d cancel_requested events, want 1", cancelEvents)
	}

	// The browser's dashboard route carries the owner projection that exposes stopping.
	dashboard := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(dashboard, httptest.NewRequest(http.MethodGet, "/v1/jobs/"+running.ID, nil), restserver.Principal{ID: "alice", Role: "submitter"})
	dashboardCancel := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(dashboardCancel, httptest.NewRequest(http.MethodPost, "/v1/jobs/"+running.ID+"/cancel", nil), restserver.Principal{ID: "alice", Role: "submitter"})
	if dashboardCancel.Code != http.StatusAccepted {
		t.Fatalf("dashboard owner cancel = %d %s, want 202", dashboardCancel.Code, dashboardCancel.Body.String())
	}
	var projected struct {
		Stopping bool `json:"stopping"`
	}
	if err := json.Unmarshal(dashboard.Body.Bytes(), &projected); err != nil || dashboard.Code != http.StatusOK || !projected.Stopping {
		t.Fatalf("owner job projection stopping = %+v code=%d body=%s err=%v", projected, dashboard.Code, dashboard.Body.String(), err)
	}
}
