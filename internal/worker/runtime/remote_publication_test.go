package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestRemoteWorkerRetriesIdenticalPublicationIntent(t *testing.T) {
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies = append(bodies, string(body))
		if len(bodies) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"recorded"}`))
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
	attempt := remoteWorkerAttempt{JobID: "00000000-0000-4000-8000-000000000002", Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"}
	if err := client.recordPublicationIntent(context.Background(), attempt, strings.Repeat("b", 40)); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || bodies[0] != bodies[1] {
		t.Fatalf("intent changed during retry: %+v", bodies)
	}
}

func TestRemoteWorkerReportsUncertainPublicationDespiteCancellation(t *testing.T) {
	var finished remoteWorkerFinish
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"finished"}`))
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
	claim := remoteWorkerClaim{Attempt: remoteWorkerAttempt{JobID: "00000000-0000-4000-8000-000000000002", Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"}}
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{cancellationRequested: true}
	err := finishRemoteExecutionWithPublication(context.Background(), func() {}, heartbeat, restserver.RemoteWorkerConfig{}, client, claim, remoteCheckEvidence(nil), context.Canceled, &restjobs.RemotePublicationResult{Uncertain: true}, nil)
	if err != nil || finished.Status != restjobs.StatusFailed || finished.Publication == nil || !finished.Publication.Uncertain {
		t.Fatalf("uncertain write hidden: %+v %v", finished, err)
	}
}

func TestRemoteWorkerRejectsUnsupportedRequiredPublication(t *testing.T) {
	const jobID = "00000000-0000-4000-8000-000000000002"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claim := remoteWorkerClaim{Publication: &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}, Job: remoteWorkerJob{ID: jobID}, Attempt: remoteWorkerAttempt{JobID: jobID, Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"}}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(claim); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, workerID: "worker-a", bootID: "boot-a", repositories: []string{"widget"}, client: server.Client(), secret: "test-secret"}
	claim, err := client.claim(context.Background(), "claim-a")
	if err == nil || claim != nil {
		t.Fatalf("unsupported publication accepted: %+v %v", claim, err)
	}
}
