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

func finishedThread(t *testing.T, h *Handler) string {
	t.Helper()
	manager := h.manager.(*restjobs.LocalManager)
	created, _, err := manager.AdmitThreadAs("first", "alice", restjobs.Request{Repository: "widget", Task: "First", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Cancel(created.Jobs[0].ID); err != nil {
		t.Fatal(err)
	}
	return created.Thread.ID
}

func postAliceComment(h *Handler, thread, text, key string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"body": text})
	r := httptest.NewRequest(http.MethodPost, "/v1/threads/"+thread+"/comments", strings.NewReader(string(body)))
	r.Header.Set("Idempotency-Key", key)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: "alice", Role: "submitter"})
	return w
}

func TestFollowupSentRightAfterARestartIsQueued(t *testing.T) {
	h := recoveryHandler(t)
	thread := finishedThread(t, h)
	if h.CanExecute() {
		t.Fatal("an unchecked agent may not run work")
	}
	w := postAliceComment(h, thread, "Send it back, please.", "restart-1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"started_job_id"`) {
		t.Fatalf("follow-up after a restart: %d %s", w.Code, w.Body.String())
	}
	if h.CanExecute() {
		t.Fatal("queueing work made an unchecked agent ready")
	}
}

func TestFollowupWithNoAgentSaysNothingWasSent(t *testing.T) {
	h := recoveryHandler(t)
	thread := finishedThread(t, h)
	h.harness.agents["claude"].reconfirm = false
	w := postAliceComment(h, thread, "Send it back, please.", "out-1")
	assertError(t, w, http.StatusServiceUnavailable, "agent_unavailable")
	if !strings.Contains(w.Body.String(), "Nothing was sent") {
		t.Fatalf("message = %s", w.Body.String())
	}
}

func TestWorkIsNotAcceptedForAnUnavailableWorker(t *testing.T) {
	h := recoveryHandler(t)
	if !h.AcceptsWork() {
		t.Fatal("work is refused while the agent is only being checked")
	}
	h.recordWorkerReadiness("worker-1", false)
	if h.AcceptsWork() {
		t.Fatal("work is accepted although the Worker says it cannot run")
	}
	h.recordWorkerReadiness("worker-1", true)
	if !h.AcceptsWork() {
		t.Fatal("work is refused with a ready Worker")
	}
	h.config.ExecutionReady = func() bool { return false }
	if h.AcceptsWork() {
		t.Fatal("work is accepted before account setup")
	}
}
