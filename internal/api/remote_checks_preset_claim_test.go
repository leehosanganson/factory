package restapi

import (
	"net/http"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// remoteWorkerPresetStore adds a saved check preset to the remote claim fake.
type remoteWorkerPresetStore struct {
	*remoteWorkerStoreFake
	preset string
}

func (s remoteWorkerPresetStore) ProjectCheckPreset(string) (string, error) {
	return s.preset, nil
}

func (s remoteWorkerPresetStore) SetProjectCheckPreset(string, string) error {
	return nil
}

func TestRemoteClaimSendsTheProjectCheckPresetWithTheJob(t *testing.T) {
	claim := restjobs.AttemptClaim{
		Job:     restjobs.Snapshot{ID: remoteTestJobID, Request: restjobs.Request{Repository: "widget", Task: "inspect"}},
		Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 3, OwnerToken: remoteTestToken, WorkerID: "worker-1", BootID: "boot-1"},
	}
	body := `{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"],"checks_presets":true}`
	for _, tt := range []struct {
		name  string
		store RemoteWorkerStore
		want  string
	}{
		{name: "saved website preset", store: remoteWorkerPresetStore{remoteWorkerStoreFake: &remoteWorkerStoreFake{claim: claim}, preset: restjobs.ProjectChecksWebsite}, want: `"checks_preset":"website"`},
		{name: "saved none preset", store: remoteWorkerPresetStore{remoteWorkerStoreFake: &remoteWorkerStoreFake{claim: claim}, preset: restjobs.ProjectChecksNone}, want: `"checks_preset":"none"`},
		{name: "store without presets is automatic", store: &remoteWorkerStoreFake{claim: claim}, want: `"checks_preset":"automatic"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			handler := newRemoteWorkerHandler(t, tt.store)
			response := remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), tt.want) {
				t.Fatalf("claim response=(%d,%s), want %s", response.Code, response.Body.String(), tt.want)
			}
		})
	}
}

// A Worker that predates checks_preset sends no checks_presets flag. Its strict
// response decoder would reject the field, so the claim must omit it.
func TestRemoteClaimOmitsTheChecksPresetForAWorkerThatPredatesIt(t *testing.T) {
	claim := restjobs.AttemptClaim{
		Job:     restjobs.Snapshot{ID: remoteTestJobID, Request: restjobs.Request{Repository: "widget", Task: "inspect"}},
		Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 3, OwnerToken: remoteTestToken, WorkerID: "worker-1", BootID: "boot-1"},
	}
	store := remoteWorkerPresetStore{remoteWorkerStoreFake: &remoteWorkerStoreFake{claim: claim}, preset: restjobs.ProjectChecksWebsite}
	handler := newRemoteWorkerHandler(t, store)
	body := `{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"]}`
	response := remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "checks_preset") {
		t.Fatalf("older Worker claim=(%d,%s), want no checks_preset", response.Code, response.Body.String())
	}
}
