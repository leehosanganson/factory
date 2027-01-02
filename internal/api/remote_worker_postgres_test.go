package restapi

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/postgrestest"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// newPostgresAPIStore opens a store in a schema of its own, which goes away with the test.
func newPostgresAPIStore(t *testing.T, connections int, jobs restjobs.Config) *restjobs.PostgresStore {
	t.Helper()
	store, _ := newPostgresAPIDatabase(t, connections, jobs)
	return store
}

// newPostgresAPIDatabase also returns the connection of the store, for what no call of the store can do.
func newPostgresAPIDatabase(t *testing.T, connections int, jobs restjobs.Config) (*restjobs.PostgresStore, *sql.DB) {
	t.Helper()
	dsn := postgrestest.URL(t)

	admin, err := openAPIPostgresDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	var schemaBytes [12]byte
	if _, err := rand.Read(schemaBytes[:]); err != nil {
		t.Fatal(err)
	}
	schema := "factory_api_test_" + hex.EncodeToString(schemaBytes[:])
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	})

	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(connections)
	store, err := restjobs.NewPostgresStore(db, jobs)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	return store, db
}

func newPostgresRemoteWorkerHTTPFixture(t *testing.T) (*restjobs.PostgresStore, *Handler) {
	t.Helper()
	store := newPostgresAPIStore(t, 1, restjobs.Config{
		QueueCapacity: 4, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 1024,
	})
	return store, newPostgresRemoteWorkerHandler(t, store)
}

// newPostgresRemoteWorkerHandler starts a server on the store. A second one is what the first is after a restart.
func newPostgresRemoteWorkerHandler(t *testing.T, store *restjobs.PostgresStore) *Handler {
	t.Helper()
	principalHandler := newPrincipalTestHandler(t, store,
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
	)
	handler, err := New(store, principalHandler.key, Config{
		MaxRequestBodyBytes: 2048,
		MaxTaskBytes:        1024,
		RepositoryAliases:   map[string]struct{}{"widget": {}},
		Ready:               func() bool { return true },
		ReadyError:          func(context.Context) error { return nil },
		RemoteWorkerAPI:     &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store},
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func claimFolderJob(handler *Handler, id string) *httptest.ResponseRecorder {
	return claimFolderJobAs(handler, id, "worker-one", "boot-one")
}

func claimFolderJobAs(handler *Handler, id, workerID, bootID string) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"claim_id":%q,"worker_id":%q,"boot_id":%q,"repositories":["widget"],"thread_sessions":true,"folder_projects":true,"execution_ready":true}`, id, workerID, bootID)
	return remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
}

func TestPostgresNotebookAPIHandOff(t *testing.T) {
	store, handler := newPostgresRemoteWorkerHTTPFixture(t)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "plan", State: "ready", Kind: "notebook", Versioned: true}}})
	created := principalRequest(handler, http.MethodPost, "/v1/threads", `{"repository":"plan","task":"Draft"}`, namedPrincipalToken("admin"))
	var admitted struct {
		Thread restjobs.Thread   `json:"thread"`
		Job    restjobs.Snapshot `json:"job"`
	}
	if created.Code != http.StatusAccepted || json.Unmarshal(created.Body.Bytes(), &admitted) != nil || admitted.Job.ID == "" || admitted.Thread.ID == "" {
		t.Fatalf("hand-off: %d %s", created.Code, created.Body.String())
	}
	if _, err := store.AddComment(context.Background(), restjobs.Comment{ThreadID: admitted.Thread.ID, Author: "bob", Key: "note", Body: "notebook note"}); err != nil {
		t.Fatal(err)
	}
	response := claimFolderJob(handler, "claim-notebook")
	var claim remoteClaimResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &claim) != nil || claim.Job.ID != admitted.Job.ID || claim.Job.ThreadID != admitted.Thread.ID || claim.Job.ThreadPosition != 1 || claim.Job.Comments != nil {
		t.Fatalf("session claim: %d %s", response.Code, response.Body.String())
	}
}

func TestPostgresFolderThreadAPIClaim(t *testing.T) {
	store, handler := newPostgresRemoteWorkerHTTPFixture(t)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}})
	created := principalRequest(handler, http.MethodPost, "/v1/threads", `{"repository":"site","task":"Update site"}`, namedPrincipalToken("admin"))
	var admitted struct {
		Thread restjobs.Thread   `json:"thread"`
		Job    restjobs.Snapshot `json:"job"`
	}
	if created.Code != http.StatusAccepted || json.Unmarshal(created.Body.Bytes(), &admitted) != nil || admitted.Job.ID == "" || admitted.Thread.ID == "" {
		t.Fatalf("create thread: %d %s", created.Code, created.Body.String())
	}
	handler.config.People = []Person{{ID: "bob", Name: "May Chan", Enabled: true}}
	add := func(body string) {
		if _, err := store.AddComment(context.Background(), restjobs.Comment{ThreadID: admitted.Thread.ID, Author: "bob", Key: body, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	add("before")
	response := claimFolderJob(handler, "claim-site")
	var claim remoteClaimResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &claim) != nil || claim.Job.ID != admitted.Job.ID || claim.Job.ThreadID != admitted.Thread.ID || claim.FolderProject == nil || claim.FolderProject.Alias != "site" {
		t.Fatalf("folder session claim: %d %s", response.Code, response.Body.String())
	}
	add("after")
	for _, res := range []*httptest.ResponseRecorder{response, claimFolderJob(handler, "claim-site")} {
		var got remoteClaimResponse
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &got) != nil || got.Job.Request.Task != "Update site" || got.Job.Comments == nil || len(got.Job.Comments.Notes) != 1 || got.Job.Comments.Notes[0].Author != "May Chan" || got.Job.Comments.Notes[0].Body != "before" {
			t.Fatalf("comment snapshot: %d %s", res.Code, res.Body.String())
		}
	}
}

func TestPostgresFolderClaimUsesOwnReport(t *testing.T) {
	store, handler := newPostgresRemoteWorkerHTTPFixture(t)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-two", BootID: "boot-two", Projects: []FolderProject{{Name: "other", State: "ready"}}})
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "site", State: "ready"}}})
	if _, _, err := store.AdmitAs("site-job", "admin", restjobs.Request{Repository: "site", Task: "Update site"}); err != nil {
		t.Fatal(err)
	}
	if got := claimFolderJobAs(handler, "claim-other", "worker-two", "boot-two"); got.Code != http.StatusNoContent {
		t.Fatalf("other Worker claimed site: %d %s", got.Code, got.Body.String())
	}
	if got := claimFolderJobAs(handler, "claim-restart", "worker-one", "new-boot"); got.Code != http.StatusNoContent {
		t.Fatalf("new boot inherited site: %d %s", got.Code, got.Body.String())
	}
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-two", BootID: "boot-two"})
	if got := claimFolderJob(handler, "claim-site"); got.Code != http.StatusOK {
		t.Fatalf("Worker lost its own report: %d %s", got.Code, got.Body.String())
	}
}

func TestPostgresFolderClaimReplay(t *testing.T) {
	store, handler := newPostgresRemoteWorkerHTTPFixture(t)
	report := folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}}
	handler.folders.sync(report)
	for _, key := range []string{"first", "second"} {
		if _, _, err := store.AdmitAs(key, "admin", restjobs.Request{Repository: "site", Task: key}); err != nil {
			t.Fatal(err)
		}
	}
	first := claimFolderJob(handler, "claim-first")
	var claim remoteClaimResponse
	if first.Code != http.StatusOK || json.Unmarshal(first.Body.Bytes(), &claim) != nil || claim.FolderProject == nil || claim.FolderProject.Alias != "site" || claim.Job.Request.Task != "first" {
		t.Fatalf("first claim: %d %s", first.Code, first.Body.String())
	}
	if retry := claimFolderJobAs(handler, "claim-first", "worker-two", report.BootID); retry.Code != http.StatusConflict {
		t.Errorf("different Worker replay: %d %s", retry.Code, retry.Body.String())
	}
	if retry := claimFolderJobAs(handler, "claim-first", report.WorkerID, "boot-two"); retry.Code != http.StatusConflict {
		t.Errorf("different boot replay: %d %s", retry.Code, retry.Body.String())
	}
	handler.folders.sync(folderSyncRequest{WorkerID: report.WorkerID, BootID: report.BootID})
	if retry := claimFolderJob(handler, "claim-first"); retry.Code != http.StatusOK || retry.Body.String() != first.Body.String() {
		t.Errorf("assignment changed after report lost site: %d %s", retry.Code, retry.Body.String())
	}
	if next := claimFolderJob(handler, "claim-second"); next.Code != http.StatusNoContent {
		t.Fatalf("claimed unavailable site: %d %s", next.Code, next.Body.String())
	}
	handler.folders.sync(report)
	if next := claimFolderJob(handler, "claim-ready"); next.Code != http.StatusOK || json.Unmarshal(next.Body.Bytes(), &claim) != nil || claim.Job.Request.Task != "second" {
		t.Fatalf("ready site: %d %s", next.Code, next.Body.String())
	}
}

func TestPostgresTaskRunReviewWake(t *testing.T) {
	s, h := newPostgresRemoteWorkerHTTPFixture(t)
	h.config.People = []Person{{ID: "alice", Role: "submitter", Enabled: true}}
	ticket, _, err := s.CreateTicketAs("ticket", "alice", restjobs.Ticket{Task: "Build", Repository: "widget", Sessions: true})
	if err != nil {
		t.Fatal(err)
	}
	id := ticket.Thread.ID
	agent, text := "builder", "build"
	for _, change := range []restjobs.TaskChange{{Do: restjobs.TaskAdd, Key: "add", TaskAgent: &agent, Text: &text}, {Do: restjobs.TaskStart, Key: "start"}} {
		if _, err := s.ChangeTicketTaskAs(id, "alice", false, change); err != nil {
			t.Fatal(err)
		}
	}
	c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), "one", "worker", "boot", []string{"widget"}, restjobs.FolderEligibility{TicketTasks: true}, true, []string{agent}, []restjobs.HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	var claim postgresHTTPWorkerClaim
	claim.Job.ID = c.Job.ID
	claim.Attempt.Generation, claim.Attempt.OwnerToken = c.Attempt.Generation, c.Attempt.OwnerToken
	claim.Attempt.WorkerID, claim.Attempt.BootID = c.Attempt.WorkerID, c.Attempt.BootID
	if res := finishPostgresHTTPWorkerJob(t, h, claim); res.Code != http.StatusOK {
		t.Fatal(res.Code, res.Body.String())
	}
	select {
	case got := <-h.reviewWake:
		if got != id {
			t.Fatal("wrong ticket")
		}
	default:
		t.Fatal("no immediate merge check")
	}
}

func TestPostgresRemoteWorkerHTTPFinishingFinalThreadJobNotifiesOwnerOnce(t *testing.T) {
	store, handler := newPostgresRemoteWorkerHTTPFixture(t)

	thread, _, err := store.AdmitThreadAs("remote-http-thread-notification", "alice", restjobs.Request{Repository: "widget", Task: "Public title\nprivate first task"})
	if err != nil {
		t.Fatal(err)
	}
	_, finalJob, _, err := store.AdmitThreadJobAs(thread.Thread.ID, "remote-http-thread-notification-final", "alice", restjobs.Request{Repository: "widget", Task: "private final task"})
	if err != nil {
		t.Fatal(err)
	}

	firstClaim := claimPostgresHTTPWorkerJob(t, handler, "claim-first")
	if firstClaim.Job.ID != thread.Jobs[0].ID {
		t.Fatalf("first HTTP claim returned Job %s, want %s", firstClaim.Job.ID, thread.Jobs[0].ID)
	}
	firstFinish := finishPostgresHTTPWorkerJob(t, handler, firstClaim)
	if firstFinish.Code != http.StatusOK {
		t.Fatalf("finish first Thread Job status=%d body=%s", firstFinish.Code, firstFinish.Body.String())
	}
	assertPostgresHTTPInbox(t, handler, "alice", 0)

	// The owner sees the service and model selected at claim time even if Settings change before the finish.
	handler.harness.agents = map[string]*agentHarness{"": {present: true, settings: HarnessSettings{Revision: 1, Validation: 1, Confirmed: true, Status: "passed", Provider: "openai", Model: "private-model"}}}
	passOnTestWorker(handler, "http-worker")
	finalClaim := claimPostgresHTTPWorkerJob(t, handler, "claim-final")
	delete(handler.harness.agents, "")
	if finalClaim.Job.ID != finalJob.ID {
		t.Fatalf("final HTTP claim returned Job %s, want %s", finalClaim.Job.ID, finalJob.ID)
	}
	finalFinishBody := strings.Replace(postgresHTTPFinishBody(finalClaim), `"evidence":{`, `"evidence":{"isolation":"sandbox",`, 1)
	finishResponse := remoteRequest(handler, "/v1/worker/attempts/"+finalClaim.Job.ID+"/finish", finalFinishBody, remoteTestSecret)
	if finishResponse.Code != http.StatusOK {
		t.Fatalf("finish final Thread Job status=%d body=%s", finishResponse.Code, finishResponse.Body.String())
	}
	retry := remoteRequest(handler, "/v1/worker/attempts/"+finalClaim.Job.ID+"/finish", finalFinishBody, remoteTestSecret)
	if retry.Code != http.StatusOK {
		t.Fatalf("exact final result retry status=%d body=%s", retry.Code, retry.Body.String())
	}

	owner := teammateGet(t, handler, "/v1/threads/"+thread.Thread.ID, restserver.Principal{ID: "alice", Role: "submitter"})
	if owner.Code != http.StatusOK || !strings.Contains(owner.Body.String(), `"run":{"service_label":"OpenAI","isolation":"sandbox","model":"private-model"}`) || strings.Count(owner.Body.String(), `"run"`) != 1 {
		t.Fatalf("owner run = %s", owner.Body.String())
	}
	ownerInbox := assertPostgresHTTPInbox(t, handler, "alice", 1)
	if !strings.Contains(ownerInbox.Body.String(), thread.Thread.ID) || strings.Contains(ownerInbox.Body.String(), "private first task") || strings.Contains(ownerInbox.Body.String(), "private final task") {
		t.Fatalf("owner notification response=%s, want safe notification for Thread %s", ownerInbox.Body.String(), thread.Thread.ID)
	}
	threadResponse := principalRequest(handler, http.MethodGet, "/v1/threads/"+thread.Thread.ID, "", namedPrincipalToken("alice"))
	var finished restjobs.ThreadSnapshot
	if threadResponse.Code != http.StatusOK || json.Unmarshal(threadResponse.Body.Bytes(), &finished) != nil || finished.Thread.Status != restjobs.ThreadStatusDone {
		t.Fatalf("owner Thread response status=%d body=%s, want Done", threadResponse.Code, threadResponse.Body.String())
	}
	for _, principal := range []string{"bob", "admin"} {
		assertPostgresHTTPInbox(t, handler, principal, 0)
	}

	handler.config.DashboardOperatorID = "operator"
	handler.config.RequireWorkerReadiness = true
	handler.recordWorkerReadiness("http-worker", true)
	operatorCreate := httptest.NewRequest(http.MethodPost, "/v1/threads", strings.NewReader(`{"repository":"widget","task":"operator session task"}`))
	operatorCreate.Header.Set("Content-Type", "application/json")
	operatorCreate.Header.Set("Idempotency-Key", "operator-session-thread")
	operatorCreated := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(operatorCreated, operatorCreate)
	if operatorCreated.Code != http.StatusAccepted {
		t.Fatalf("operator session admission: %d %s", operatorCreated.Code, operatorCreated.Body.String())
	}
	var operatorBoard dashboardThreadCreateResponse
	if err := json.Unmarshal(operatorCreated.Body.Bytes(), &operatorBoard); err != nil {
		t.Fatal(err)
	}
	operatorClaim := remoteRequest(handler, "/v1/worker/claims", `{"claim_id":"operator-session-claim","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"thread_sessions":true,"execution_ready":true}`, remoteTestSecret)
	var operatorAttempt postgresHTTPWorkerClaim
	if operatorClaim.Code != http.StatusOK || json.Unmarshal(operatorClaim.Body.Bytes(), &operatorAttempt) != nil || operatorAttempt.Job.ID != operatorBoard.Job.ID {
		t.Fatalf("operator task not claimable by Pi: %d %s", operatorClaim.Code, operatorClaim.Body.String())
	}
	if response := finishPostgresHTTPWorkerJob(t, handler, operatorAttempt); response.Code != http.StatusOK {
		t.Fatalf("operator finish: %d", response.Code)
	}
	handler.config.RequireWorkerReadiness = false

	create := httptest.NewRequest(http.MethodPost, "/v1/threads", strings.NewReader(`{"repository":"widget","task":"board task"}`))
	create.Header.Set("Content-Type", "application/json")
	create.Header.Set("Idempotency-Key", "board-thread")
	created := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(created, create, restserver.Principal{ID: "alice", Role: "submitter"})
	var board dashboardThreadCreateResponse
	if created.Code != http.StatusAccepted || json.Unmarshal(created.Body.Bytes(), &board) != nil || board.Job.ID == "" {
		t.Fatalf("board Thread create: %d %s", created.Code, created.Body.String())
	}
	_, followUp, _, err := store.AdmitThreadJobAs(board.Thread.ID, "board-follow-up", "alice", restjobs.Request{Repository: "widget", Task: "board follow-up"})
	if err != nil {
		t.Fatal(err)
	}
	legacy, _, err := store.AdmitThreadAs("legacy-after-board", "alice", restjobs.Request{Repository: "widget", Task: "legacy Thread job"})
	if err != nil {
		t.Fatal(err)
	}
	claimBoard := func(id, capability string) *httptest.ResponseRecorder {
		t.Helper()
		body := fmt.Sprintf(`{"claim_id":%q,"worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"]%s}`, id, capability)
		return remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
	}
	old := claimBoard("old", "")
	var oldClaim postgresHTTPWorkerClaim
	if old.Code != http.StatusOK || json.Unmarshal(old.Body.Bytes(), &oldClaim) != nil || oldClaim.Job.ID != legacy.Jobs[0].ID || strings.Contains(old.Body.String(), `"thread_`) {
		t.Fatalf("legacy HTTP claim: %d %s", old.Code, old.Body.String())
	}
	if response := finishPostgresHTTPWorkerJob(t, handler, oldClaim); response.Code != http.StatusOK {
		t.Fatalf("legacy finish: %d %s", response.Code, response.Body.String())
	}
	if claim, err := store.ClaimNextAttempt(); !errors.Is(err, restjobs.ErrNoQueuedJobs) {
		t.Fatalf("direct claim picked %q, err=%v; want no Jobs", claim.Job.ID, err)
	}
	const pi = `,"thread_sessions":true`
	checkBoardClaim := func(id, jobID string, position int) postgresHTTPWorkerClaim {
		t.Helper()
		response := claimBoard(id, pi)
		var claim postgresHTTPWorkerClaim
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &claim) != nil || claim.Job.ID != jobID || claim.Job.ThreadID != board.Thread.ID || claim.Job.ThreadPosition != position {
			t.Fatalf("Pi claim: %d %s, want Job %s at position %d", response.Code, response.Body.String(), jobID, position)
		}
		return claim
	}
	first := checkBoardClaim("pi-first", board.Job.ID, 1)
	if retry := checkBoardClaim("pi-first", board.Job.ID, 1); retry != first {
		t.Fatal("Pi claim retry changed the attempt")
	}
	if retry := claimBoard("pi-first", `,"thread_sessions":false`); retry.Code != http.StatusConflict {
		t.Fatalf("claim capability change: %d %s", retry.Code, retry.Body.String())
	}
	if next := claimBoard("pi-next", pi); next.Code != http.StatusNoContent {
		t.Fatalf("claim before predecessor finished: %d %s", next.Code, next.Body.String())
	}
	if response := finishPostgresHTTPWorkerJob(t, handler, first); response.Code != http.StatusOK {
		t.Fatalf("board finish: %d %s", response.Code, response.Body.String())
	}
	checkBoardClaim("pi-next", followUp.ID, 2)

}

func TestPostgresRemoteWorkerHTTPClaimCancelOrdering(t *testing.T) {
	for _, claimFirst := range []bool{false, true} {
		name := "cancel-before-claim"
		if claimFirst {
			name = "claim-before-cancel"
		}
		t.Run(name, func(t *testing.T) {
			_, handler := newPostgresRemoteWorkerHTTPFixture(t)
			created := principalRequest(handler, http.MethodPost, "/v1/jobs", `{"repository":"widget","task":"claim and cancel"}`, namedPrincipalToken("alice"))
			var admission struct{ Job restjobs.Snapshot }
			if created.Code != http.StatusAccepted || json.Unmarshal(created.Body.Bytes(), &admission) != nil || admission.Job.ID == "" || admission.Job.Status != restjobs.StatusQueued {
				t.Fatalf("admit Job: %d %s, want queued Job", created.Code, created.Body.String())
			}
			jobPath := "/v1/jobs/" + admission.Job.ID
			assertJob := func(operation string, response *httptest.ResponseRecorder, code int, status restjobs.Status, pending bool) restjobs.Snapshot {
				t.Helper()
				var job restjobs.Snapshot
				if response.Code != code || json.Unmarshal(response.Body.Bytes(), &job) != nil || job.ID != admission.Job.ID || job.Status != status || job.CancellationRequested != pending {
					t.Fatalf("%s: %d %s, want %d with Job %s %s (cancellation requested: %t)", operation, response.Code, response.Body.String(), code, admission.Job.ID, status, pending)
				}
				return job
			}
			cancel := func() *httptest.ResponseRecorder {
				return principalRequest(handler, http.MethodPost, jobPath+"/cancel", "", namedPrincipalToken("admin"))
			}
			readJob := func() *httptest.ResponseRecorder {
				return principalRequest(handler, http.MethodGet, jobPath, "", namedPrincipalToken("alice"))
			}
			assertNoAssignment := func(claimID string) {
				t.Helper()
				body := fmt.Sprintf(`{"claim_id":%q,"worker_id":"other-worker","boot_id":"other-boot","repositories":["widget"]}`, claimID)
				response := remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
				if response.Code != http.StatusNoContent || response.Body.Len() != 0 {
					t.Fatalf("claim %s: %d %s, want 204 with no assignment", claimID, response.Code, response.Body.String())
				}
			}

			// Each handler call completes before the next starts; this does not exercise lock contention.
			if !claimFirst {
				assertJob("cancel queued Job", cancel(), http.StatusOK, restjobs.StatusCanceled, false)
				assertNoAssignment("after-queued-cancel")
				job := assertJob("read canceled Job", readJob(), http.StatusOK, restjobs.StatusCanceled, false)
				if job.Worker != nil {
					t.Fatalf("Job canceled before claim has Worker %+v, want no Worker", job.Worker)
				}
				return
			}

			claim := claimPostgresHTTPWorkerJob(t, handler, "before-cancel")
			if claim.Job.ID != admission.Job.ID {
				t.Fatalf("claim returned Job %s, want %s", claim.Job.ID, admission.Job.ID)
			}
			assertJob("cancel claimed Job", cancel(), http.StatusAccepted, restjobs.StatusRunning, true)
			// The fixture allows two concurrent Jobs, so an otherwise empty queue has a spare slot.
			assertNoAssignment("while-cancellation-pending")
			job := assertJob("read Job with pending cancellation", readJob(), http.StatusOK, restjobs.StatusRunning, true)
			if job.Worker == nil || job.Worker.WorkerID != claim.Attempt.WorkerID || job.Worker.BootID != claim.Attempt.BootID {
				t.Fatalf("pending cancellation changed Worker: %+v, want %s/%s", job.Worker, claim.Attempt.WorkerID, claim.Attempt.BootID)
			}

			attemptPath := "/v1/worker/attempts/" + claim.Job.ID
			attempt := fmt.Sprintf(`"generation":%d,"owner_token":%q,"worker_id":%q,"boot_id":%q`,
				claim.Attempt.Generation, claim.Attempt.OwnerToken, claim.Attempt.WorkerID, claim.Attempt.BootID)
			heartbeat := remoteRequest(handler, attemptPath+"/heartbeat", "{"+attempt+"}", remoteTestSecret)
			var reply remoteHeartbeatResponse
			if heartbeat.Code != http.StatusOK || json.Unmarshal(heartbeat.Body.Bytes(), &reply) != nil || !reply.CancellationRequested {
				t.Fatalf("heartbeat: %d %s, want worker cancellation signal", heartbeat.Code, heartbeat.Body.String())
			}
			finish := remoteRequest(handler, attemptPath+"/finish",
				fmt.Sprintf(`{%s,"status":"canceled","evidence":{"checks":[],"limitations":[%q]}}`, attempt, restjobs.LimitationAgentNotVerdict), remoteTestSecret)
			if finish.Code != http.StatusOK {
				t.Fatalf("finish canceled Job: %d %s", finish.Code, finish.Body.String())
			}
			assertNoAssignment("after-worker-finish")
			assertJob("read Job after worker finish", readJob(), http.StatusOK, restjobs.StatusCanceled, false)
		})
	}
}

type postgresHTTPWorkerClaim struct {
	Job struct {
		ID             string `json:"id"`
		ThreadID       string `json:"thread_id"`
		ThreadPosition int    `json:"thread_position"`
	} `json:"job"`
	Attempt struct {
		Generation int64  `json:"generation"`
		OwnerToken string `json:"owner_token"`
		WorkerID   string `json:"worker_id"`
		BootID     string `json:"boot_id"`
	} `json:"attempt"`
}

func openAPIPostgresDB(dsn string) (*sql.DB, error) {
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	return stdlib.OpenDB(*config), nil
}

func claimPostgresHTTPWorkerJob(t *testing.T, handler http.Handler, claimID string) postgresHTTPWorkerClaim {
	t.Helper()
	body := fmt.Sprintf(`{"claim_id":%q,"worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"]}`, claimID)
	response := remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
	var claim postgresHTTPWorkerClaim
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &claim) != nil || claim.Job.ID == "" || claim.Attempt.Generation < 1 || claim.Attempt.OwnerToken == "" {
		t.Fatalf("HTTP claim status=%d body=%s", response.Code, response.Body.String())
	}
	return claim
}

func postgresHTTPFinishBody(claim postgresHTTPWorkerClaim) string {
	return fmt.Sprintf(`{"generation":%d,"owner_token":%q,"worker_id":%q,"boot_id":%q,"status":"succeeded","evidence":{"checks":[],"limitations":[%q]}}`,
		claim.Attempt.Generation, claim.Attempt.OwnerToken, claim.Attempt.WorkerID, claim.Attempt.BootID, restjobs.LimitationAgentNotVerdict)
}

func finishPostgresHTTPWorkerJob(t *testing.T, handler http.Handler, claim postgresHTTPWorkerClaim) *httptest.ResponseRecorder {
	t.Helper()
	return remoteRequest(handler, "/v1/worker/attempts/"+claim.Job.ID+"/finish", postgresHTTPFinishBody(claim), remoteTestSecret)
}

func assertPostgresHTTPInbox(t *testing.T, handler http.Handler, principal string, want int) *httptest.ResponseRecorder {
	t.Helper()
	response := principalRequest(handler, http.MethodGet, "/v1/notifications", "", namedPrincipalToken(principal))
	var page restjobs.NotificationPage
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &page) != nil || len(page.Notifications) != want {
		t.Fatalf("%s HTTP inbox status=%d body=%s, want %d notifications", principal, response.Code, response.Body.String(), want)
	}
	if want == 1 && page.Notifications[0].Status != restjobs.ThreadStatusDone {
		t.Fatalf("%s notification status=%s, want done", principal, page.Notifications[0].Status)
	}
	return response
}

// A lost claim answer can be asked again by a Worker that was updated or put back meanwhile.
func TestPostgresCriteriaClaimRetry(t *testing.T) {
	for _, first := range []string{"", "1", "2"} {
		t.Run("first header "+first, func(t *testing.T) {
			store, handler := newPostgresRemoteWorkerHTTPFixture(t)
			ticket, _, err := store.AdmitThreadAs("work", "alice", restjobs.Request{Repository: "widget", Task: "paint", InitialCriteria: []string{"Dry"}})
			if err != nil {
				t.Fatal(err)
			}
			lines, err := store.ThreadCriteria(t.Context(), ticket.Thread.ID)
			if err != nil {
				t.Fatal(err)
			}
			var saved restjobs.AttemptHandle
			var prompt string
			for i, header := range []string{first, map[string]string{"": "2", "1": "2", "2": "1"}[first], first} {
				req := httptest.NewRequest(http.MethodPost, "/v1/worker/claims", strings.NewReader(`{"claim_id":"claim","worker_id":"worker","boot_id":"boot","repositories":["widget"]}`))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
				if header != "" {
					req.Header.Set("Factory-Criteria", header)
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				var got remoteClaimResponse
				if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
					t.Fatal(w.Code, w.Body.String())
				}
				if got.Job.Request.Task != "paint" || header != "2" && got.AgentPrompt != "" || header == "2" && !strings.Contains(got.AgentPrompt, "open "+lines[0].ID+` "Dry"`) {
					t.Fatalf("claim %d with header %q: %q", i, header, got.AgentPrompt)
				}
				if header == "2" {
					if prompt != "" && prompt != got.AgentPrompt {
						t.Fatal("the retry changed the instructions")
					}
					prompt = got.AgentPrompt
				}
				attempt := restjobs.AttemptHandle{JobID: got.Job.ID, Generation: got.Attempt.Generation, OwnerToken: got.Attempt.OwnerToken, WorkerID: "worker", BootID: "boot"}
				if i > 0 && attempt != saved {
					t.Fatal("the retry claimed again")
				}
				saved = attempt
			}
			block := lines[0].ID + ": done\n" + prompt[strings.LastIndex(prompt, "FACTORY-CRITERIA-"):]
			evidence := restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{}, Reply: block}
			if err := store.FinishRemoteAttempt(saved, restjobs.StatusSucceeded, evidence); err != nil {
				t.Fatal(err)
			}
			if lines, err = store.ThreadCriteria(t.Context(), ticket.Thread.ID); err != nil || !lines[0].Checked {
				t.Fatal(lines, err)
			}
		})
	}
}
