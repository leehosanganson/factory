package restapi

import (
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBusyWorkerHeartbeatRenewsAndInvalidatesReadiness(t *testing.T) {
	store := &remoteWorkerStoreFake{}
	h := newRemoteWorkerHandler(t, store).(*Handler)
	h.config.RequireWorkerReadiness = true
	now := time.Now()
	h.now = func() time.Time { return now }
	body := `{"generation":1,"owner_token":"` + remoteTestToken + `","worker_id":"worker-1","boot_id":"boot-1","execution_ready":true}`
	path := "/v1/worker/attempts/" + remoteTestJobID + "/heartbeat"
	response := remoteRequest(h, path, body, remoteTestSecret)
	if response.Code != http.StatusOK || !h.CanExecute() {
		t.Fatalf("busy Worker not renewed: %d %s", response.Code, response.Body.String())
	}
	now = now.Add(10 * time.Second)
	response = remoteRequest(h, path, body, remoteTestSecret)
	now = now.Add(10 * time.Second)
	if response.Code != http.StatusOK || !h.CanExecute() {
		t.Fatal("busy readiness expired despite heartbeats")
	}
	body = `{"generation":1,"owner_token":"` + remoteTestToken + `","worker_id":"worker-1","boot_id":"boot-1","execution_ready":false}`
	response = remoteRequest(h, path, body, remoteTestSecret)
	if response.Code != http.StatusOK || h.CanExecute() {
		t.Fatal("failed credential state did not block admission")
	}
	store.heartbeatErr = restjobs.ErrStaleAttempt
	body = strings.Replace(body, `"execution_ready":false`, `"execution_ready":true`, 1)
	response = remoteRequest(h, path, body, remoteTestSecret)
	if response.Code == http.StatusOK || h.CanExecute() {
		t.Fatal("stale attempt renewed readiness")
	}
}

func TestUnconfiguredWorkerDoesNotClaimQueuedWork(t *testing.T) {
	store := &remoteWorkerStoreFake{}
	h := newRemoteWorkerHandler(t, store).(*Handler)
	h.config.RequireWorkerReadiness = true
	body := `{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"],"execution_ready":false}`
	response := remoteRequest(h, "/v1/worker/claims", body, remoteTestSecret)
	if response.Code != http.StatusNoContent || store.claimCalls != 0 || h.CanExecute() {
		t.Fatalf("unconfigured worker claimed work: status=%d calls=%d", response.Code, store.claimCalls)
	}
}

func TestLegacyWorkerCannotBypassRequiredCredentialGate(t *testing.T) {
	store := &remoteWorkerStoreFake{}
	h := newRemoteWorkerHandler(t, store).(*Handler)
	h.config.RequireWorkerReadiness = true
	body := `{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"]}`
	response := remoteRequest(h, "/v1/worker/claims", body, remoteTestSecret)
	if response.Code != http.StatusNoContent || store.claimCalls != 0 {
		t.Fatalf("legacy Worker bypassed readiness: status=%d claims=%d", response.Code, store.claimCalls)
	}
}

func TestWorkerReadinessExpiresWithoutReplayingWork(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	h := newTestHandler(t, manager, func() bool { return true })
	h.config.RequireWorkerReadiness = true
	now := time.Now()
	h.now = func() time.Time { return now }
	if h.CanExecute() {
		t.Fatal("ready without configured Worker")
	}
	h.workerReadyUntil = now.Add(15 * time.Second)
	if !h.CanExecute() {
		t.Fatal("configured polling Worker not ready")
	}
	now = now.Add(16 * time.Second)
	if h.CanExecute() {
		t.Fatal("stale Worker remains ready")
	}
}

func TestExecutionGateBlocksAdmissionButNotInspection(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	handler := newTestHandler(t, manager, func() bool { return true })
	handler.config.ExecutionReady = func() bool { return false }
	for _, path := range []string{"/v1/jobs", "/v1/threads", "/v1/schedules"} {
		response := request(handler, http.MethodPost, path, `{}`, true)
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s admitted before execution ready: %d", path, response.Code)
		}
	}
	response := request(handler, http.MethodGet, "/v1/jobs", "", true)
	if response.Code != http.StatusOK {
		t.Fatalf("inspection blocked: %d", response.Code)
	}
}

func TestExecutionGateDoesNotExposeReadinessBeforeAuthentication(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	h := newTestHandler(t, manager, func() bool { return true })
	for _, ready := range []bool{false, true} {
		h.config.ExecutionReady = func() bool { return ready }
		for _, path := range []string{"/v1/jobs", "/v1/threads", "/v1/schedules"} {
			w := request(h, http.MethodPost, path, `{}`, false)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("ready=%v path=%s status=%d", ready, path, w.Code)
			}
		}
	}
}

func TestExecutionGatePreservesHiddenSubmitterRoute(t *testing.T) {
	h := newTestHandler(t, newTestManager(t, managerConfig(4, 8, 8)), func() bool { return true })
	for _, ready := range []bool{false, true} {
		h.config.ExecutionReady = func() bool { return ready }
		r := httptest.NewRequest("POST", "/v1/schedules", strings.NewReader(`{}`))
		w := httptest.NewRecorder()
		h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: "alice", Role: "submitter"})
		if w.Code != http.StatusNotFound {
			t.Fatalf("ready=%v hidden route status=%d", ready, w.Code)
		}
	}
}
