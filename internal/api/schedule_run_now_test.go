package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func openRunNowStore(t *testing.T) *restjobs.SQLiteStore {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "run-now.db"), restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 8, MaxEventsPerJob: 8, MaxTaskBytes: 128})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.CloseStore() })
	return store
}

func createRunNowSchedule(t *testing.T, handler http.Handler, token, key string) string {
	t.Helper()
	response := principalRequest(handler, http.MethodPost, "/v1/schedules", `{"cron":"0 9 * * *","repository":"widget","task":"run a bounded task"}`, token)
	if response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body.String())
	}
	var body struct {
		Schedule restjobs.Schedule `json:"schedule"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Schedule.ID
}

type runNowResponse struct {
	OccurrenceAt string `json:"occurrence_at"`
	JobID        string `json:"job_id"`
	Status       string `json:"status"`
	JobURL       string `json:"job_url"`
}

func TestScheduleRunNowStartsOneRunThatCountsAsScheduleRun(t *testing.T) {
	store := openRunNowStore(t)
	handler := newPrincipalTestHandler(t, store,
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
	)
	id := createRunNowSchedule(t, handler, namedPrincipalToken("alice"), "run-now-create")

	response := principalRequest(handler, http.MethodPost, "/v1/schedules/"+id+"/run", "", namedPrincipalToken("alice"))
	if response.Code != http.StatusCreated {
		t.Fatalf("run status=%d body=%s", response.Code, response.Body.String())
	}
	var run runNowResponse
	if err := json.Unmarshal(response.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	if run.JobID == "" || run.Status != string(restjobs.StatusQueued) || run.JobURL != "/v1/jobs/"+run.JobID {
		t.Fatalf("run=%+v", run)
	}

	runs := principalRequest(handler, http.MethodGet, "/v1/schedules/"+id+"/runs", "", namedPrincipalToken("alice"))
	if runs.Code != http.StatusOK {
		t.Fatalf("runs status=%d body=%s", runs.Code, runs.Body.String())
	}
	var listed struct {
		Runs []runNowResponse `json:"runs"`
	}
	if err := json.Unmarshal(runs.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Runs) != 1 || listed.Runs[0].JobID != run.JobID {
		t.Fatalf("recent runs=%+v; want only the run-now job", listed.Runs)
	}

	job := principalRequest(handler, http.MethodGet, "/v1/jobs/"+run.JobID, "", namedPrincipalToken("alice"))
	if job.Code != http.StatusOK {
		t.Fatalf("job status=%d body=%s", job.Code, job.Body.String())
	}
}

func TestScheduleRunNowAllowsPausedScheduleAndRepeatedRuns(t *testing.T) {
	store := openRunNowStore(t)
	handler := newPrincipalTestHandler(t, store, restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true})
	id := createRunNowSchedule(t, handler, namedPrincipalToken("alice"), "run-now-paused")
	if response := principalRequest(handler, http.MethodPost, "/v1/schedules/"+id+"/run", "", namedPrincipalToken("alice")); response.Code != http.StatusCreated {
		t.Fatalf("first run status=%d", response.Code)
	}
	revision := principalRequest(handler, http.MethodGet, "/v1/schedules/"+id, "", namedPrincipalToken("alice"))
	etag := revision.Header().Get("ETag")
	pause := httptestRequestWithIfMatch(handler, http.MethodPatch, "/v1/schedules/"+id, `{"action":"pause"}`, namedPrincipalToken("alice"), etag)
	if pause.Code != http.StatusOK {
		t.Fatalf("pause status=%d body=%s", pause.Code, pause.Body.String())
	}
	second := principalRequest(handler, http.MethodPost, "/v1/schedules/"+id+"/run", "", namedPrincipalToken("alice"))
	if second.Code != http.StatusCreated {
		t.Fatalf("paused run status=%d body=%s", second.Code, second.Body.String())
	}
	runs := principalRequest(handler, http.MethodGet, "/v1/schedules/"+id+"/runs", "", namedPrincipalToken("alice"))
	var listed struct {
		Runs []runNowResponse `json:"runs"`
	}
	if err := json.Unmarshal(runs.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Runs) != 2 {
		t.Fatalf("runs=%d; want two separate run-now jobs", len(listed.Runs))
	}
}

func TestScheduleRunNowOwnershipAndAuth(t *testing.T) {
	store := openRunNowStore(t)
	handler := newPrincipalTestHandler(t, store,
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
	)
	id := createRunNowSchedule(t, handler, namedPrincipalToken("alice"), "run-now-owner")
	path := "/v1/schedules/" + id + "/run"

	if response := principalRequest(handler, http.MethodPost, path, "", namedPrincipalToken("bob")); response.Code != http.StatusNotFound {
		t.Fatalf("foreign submitter status=%d body=%s; want 404", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodPost, path, "", namedPrincipalToken("admin")); response.Code != http.StatusCreated {
		t.Fatalf("operator status=%d body=%s; want 201", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodPost, path, "", "not-a-token"); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d; want 401", response.Code)
	}
	if response := principalRequest(handler, http.MethodPost, path, "", testAPIKey); response.Code != http.StatusNotFound {
		t.Fatalf("legacy shared key status=%d body=%s; want 404", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodGet, path, "", namedPrincipalToken("alice")); response.Code != http.StatusNotFound {
		t.Fatalf("submitter GET run status=%d; want 404", response.Code)
	}
	if response := principalRequest(handler, http.MethodGet, path, "", namedPrincipalToken("admin")); response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("operator GET run status=%d Allow=%q; want 405 POST", response.Code, response.Header().Get("Allow"))
	}
}

func TestScheduleRunNowNotFoundAndRemovedSchedule(t *testing.T) {
	store := openRunNowStore(t)
	handler := newPrincipalTestHandler(t, store, restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true})
	if response := principalRequest(handler, http.MethodPost, "/v1/schedules/missing-id/run", "", namedPrincipalToken("alice")); response.Code != http.StatusNotFound {
		t.Fatalf("unknown schedule status=%d body=%s; want 404", response.Code, response.Body.String())
	}
	id := createRunNowSchedule(t, handler, namedPrincipalToken("alice"), "run-now-removed")
	got := principalRequest(handler, http.MethodGet, "/v1/schedules/"+id, "", namedPrincipalToken("alice"))
	if response := httptestRequestWithIfMatch(handler, http.MethodDelete, "/v1/schedules/"+id, "", namedPrincipalToken("alice"), got.Header().Get("ETag")); response.Code != http.StatusOK {
		t.Fatalf("remove status=%d body=%s", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodPost, "/v1/schedules/"+id+"/run", "", namedPrincipalToken("alice")); response.Code != http.StatusConflict {
		t.Fatalf("removed schedule status=%d body=%s; want 409", response.Code, response.Body.String())
	}
}

func TestScheduleRunNowBlockedWhenExecutionNotReady(t *testing.T) {
	store := openRunNowStore(t)
	handler := newPrincipalTestHandler(t, store, restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true})
	id := createRunNowSchedule(t, handler, namedPrincipalToken("alice"), "run-now-ready")
	handler.config.ExecutionReady = func() bool { return false }
	response := principalRequest(handler, http.MethodPost, "/v1/schedules/"+id+"/run", "", namedPrincipalToken("alice"))
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "execution_not_ready") {
		t.Fatalf("not-ready status=%d body=%s", response.Code, response.Body.String())
	}
	runs := principalRequest(handler, http.MethodGet, "/v1/schedules/"+id+"/runs", "", namedPrincipalToken("alice"))
	if !strings.Contains(runs.Body.String(), `"runs":[]`) {
		t.Fatalf("blocked run was admitted: %s", runs.Body.String())
	}
}

func httptestRequestWithIfMatch(handler http.Handler, method, path, body, token, etag string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("If-Match", etag)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestScheduleRunNowReturnsCapacityErrorsWithNothingAdmitted(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config restjobs.Config
		code   string
	}{
		{"queue", restjobs.Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 8, MaxEventsPerJob: 8, MaxTaskBytes: 128}, "queue_full"},
		{"registry", restjobs.Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 8, MaxTaskBytes: 128}, "registry_full"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "capacity.db"), tc.config)
			if err != nil {
				t.Fatal(err)
			}
			defer store.CloseStore()
			handler := newPrincipalTestHandler(t, store, restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true})
			id := createRunNowSchedule(t, handler, namedPrincipalToken("alice"), "run-now-capacity")
			// Fill the queue or the retained-record registry with Jobs that no dispatcher runs.
			for index := range 2 {
				if _, _, err := store.Admit("filler-"+strconv.Itoa(index), restjobs.Request{Repository: "widget", Task: "filler"}); err != nil {
					t.Fatalf("filler %d admission: %v", index, err)
				}
			}
			response := principalRequest(handler, http.MethodPost, "/v1/schedules/"+id+"/run", "", namedPrincipalToken("alice"))
			assertError(t, response, http.StatusServiceUnavailable, tc.code)
			runs := principalRequest(handler, http.MethodGet, "/v1/schedules/"+id+"/runs", "", namedPrincipalToken("alice"))
			if !strings.Contains(runs.Body.String(), `"runs":[]`) {
				t.Fatalf("refused run was admitted: %s", runs.Body.String())
			}
		})
	}
}
