package restapi

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// interruptedSQLiteThread admits a Thread for submitter, starts its first Job, and
// reopens the store, so the Job is still running but was cut off by the restart.
func interruptedSQLiteThread(t *testing.T, submitter string) (*restjobs.SQLiteStore, string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "jobs.db")
	store, err := restjobs.OpenSQLiteStore(path, managerConfig(2, 2, 8))
	if err != nil {
		t.Fatal(err)
	}
	created, _, err := store.AdmitThreadAs("interrupted-thread", submitter, restjobs.Request{Repository: "widget", Task: "private task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNextAttempt(); err != nil {
		t.Fatal(err)
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	store, err = restjobs.OpenSQLiteStore(path, managerConfig(2, 2, 8))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	return store, created.Thread.ID, created.Jobs[0].ID
}

// The owner's and a teammate's request pages learn that the running attempt was
// cut off by a restart, so they can stop showing it as work in progress. Neither
// sees the operator's recovery details.
func TestThreadJobsSayWhenARestartInterruptedThem(t *testing.T) {
	store, threadID, jobID := interruptedSQLiteThread(t, "alice")
	handler := newTestHandler(t, store, nil)

	for _, principal := range []restserver.Principal{{ID: "alice", Role: "submitter"}, {ID: "bob", Role: "submitter"}} {
		res := teammateGet(t, handler, "/v1/threads/"+threadID, principal)
		body := res.Body.String()
		if res.Code != http.StatusOK || !strings.Contains(body, `"id":"`+jobID+`"`) || !strings.Contains(body, `"status":"running"`) || !strings.Contains(body, `"interrupted":true`) {
			t.Fatalf("%s: status=%d body=%s", principal.ID, res.Code, body)
		}
		if strings.Contains(body, "recovery_state") || strings.Contains(body, "needs_operator") {
			t.Fatalf("%s sees operator recovery details: %s", principal.ID, body)
		}
	}
}

// An operator who made the request sees the same flag on their own request page.
func TestOperatorOwnThreadJobSaysWhenARestartInterruptedIt(t *testing.T) {
	store, threadID, _ := interruptedSQLiteThread(t, "admin")
	handler := newTestHandler(t, store, nil)
	handler.config.DashboardOperatorID = "admin"
	res := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(res, httptest.NewRequest(http.MethodGet, "/v1/threads/"+threadID, nil))
	if body := res.Body.String(); res.Code != http.StatusOK || !strings.Contains(body, `"interrupted":true`) {
		t.Fatalf("status=%d body=%s", res.Code, body)
	}
}

// A Job that is running normally is not marked interrupted.
func TestRunningThreadJobIsNotInterrupted(t *testing.T) {
	manager := newTestManager(t, managerConfig(2, 2, 8))
	created, _, err := manager.AdmitThreadAs("running-thread", "alice", restjobs.Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNextAttempt(); err != nil {
		t.Fatal(err)
	}
	res := teammateGet(t, newTestHandler(t, manager, nil), "/v1/threads/"+created.Thread.ID, restserver.Principal{ID: "alice", Role: "submitter"})
	if body := res.Body.String(); res.Code != http.StatusOK || !strings.Contains(body, `"status":"running"`) || strings.Contains(body, "interrupted") {
		t.Fatalf("status=%d body=%s", res.Code, body)
	}
}

// Start again on an interrupted request adds a new attempt. Only that new attempt
// runs: the interrupted one is never claimed again and still waits for the operator,
// who can still resolve it.
func TestFollowUpOnInterruptedThreadRunsOnlyTheNewAttempt(t *testing.T) {
	store, threadID, interruptedID := interruptedSQLiteThread(t, "alice")
	handler := newTestHandler(t, store, nil)

	request := httptest.NewRequest(http.MethodPost, "/v1/threads/"+threadID+"/jobs", strings.NewReader(`{"repository":"widget","task":"private task"}`))
	request.Header.Set("Idempotency-Key", "start-again")
	request.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(res, request, restserver.Principal{ID: "alice", Role: "submitter"})
	if res.Code != http.StatusAccepted {
		t.Fatalf("follow-up status=%d body=%s", res.Code, res.Body.String())
	}

	claim, err := store.ClaimNextAttempt()
	if err != nil {
		t.Fatalf("new attempt was not claimable: %v", err)
	}
	if claim.Job.ID == interruptedID || claim.Job.Request.Task != "private task" {
		t.Fatalf("claimed %+v, want the new attempt", claim.Job)
	}
	if err := store.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNextAttempt(); !errors.Is(err, restjobs.ErrNoQueuedJobs) {
		t.Fatalf("second claim err=%v, want no queued Jobs", err)
	}
	if job, err := store.Get(interruptedID); err != nil || job.Status != restjobs.StatusRunning || !store.RecoveryNeeded(interruptedID) {
		t.Fatalf("interrupted Job changed: %+v, %v", job, err)
	}

	page := teammateGet(t, handler, "/v1/threads/"+threadID, restserver.Principal{ID: "alice", Role: "submitter"})
	if body := page.Body.String(); strings.Count(body, `"interrupted":true`) != 1 {
		t.Fatalf("want only the first attempt interrupted: %s", body)
	}

	if err := store.ResolveInterrupted(interruptedID, restjobs.InterruptedDispositionFailed); err != nil {
		t.Fatalf("operator resolution: %v", err)
	}
	if job, err := store.Get(interruptedID); err != nil || job.Status != restjobs.StatusFailed {
		t.Fatalf("resolved Job: %+v, %v", job, err)
	}
	page = teammateGet(t, handler, "/v1/threads/"+threadID, restserver.Principal{ID: "alice", Role: "submitter"})
	if body := page.Body.String(); strings.Contains(body, "interrupted") {
		t.Fatalf("resolved Job still marked interrupted: %s", body)
	}
}

// With PostgreSQL, a running Job whose Worker lease lapsed is the interrupted
// case. The owner's request page flags it, and Start again runs only a new attempt.
func TestPostgresThreadJobSaysWhenARestartInterruptedIt(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL interrupted-request tests")
	}
	admin, err := openAPIPostgresDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	schema := fmt.Sprintf("factory_api_interrupted_%d", time.Now().UnixNano())
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`) })
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*config)
	store, err := restjobs.NewPostgresStore(db, managerConfig(2, 4, 8))
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	created, _, err := store.AdmitThreadAs("interrupted-thread", "alice", restjobs.Request{Repository: "widget", Task: "private task"})
	if err != nil {
		t.Fatal(err)
	}
	interruptedID := created.Jobs[0].ID
	if _, err := store.ClaimNextAttempt(); err != nil {
		t.Fatal(err)
	}
	handler := newTestHandler(t, store, nil)
	alice := restserver.Principal{ID: "alice", Role: "submitter"}
	if body := teammateGet(t, handler, "/v1/threads/"+created.Thread.ID, alice).Body.String(); strings.Contains(body, "interrupted") {
		t.Fatalf("Job with a live lease marked interrupted: %s", body)
	}
	if _, err := db.Exec(`UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()-interval '1 second' WHERE job_id=$1`, interruptedID); err != nil {
		t.Fatal(err)
	}
	for _, principal := range []restserver.Principal{alice, {ID: "bob", Role: "submitter"}} {
		body := teammateGet(t, handler, "/v1/threads/"+created.Thread.ID, principal).Body.String()
		if !strings.Contains(body, `"interrupted":true`) || strings.Contains(body, "recovery_state") {
			t.Fatalf("%s: %s", principal.ID, body)
		}
	}

	request := httptest.NewRequest(http.MethodPost, "/v1/threads/"+created.Thread.ID+"/jobs", strings.NewReader(`{"repository":"widget","task":"private task"}`))
	request.Header.Set("Idempotency-Key", "start-again")
	request.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(res, request, alice)
	if res.Code != http.StatusAccepted {
		t.Fatalf("follow-up status=%d body=%s", res.Code, res.Body.String())
	}
	claim, err := store.ClaimNextAttempt()
	if err != nil || claim.Job.ID == interruptedID {
		t.Fatalf("claimed %+v, %v; want the new attempt", claim.Job, err)
	}
	if err := store.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNextAttempt(); !errors.Is(err, restjobs.ErrNoQueuedJobs) {
		t.Fatalf("second claim err=%v, want no queued Jobs", err)
	}
	if job, err := store.Get(interruptedID); err != nil || job.Status != restjobs.StatusRunning || !store.RecoveryNeeded(interruptedID) {
		t.Fatalf("interrupted Job changed: %+v, %v", job, err)
	}
}
