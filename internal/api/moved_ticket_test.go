package restapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestPostgresMovedTicketFresh(t *testing.T) {
	for _, mode := range []string{"queued", "canceled", "preparation failed"} {
		t.Run(mode, func(t *testing.T) { movedTicketFresh(t, mode) })
	}
}

func TestPostgresMissingFilesChoice(t *testing.T) {
	for _, agent := range []string{"moved", "named", "any", "two projects"} {
		t.Run(agent, func(t *testing.T) { missingFilesChoice(t, agent) })
	}
}

func missingFilesChoice(t *testing.T, mode string) {
	f := newFilesTicket(t)
	name := "codex"
	position := 3
	if mode == "two projects" {
		f.follow("other", name)
		f.takes("one", bothProjects, bothAgents, f.next)
		position++
	}
	if mode == "any" {
		name = ""
	}
	f.follow("widget", name)
	h := f.h
	a := h.harness.agents["codex"]
	a.created = createdAgent{worker: "one", harness: "codex"}
	if mode == "moved" {
		a.moved = 2
	}
	h.harness.isolation["one"] = workerIsolation{moveAgents: true, seen: f.now}
	claim := func(key string, status int) remoteClaimResponse {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(fmt.Sprintf(`{"claim_id":%q,"worker_id":"one","boot_id":"boot","repositories":["widget"],"thread_sessions":true,"sandboxed":true,"ready_agents":["codex"]}`, key)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
		req.Header.Set("Factory-Agent-Sessions", "1")
		req.Header.Set("Factory-Fresh-Copy", "1")
		req.Header.Set("Factory-Ticket-Start", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var got remoteClaimResponse
		if w.Code != status || status == 200 && json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("claim %s = %d", key, w.Code)
		}
		return got
	}
	attempt := claim("retry", 200).Attempt
	if err := f.store.FinishRemoteAttempt(restjobs.AttemptHandle{JobID: f.next, WorkerID: attempt.WorkerID, BootID: attempt.BootID, Generation: attempt.Generation, OwnerToken: attempt.OwnerToken}, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureTicketIdentity}); err != nil {
		t.Fatal(err)
	}
	f.claims++
	f.follow("widget", name)
	claim("before", 204)
	if got := h.filesWait(f.next, name, "widget"); got != restjobs.FailureNoFiles.Reason() {
		t.Fatalf("wrong reason for waiting: %q", got)
	}
	ticket, err := f.store.GetThread(f.thread)
	if err != nil {
		t.Fatal(err)
	}
	choice := h.freshChoice(t.Context(), ticket, "alice", nil)
	if choice == nil || choice.Destination != "one" || h.freshChoice(t.Context(), ticket, "alice", choice) == nil {
		t.Fatal("cannot confirm on the computer that reported no files")
	}
	if c := claim("confirmed", 200); !c.FreshCopy || c.Job.ID != f.next || c.TicketStart != position || claim("confirmed", 200).TicketStart != position {
		t.Fatal("missing approved checkout")
	}
}

func movedTicketFresh(t *testing.T, mode string) {
	f := newFilesTicket(t)
	f.follow("widget", "codex")
	first := f.next
	f.claims++
	f.follow("widget", "codex")
	h := f.h
	h.harness.compute["one"] = computeRecord{name: "Birch", paused: true}
	h.harness.compute["two"] = computeRecord{name: "Alder"}
	a := h.harness.agents["codex"]
	a.created = createdAgent{worker: "two", harness: "codex"}
	a.moved = 2
	h.harness.isolation["two"] = workerIsolation{moveAgents: true, seen: f.now}
	claim := func(key string, status int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(fmt.Sprintf(`{"claim_id":%q,"worker_id":"two","boot_id":"boot","repositories":["widget"],"thread_sessions":true,"sandboxed":true,"ready_agents":["codex"]}`, key)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
		req.Header.Set("Factory-Agent-Sessions", "1")
		if key == "prepare" {
			req.Header.Set("Factory-Fresh-Copy", "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("claim %s = %d", key, w.Code)
		}
		return w.Body.String()
	}
	claim("before", 204)
	call := func(person, method, body string) *httptest.ResponseRecorder {
		path := "/v1/threads/" + f.thread
		if method == "POST" {
			path += "/fresh"
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeAsDashboardSubmitter(w, req, restserver.Principal{ID: person, Role: "submitter"})
		return w
	}
	if mode == "canceled" {
		if _, err := f.store.Cancel(f.next); err != nil {
			t.Fatal(err)
		}
	}
	detail := call("alice", "GET", "").Body.String()
	if !strings.Contains(detail, "Waiting for files on Birch") || !strings.Contains(detail, `"destination":"Alder"`) {
		t.Fatalf("missing choice: %s", detail)
	}
	var ticket struct {
		Jobs []struct {
			Fresh json.RawMessage `json:"fresh"`
		}
	}
	if err := json.Unmarshal([]byte(detail), &ticket); err != nil {
		t.Fatal(err)
	}
	if mode == "preparation failed" {
		if ok, err := f.store.FreshCopy(t.Context(), f.thread, first, "alice", "two", "codex", a.moved, true); err != nil || !ok {
			t.Fatal("cannot confirm", err)
		}
		var c remoteClaimResponse
		response := claim("prepare", 200)
		if !strings.Contains(response, `"fresh_copy":true`) {
			t.Fatal("Worker cannot distinguish confirmation from an ordinary first run")
		}
		if err := json.Unmarshal([]byte(response), &c); err != nil {
			t.Fatal(err)
		}
		attempt := c.Attempt
		if err := f.store.FinishRemoteAttempt(restjobs.AttemptHandle{JobID: first, WorkerID: attempt.WorkerID, BootID: attempt.BootID, Generation: attempt.Generation, OwnerToken: attempt.OwnerToken}, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureWorkspace}); err != nil {
			t.Fatal(err)
		}
		if owner, err := f.store.FilesWorker(f.next, false); err != nil || owner != "one" {
			t.Fatal("lost original owner", owner, err)
		}
		claim("retry", 204)
		if !strings.Contains(call("alice", "GET", "").Body.String(), `"destination":"Alder"`) {
			t.Fatal("cannot ask again after failed preparation")
		}
		return
	}
	body := string(ticket.Jobs[1].Fresh)
	if !strings.Contains(body, first) || len(ticket.Jobs[2].Fresh) != 0 {
		t.Fatal("expected a single confirmation for the first correction")
	}
	if call("alice", "POST", strings.Replace(body, first, f.next, 1)).Code != 409 {
		t.Fatal("confirmed a later correction")
	}
	if call("bob", "POST", body).Code < 400 {
		t.Fatal("non-owner started work")
	}
	a.moved++
	if got := call("alice", "POST", body); got.Code != 409 {
		t.Fatalf("stale choice %d", got.Code)
	}
	a.moved--
	var busy [2]postgresHTTPWorkerClaim
	for i := range busy {
		key := fmt.Sprint("busy-", i)
		if _, _, err := f.store.AdmitSessionThreadAs(key, "alice", restjobs.Request{Repository: "widget", Task: key, Agent: "codex"}); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(claim(key, 200)), &busy[i]); err != nil {
			t.Fatal(err)
		}
	}
	before, err := f.store.GetThread(f.thread)
	if err != nil {
		t.Fatal(err)
	}
	answers := make(chan int, 2)
	for range 2 {
		go func() { answers <- call("alice", "POST", body).Code }()
	}
	if x, y := <-answers, <-answers; !(x == 204 && y == 409 || x == 409 && y == 204) {
		t.Fatalf("confirmations: %d, %d", x, y)
	}
	after, err := f.store.GetThread(f.thread)
	if err != nil || !after.Thread.UpdatedAt.After(before.Thread.UpdatedAt) || after.Thread.UpdatedBy != (restjobs.Changer{Kind: restjobs.ChangerPerson, ID: "alice"}) {
		t.Fatalf("confirmation did not update ticket: %v by %+v, previously %v: %v", after.Thread.UpdatedAt, after.Thread.UpdatedBy, before.Thread.UpdatedAt, err)
	}
	claim("full", 204)
	if got := finishPostgresHTTPWorkerJob(t, h, busy[0]); got.Code != 204 && got.Code != 200 {
		t.Fatal(got.Code)
	}
	if after := call("alice", "GET", "").Body.String(); strings.Contains(after, "Waiting for files") || strings.Contains(after, "\"fresh\":") {
		t.Fatal("still waiting for files after confirmation")
	}
	var started postgresHTTPWorkerClaim
	for range 2 {
		got := claim("after", 200)
		if strings.Contains(got, `"fresh_copy"`) || !strings.Contains(got, `"thread_position":1`) || !strings.Contains(got, "first") || !strings.Contains(got, "next") || json.Unmarshal([]byte(got), &started) != nil || started.Job.ID != first {
			t.Fatal("missing history, fresh copy or correction")
		}
	}
	claim("duplicate", 204)
	if call("alice", "POST", body).Code != 409 {
		t.Fatal("confirmed while running")
	}
	if got := finishPostgresHTTPWorkerJob(t, h, started); got.Code != 204 && got.Code != 200 {
		t.Fatal(got.Code)
	}
	if mode == "canceled" {
		claim("second", 204)
		return
	}
	if got := claim("second", 200); !strings.Contains(got, f.next) || strings.Contains(got, `"thread_position":1`) {
		t.Fatal("second correction did not follow the first")
	}
}
