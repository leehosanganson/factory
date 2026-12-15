package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const folderTestJobID = "0f8fad5b-d9cb-469f-a165-f81d4fae7dec"

// folderOperatorHandler is a handler whose dashboard operator and submitter are
// both configured, with the folder registry on a clock the test controls.
func folderOperatorHandler(t *testing.T, clock *time.Time) *Handler {
	t.Helper()
	manager := newTestManager(t, restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 10, MaxEventsPerJob: 10, MaxTaskBytes: 128})
	handler := newPrincipalTestHandler(t, manager,
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true})
	handler.config.DashboardOperatorID = "admin"
	if clock != nil {
		handler.folders = newFolderRegistry(func() time.Time { return *clock })
	}
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "site", State: "ready"},
		{Name: "plain", State: string(projectsfolder.StateNeedsSetup)},
	}})
	return handler
}

func operatorRequest(handler *Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(response, req)
	return response
}

func TestFolderDashboardRoutesServeTheOperator(t *testing.T) {
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	handler := folderOperatorHandler(t, &clock)

	list := operatorRequest(handler, http.MethodGet, "/v1/folder/projects", "")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"name":"site"`) {
		t.Fatalf("list status=%d body=%s", list.Code, list.Body.String())
	}
	if bad := operatorRequest(handler, http.MethodGet, "/v1/folder/projects?x=1", ""); bad.Code != http.StatusBadRequest {
		t.Fatalf("query string status=%d, want 400", bad.Code)
	}
	if refresh := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/refresh", ""); refresh.Code != http.StatusAccepted {
		t.Fatalf("refresh status=%d, want 202", refresh.Code)
	}

	if bad := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/new", `{"name":"Not Valid"}`); bad.Code != http.StatusBadRequest {
		t.Fatalf("bad new name status=%d, want 400", bad.Code)
	}
	if bad := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/new", `{"name":`); bad.Code != http.StatusBadRequest {
		t.Fatalf("malformed new body status=%d, want 400", bad.Code)
	}

	created := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/new", `{"name":"fresh"}`)
	if created.Code != http.StatusAccepted {
		t.Fatalf("new status=%d body=%s, want 202", created.Code, created.Body.String())
	}
	var action folderAction
	if err := json.Unmarshal(created.Body.Bytes(), &action); err != nil {
		t.Fatal(err)
	}
	if got := operatorRequest(handler, http.MethodGet, "/v1/folder/actions/"+action.ID, ""); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"status":"queued"`) {
		t.Fatalf("action status=%d body=%s, want queued", got.Code, got.Body.String())
	}
	if busy := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/new", `{"name":"another"}`); busy.Code != http.StatusConflict {
		t.Fatalf("second action while one waits status=%d, want 409", busy.Code)
	}
	if missing := operatorRequest(handler, http.MethodGet, "/v1/folder/actions/"+strings.Repeat("0", 32), ""); missing.Code != http.StatusNotFound {
		t.Fatalf("unknown action status=%d, want 404", missing.Code)
	}
	if malformed := operatorRequest(handler, http.MethodGet, "/v1/folder/actions/not-an-id", ""); malformed.Code != http.StatusNotFound {
		t.Fatalf("malformed action id status=%d, want 404", malformed.Code)
	}
}

func TestFolderProjectActionsCheckStateAndInput(t *testing.T) {
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	handler := folderOperatorHandler(t, &clock)

	if setup := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/plain/setup", ""); setup.Code != http.StatusAccepted {
		t.Fatalf("setup on a project that needs it status=%d, want 202", setup.Code)
	}
	clock = clock.Add(folderActionTimeout + time.Second)
	handler.folders.expireLocked(clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "site", State: "ready"},
		{Name: "plain", State: string(projectsfolder.StateNeedsSetup)},
	}})
	if setupReady := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/site/setup", ""); setupReady.Code != http.StatusConflict {
		t.Fatalf("setup on a ready project status=%d, want 409", setupReady.Code)
	}
	if applyBadID := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/site/apply", `{"job_id":"nope"}`); applyBadID.Code != http.StatusBadRequest {
		t.Fatalf("apply with a bad job id status=%d, want 400", applyBadID.Code)
	}
	if applyMissing := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/ghost/apply", `{"job_id":"`+folderTestJobID+`"}`); applyMissing.Code != http.StatusNotFound {
		t.Fatalf("apply on an unknown project status=%d, want 404", applyMissing.Code)
	}
	if applyPlain := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/plain/undo", `{"job_id":"`+folderTestJobID+`"}`); applyPlain.Code != http.StatusConflict {
		t.Fatalf("undo on a project that is not ready status=%d, want 409", applyPlain.Code)
	}
	if apply := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/site/apply", `{"job_id":"`+folderTestJobID+`"}`); apply.Code != http.StatusAccepted {
		t.Fatalf("apply on a ready project status=%d body=%s, want 202", apply.Code, apply.Body.String())
	}
	if unknown := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/site/rename", ""); unknown.Code != http.StatusNotFound {
		t.Fatalf("unknown verb status=%d, want 404", unknown.Code)
	}
	if nested := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/site/a/b", ""); nested.Code != http.StatusNotFound {
		t.Fatalf("nested path status=%d, want 404", nested.Code)
	}
}

// Non-notebook folder routes are operator-only: a submitter, or a caller with no dashboard
// operator, gets the same not-found answer as an unknown path.
func TestFolderRoutesAreHiddenFromSubmittersAndUnconfiguredOperators(t *testing.T) {
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	handler := folderOperatorHandler(t, &clock)

	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/folder/projects"},
		{http.MethodPost, "/v1/folder/projects/refresh"},
		{http.MethodPost, "/v1/folder/projects/new"},
		{http.MethodPost, "/v1/folder/projects/site/undo"},
		{http.MethodGet, "/v1/folder/actions/" + strings.Repeat("a", 32)},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"name":"x","job_id":"`+folderTestJobID+`"}`))
		response := httptest.NewRecorder()
		handler.ServeAsDashboardSubmitter(response, req, restserver.Principal{ID: "alice", Role: "submitter"})
		if response.Code != http.StatusNotFound {
			t.Errorf("submitter %s %s status=%d, want 404", tc.method, tc.path, response.Code)
		}
	}

	handler.config.DashboardOperatorID = ""
	if response := operatorRequest(handler, http.MethodGet, "/v1/folder/projects", ""); response.Code != http.StatusNotFound {
		t.Fatalf("unconfigured operator status=%d, want 404", response.Code)
	}
}

// An action the Controller never handed to the Worker expires on the Controller's own
// clock, so a stale project action fails and no longer blocks the next one.
func TestFolderActionExpiresOnServerClockWithoutPolling(t *testing.T) {
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	handler := folderOperatorHandler(t, &clock)

	created := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/new", `{"name":"fresh"}`)
	var action folderAction
	if err := json.Unmarshal(created.Body.Bytes(), &action); err != nil || created.Code != http.StatusAccepted {
		t.Fatalf("new status=%d body=%s", created.Code, created.Body.String())
	}

	clock = clock.Add(folderActionExpiry + time.Second)
	expired, _ := handler.folders.action(action.ID)
	if expired.Status != "failed" || expired.Message != folderActionExpired {
		t.Fatalf("expired action = %+v, want failed with the plain message", expired)
	}
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "site", State: "ready"}}})
	if next := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/new", `{"name":"after"}`); next.Code != http.StatusAccepted {
		t.Fatalf("expired action still blocks a new one: status=%d", next.Code)
	}
}

func TestFolderSyncDoesNotDeliverAnActionOlderThanTheExpiry(t *testing.T) {
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	registry := newFolderRegistry(func() time.Time { return clock })
	registry.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one"})
	action, ok := registry.queue("setup", "site", "")
	if !ok {
		t.Fatal("action refused")
	}

	clock = clock.Add(folderActionExpiry + time.Second)
	response := registry.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one"})
	if len(response.Actions) != 0 {
		t.Fatalf("a stale action was handed to the Worker: %+v", response.Actions)
	}
	if got, _ := registry.action(action.ID); got.Status != "failed" || got.Message != folderActionExpired {
		t.Fatalf("stale action = %+v, want failed as expired", got)
	}
}

func TestFolderSyncReportsHowLongAnActionWaited(t *testing.T) {
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	registry := newFolderRegistry(func() time.Time { return clock })
	registry.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one"})
	action, _ := registry.queue("setup", "site", "")

	clock = clock.Add(5 * time.Second)
	response := registry.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one"})
	if len(response.Actions) != 1 || response.Actions[0].ID != action.ID || response.Actions[0].QueuedMS != 5000 {
		t.Fatalf("delivered action = %+v, want queued_ms 5000", response.Actions)
	}
}

// The Worker sync endpoint needs the Worker secret, accepts only POST, and rejects a
// malformed report before it touches the registry.
func TestRemoteFolderSyncRequiresWorkerAuthAndValidatesReports(t *testing.T) {
	handler := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	body := `{"worker_id":"worker-one","boot_id":"boot-one","projects":[{"name":"site","state":"ready"}]}`

	if response := remoteRequest(handler, folderSyncPath, body, ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated sync status=%d, want 401", response.Code)
	}
	if response := remoteRequest(handler, folderSyncPath, body, "wrong-secret"); response.Code != http.StatusUnauthorized {
		t.Fatalf("wrong-secret sync status=%d, want 401", response.Code)
	}
	get := httptest.NewRequest(http.MethodGet, folderSyncPath, nil)
	get.Header.Set("Authorization", "Bearer "+remoteTestSecret)
	getResponse := httptest.NewRecorder()
	handler.ServeHTTP(getResponse, get)
	if getResponse.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET sync status=%d, want 405", getResponse.Code)
	}
	if bad := remoteRequest(handler, folderSyncPath, `{"worker_id":"worker-one","boot_id":"boot-one","projects":[{"name":"Bad Name","state":"ready"}]}`, remoteTestSecret); bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid project name status=%d, want 400", bad.Code)
	}
	if bad := remoteRequest(handler, folderSyncPath, `{"worker_id":"bad worker!","boot_id":"boot-one"}`, remoteTestSecret); bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid worker id status=%d, want 400", bad.Code)
	}
	if bad := remoteRequest(handler, folderSyncPath, `{`, remoteTestSecret); bad.Code != http.StatusBadRequest {
		t.Fatalf("malformed JSON status=%d, want 400", bad.Code)
	}

	ok := remoteRequest(handler, folderSyncPath, body, remoteTestSecret)
	if ok.Code != http.StatusOK || !strings.Contains(ok.Body.String(), `"actions"`) {
		t.Fatalf("valid sync status=%d body=%s", ok.Code, ok.Body.String())
	}
}

// A project whose Git settings are refused is still a valid report, so the sync is accepted.
func TestRemoteFolderSyncAcceptsEveryReportedState(t *testing.T) {
	handler := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	for _, state := range []string{"ready", "needs_version_control", "too_large", "rename", "unsupported", "secrets_tracked", "unsafe_git_config"} {
		body := `{"worker_id":"worker-one","boot_id":"boot-one","projects":[{"name":"site","state":"` + state + `"}]}`
		if response := remoteRequest(handler, folderSyncPath, body, remoteTestSecret); response.Code != http.StatusOK {
			t.Fatalf("state %s: sync status=%d body=%s, want 200", state, response.Code, response.Body.String())
		}
	}
}
