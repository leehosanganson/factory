package restapi

import (
	"context"
	"net/http"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestEnvironmentWorkerTokenAuthenticatesControllerClaims(t *testing.T) {
	t.Setenv("FACTORY_WORKER_API_TOKEN", remoteTestSecret)
	secret, err := restserver.LoadRemoteWorkerSecret("/nonexistent/environment-only")
	if err != nil {
		t.Fatal(err)
	}
	store := &remoteWorkerStoreFake{claimErr: restjobs.ErrNoQueuedJobs}
	manager := newTestManager(t, restjobs.Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 10, MaxEventsPerJob: 10, MaxTaskBytes: 128})
	handler, err := New(manager, testAPIKeyObject(t), Config{
		MaxRequestBodyBytes: 2048, MaxTaskBytes: 128, RepositoryAliases: map[string]struct{}{"widget": {}},
		Ready: func() bool { return true }, ReadyError: func(context.Context) error { return nil },
		RemoteWorkerAPI: &RemoteWorkerAPIConfig{Secret: secret.Value(), Store: store},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"]}`
	for _, wrong := range []string{"", "wrong-token"} {
		response := remoteRequest(handler, "/v1/worker/claims", body, wrong)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("invalid token status=%d", response.Code)
		}
	}
	if store.claimCalls != 0 {
		t.Fatal("unauthorized request reached job store")
	}
	response := remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
	if response.Code != http.StatusNoContent {
		t.Fatalf("authenticated idle claim status=%d body=%s", response.Code, response.Body.String())
	}
	if store.claimCalls != 1 {
		t.Fatalf("authenticated claims=%d", store.claimCalls)
	}
}
