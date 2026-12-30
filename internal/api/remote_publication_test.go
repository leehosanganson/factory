package restapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type remotePublicationStoreFake struct {
	remoteWorkerStoreFake
	intent      restjobs.ProviderAttempt
	intentCalls int
	policy      restjobs.RemotePublicationPolicy
	bindErr     error
	result      *restjobs.RemotePublicationResult
}

func (f *remotePublicationStoreFake) RecordRemotePublicationCommit(a restjobs.AttemptHandle, commit string) error {
	f.intentCalls++
	f.intent = restjobs.ProviderAttempt{Generation: a.Generation, Branch: "factory/job/" + a.JobID, Commit: commit}
	return nil
}

func (f *remotePublicationStoreFake) BindRemotePublicationPolicy(_ restjobs.AttemptHandle, policy restjobs.RemotePublicationPolicy) (restjobs.RemotePublicationPolicy, error) {
	f.policy = policy
	return policy, f.bindErr
}

func (f *remotePublicationStoreFake) FinishRemotePublicationAttempt(_ restjobs.AttemptHandle, _ restjobs.Status, _ restjobs.VerificationEvidence, result restjobs.RemotePublicationResult) error {
	f.result = &result
	return nil
}

func TestRemotePublicationFinishCarriesBoundedOutcome(t *testing.T) {
	store := &remotePublicationStoreFake{}
	handler := newRemoteWorkerHandler(t, store)
	body := `{"generation":1,"owner_token":"` + remoteTestToken + `","worker_id":"worker-1","boot_id":"boot-1","status":"failed","evidence":{"checks":[],"limitations":[]},"publication":{"uncertain":true}}`
	response := remoteRequest(handler, "/v1/worker/attempts/"+remoteTestJobID+"/finish", body, remoteTestSecret)
	if response.Code != http.StatusOK || store.result == nil || !store.result.Uncertain {
		t.Fatalf("publication result lost: %d %s", response.Code, response.Body.String())
	}
}

type reviewClaimStore struct {
	remotePublicationStoreFake
	capable bool
}

func (s *reviewClaimStore) ClaimRemoteAttemptWithFolders(_ context.Context, _, _, _ string, _ []string, folders restjobs.FolderEligibility, _ bool, _ []string, _ []restjobs.HarnessSelection) (restjobs.AttemptClaim, error) {
	s.capable = folders.ContinuePR
	return s.claim, nil
}

func TestRemoteClaimReviewCapability(t *testing.T) {
	for _, version := range []string{"1", "2"} {
		for _, tc := range []struct {
			name          string
			moved, update bool
		}{
			{"correction", false, false},
			{"moved correction", true, false},
			{"update", false, true},
			{"moved update", true, true},
		} {
			t.Run(version+"/"+tc.name, func(t *testing.T) {
				store := &reviewClaimStore{}
				store.claim.ThreadID = "ticket"
				store.claim.Attempt = restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 1, OwnerToken: remoteTestToken, WorkerID: "worker-1", BootID: "boot-1"}
				store.claim.Job = restjobs.Snapshot{ID: remoteTestJobID, Request: restjobs.Request{Repository: "widget", Task: tc.name}}
				if tc.update {
					store.claim.Job.Request.UpdateOf = "previous"
				}
				handler := newRemoteWorkerHandler(t, store).(*Handler)
				handler.config.RemoteWorkerAPI.PublicationPolicies = map[string]restjobs.RemotePublicationPolicy{"widget": {Provider: "github", Repository: "acme/widget", BaseBranch: "main", PullNumber: 3, Moved: tc.moved}}
				req := httptest.NewRequest(http.MethodPost, "/v1/worker/claims", strings.NewReader(`{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"],"thread_sessions":true,"sandboxed":true}`))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
				req.Header.Set("Factory-Continue-PR", version)
				req.Header.Set("Factory-Move-PR", "1")
				res := httptest.NewRecorder()
				handler.ServeHTTP(res, req)
				want := 200
				if tc.update && version == "1" {
					want = 204
				}
				if handler.harness.isolation["worker-1"].updatePR != (version == "2") {
					t.Fatal("review actions do not match the advertised Worker version")
				}
				if res.Code != want || store.capable != (version == "2") {
					t.Fatalf("claim: status %d, want %d; update capability %t", res.Code, want, store.capable)
				}
			})
		}
	}
}

func TestRemoteClaimPersistsTrustedPublicationPolicyBeforeReturning(t *testing.T) {
	store := &remotePublicationStoreFake{remoteWorkerStoreFake: remoteWorkerStoreFake{claim: restjobs.AttemptClaim{
		Job:     restjobs.Snapshot{ID: remoteTestJobID, Request: restjobs.Request{Repository: "widget", Task: "task"}},
		Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 1, OwnerToken: remoteTestToken, WorkerID: "worker-1", BootID: "boot-1"},
	}}}
	handler := newRemoteWorkerHandler(t, store).(*Handler)
	handler.config.RemoteWorkerAPI.PublicationPolicies = map[string]restjobs.RemotePublicationPolicy{"widget": {Provider: "github", Repository: "acme/widget", BaseBranch: "main"}}
	body := `{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"]}`
	response := remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"publication":{"provider":"github","repository":"acme/widget","base_branch":"main"}`) || store.policy.Repository != "acme/widget" {
		t.Fatalf("missing durable policy: %d %s", response.Code, response.Body.String())
	}
	store.claim.Job.Request.UpdateOf = remoteTestJobID
	store.policy.PullNumber = 3
	handler.config.RemoteWorkerAPI.PublicationPolicies["widget"] = store.policy
	response = remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
	if response.Code != 204 || store.finishEvidence.Failure != restjobs.FailureUpdateWorker {
		t.Fatal("older Worker took update", response.Code)
	}
	store.bindErr = restjobs.ErrStaleAttempt
	response = remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
	if response.Code == http.StatusOK || strings.Contains(response.Body.String(), remoteTestToken) {
		t.Fatalf("unbound attempt leaked: %d %s", response.Code, response.Body.String())
	}
}

func TestRemotePublicationIntentRequiresAuthenticatedAttempt(t *testing.T) {
	store := &remotePublicationStoreFake{}
	handler := newRemoteWorkerHandler(t, store)
	body := `{"generation":1,"owner_token":"` + strings.Repeat("a", 64) + `","worker_id":"worker-1","boot_id":"boot-1","commit":"` + strings.Repeat("b", 40) + `"}`
	path := "/v1/worker/attempts/" + remoteTestJobID + "/provider-intent"
	response := remoteRequest(handler, path, body, "")
	if response.Code != http.StatusUnauthorized || store.intentCalls != 0 {
		t.Fatalf("unauthenticated intent: %d", response.Code)
	}
	response = remoteRequest(handler, path, body, remoteTestSecret)
	if response.Code != http.StatusOK || store.intentCalls != 1 {
		t.Fatalf("intent not persisted: %d %s", response.Code, response.Body.String())
	}
	if store.intent.Commit != strings.Repeat("b", 40) || store.intent.Branch != "factory/job/"+remoteTestJobID || store.intent.Generation != 1 {
		t.Fatalf("wrong intent: %+v", store.intent)
	}
	response = remoteRequest(handler, path, strings.Replace(body, strings.Repeat("b", 40), "not-a-commit", 1), remoteTestSecret)
	if response.Code != http.StatusBadRequest || store.intentCalls != 1 {
		t.Fatalf("invalid commit accepted: %d", response.Code)
	}
}
