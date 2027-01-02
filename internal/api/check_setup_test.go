package restapi

import (
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestCheckSetupRejectsUnsafeWorkerEvidence(t *testing.T) {
	for _, fields := range []string{
		`"setup":{"program":"/private/path","environment":"host"}`,
		`"setup":{"program":"cmp","environment":"sandbox","worker_id":"other"}`,
		`"setup":{"program":"go","environment":"host","installed":"1.26.12","minimum":"1.26.11"}`,
		`"setup":{"program":"go","environment":"host","installed":"1.26.11"}`,
		`"setup":{"program":"cmp","environment":"/private/path"}`,
		`"confirmed":[{"program":"cmp","environment":"host"}]`,
	} {
		response, _ := finishWithChecks(t, `[{"name":"tests","outcome":"failed",`+fields+`}]`)
		if response.Code != 400 {
			t.Errorf("accepted %s: %d", fields, response.Code)
		}
	}
}

func TestPostgresCheckSetupFromWorkerToTicketAndCompute(t *testing.T) {
	store, handler := newPostgresRemoteWorkerHTTPFixture(t)
	ticket, _, err := store.AdmitThreadAs("setup-ticket", "admin", restjobs.Request{Repository: "widget", Task: "Check this"})
	if err != nil {
		t.Fatal(err)
	}
	claim := claimPostgresHTTPWorkerJob(t, handler, "claim-setup")
	body := strings.Replace(postgresHTTPFinishBody(claim), `"checks":[]`, `"checks":[{"name":"tests","outcome":"failed","output":"private log","description":"private command","setup":{"program":"cmp","environment":"sandbox"}}]`, 1)
	if response := remoteRequest(handler, "/v1/worker/attempts/"+claim.Job.ID+"/finish", body, remoteTestSecret); response.Code != 200 {
		t.Fatalf("finish: %d %s", response.Code, response.Body)
	}
	handler = newPostgresRemoteWorkerHandler(t, store)
	handler.config.DashboardOperatorID = "admin"
	handler.config.HarnessSettingsFile = t.TempDir() + "/settings.json"
	if got := computeOf(t, handler)["http-worker"]; got.Online || len(got.ProjectChecks) != 1 || got.ProjectChecks[0].Program != "cmp" {
		t.Fatalf("offline computer: %+v", got)
	}
	path := "/v1/threads/" + ticket.Thread.ID
	for _, name := range []string{"Spruce", "Birch"} {
		changeCompute(t, handler, 200, "PATCH", "http-worker", `{"name":"`+name+`"}`, `"project_checks"`)
		admin := asAdmin(handler, "GET", path, "").Body.String()
		if !strings.Contains(admin, `"worker_id":"http-worker"`) || !strings.Contains(admin, `"worker_name":"`+name+`"`) || !strings.Contains(admin, "private log") {
			t.Errorf("owner: %s", admin)
		}
		peer := teammateGet(t, handler, path, restserver.Principal{ID: "alice", Role: "submitter"}).Body.String()
		if strings.Contains(peer, "http-worker") || strings.Contains(peer, "private command") || !strings.Contains(peer, `"worker_name":"`+name+`"`) {
			t.Errorf("teammate: %s", peer)
		}
	}
	if strings.Contains(asAdmin(handler, "GET", "/v1/compute", "").Body.String(), "private") {
		t.Error("Compute leaked ticket data")
	}
	changeCompute(t, handler, 204, "DELETE", "http-worker", "", "")
	if _, exists := computeOf(t, handler)["http-worker"]; exists {
		t.Error("project checks restored a forgotten computer")
	}
}
