package restapi

import (
	"net/http"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

type liveNotesFake struct {
	remoteWorkerStoreFake
	announced []restjobs.AttemptHandle
	taken     int
	acked     []int64
	closed    int
	batch     restjobs.LiveNoteBatch
	ackErr    error
	// handles records the attempt handle of each take, ack and close, as the store received it.
	handles []restjobs.AttemptHandle
}

func (f *liveNotesFake) AnnounceLiveNotes(attempt restjobs.AttemptHandle) error {
	f.announced = append(f.announced, attempt)
	return nil
}

func (f *liveNotesFake) TakeLiveNotes(handle restjobs.AttemptHandle, _ bool) (restjobs.LiveNoteBatch, error) {
	f.handles = append(f.handles, handle)
	f.taken++
	return f.batch, nil
}

func (f *liveNotesFake) AckLiveNotes(handle restjobs.AttemptHandle, batch int64, _ bool) error {
	f.handles = append(f.handles, handle)
	f.acked = append(f.acked, batch)
	return f.ackErr
}

func (f *liveNotesFake) CloseLiveNotes(handle restjobs.AttemptHandle) error {
	f.handles = append(f.handles, handle)
	f.closed++
	return nil
}

func liveClaimFake(request restjobs.Request) *liveNotesFake {
	return &liveNotesFake{remoteWorkerStoreFake: remoteWorkerStoreFake{claim: restjobs.AttemptClaim{
		Job:     restjobs.Snapshot{ID: remoteTestJobID, Request: request},
		Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 3, OwnerToken: remoteTestToken, WorkerID: "worker-1", BootID: "boot-1"},
	}}}
}

// The uncertain marker is a field only live-notes Workers decode, so older Workers never receive it.
func TestRemoteClaimMarksUncertainNotesOnlyForLiveNotesWorkers(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
	}{
		{"older Worker", `"repositories":["widget"]`, ""},
		{"capable Worker", `"repositories":["widget"],"live_notes":true`, `"uncertain":true`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := liveClaimFake(restjobs.Request{Repository: "widget", Task: "inspect"})
			store.claim.Job.Comments = &restjobs.TicketComments{Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC), Body: "maybe", Uncertain: true}}}
			handler := newRemoteWorkerHandler(t, store)
			body := `{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1",` + tc.body + `}`
			response := remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
			if response.Code != http.StatusOK {
				t.Fatalf("claim status=%d body=%s", response.Code, response.Body.String())
			}
			got := strings.Contains(response.Body.String(), `"uncertain":true`)
			if got != (tc.want != "") {
				t.Fatalf("uncertain marker present=%v in %s", got, response.Body.String())
			}
		})
	}
}

// Only a Worker that sends live_notes is announced. Older Workers keep notes for the next claim.
func TestRemoteClaimAnnouncesLiveNotesOnlyForCapableWorkers(t *testing.T) {
	plain := restjobs.Request{Repository: "widget", Task: "inspect"}
	for _, tc := range []struct {
		name      string
		body      string
		request   restjobs.Request
		announced int
	}{
		{"older Worker", `"repositories":["widget"]`, plain, 0},
		{"capable Worker", `"repositories":["widget"],"live_notes":true`, plain, 1},
		{"notebook hand-off", `"repositories":["widget"],"live_notes":true,"notebook_sources":true`, restjobs.Request{Repository: "widget", Task: "draft", Sources: []string{"notes.md"}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := liveClaimFake(tc.request)
			handler := newRemoteWorkerHandler(t, store)
			body := `{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1",` + tc.body + `}`
			response := remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
			if response.Code != http.StatusOK {
				t.Fatalf("claim status=%d body=%s", response.Code, response.Body.String())
			}
			if len(store.announced) != tc.announced {
				t.Fatalf("announcements=%d, want %d", len(store.announced), tc.announced)
			}
			if tc.announced == 1 && store.announced[0].Generation != 3 {
				t.Fatalf("announced generation=%d, want the claim's generation 3", store.announced[0].Generation)
			}
		})
	}
}

func TestRemoteLiveNotesEndpoints(t *testing.T) {
	attemptBody := `{"generation":3,"owner_token":"` + remoteTestToken + `","worker_id":"worker-1","boot_id":"boot-1"}`
	path := "/v1/worker/attempts/" + remoteTestJobID + "/live-notes/"

	t.Run("take returns the batch with attribution", func(t *testing.T) {
		store := &liveNotesFake{batch: restjobs.LiveNoteBatch{Batch: 2, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC), Body: "try the cache"}}}}
		response := remoteRequest(newRemoteWorkerHandler(t, store), path+"take", attemptBody, remoteTestSecret)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"batch":2`) || !strings.Contains(response.Body.String(), `"body":"try the cache"`) {
			t.Fatalf("take=(%d,%s)", response.Code, response.Body.String())
		}
	})

	t.Run("take with nothing waiting is an empty batch", func(t *testing.T) {
		store := &liveNotesFake{}
		response := remoteRequest(newRemoteWorkerHandler(t, store), path+"take", attemptBody, remoteTestSecret)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"notes":[]`) {
			t.Fatalf("empty take=(%d,%s)", response.Code, response.Body.String())
		}
	})

	t.Run("ack and close pass the batch through", func(t *testing.T) {
		store := &liveNotesFake{}
		handler := newRemoteWorkerHandler(t, store)
		if response := remoteRequest(handler, path+"ack", `{"generation":3,"owner_token":"`+remoteTestToken+`","worker_id":"worker-1","boot_id":"boot-1","batch":2,"delivered":true}`, remoteTestSecret); response.Code != http.StatusNoContent {
			t.Fatalf("ack=%d %s", response.Code, response.Body.String())
		}
		if response := remoteRequest(handler, path+"close", attemptBody, remoteTestSecret); response.Code != http.StatusNoContent {
			t.Fatalf("close=%d %s", response.Code, response.Body.String())
		}
		if len(store.acked) != 1 || store.acked[0] != 2 || store.closed != 1 {
			t.Fatalf("acked=%v closed=%d", store.acked, store.closed)
		}
	})

	t.Run("requests are strict and fenced", func(t *testing.T) {
		store := &liveNotesFake{ackErr: restjobs.ErrStaleAttempt}
		handler := newRemoteWorkerHandler(t, store)
		for _, tc := range []struct {
			name, action, body string
			want               int
		}{
			{"unknown field", "take", `{"generation":3,"owner_token":"` + remoteTestToken + `","worker_id":"worker-1","boot_id":"boot-1","extra":1}`, http.StatusBadRequest},
			{"batch zero", "ack", `{"generation":3,"owner_token":"` + remoteTestToken + `","worker_id":"worker-1","boot_id":"boot-1","batch":0,"delivered":true}`, http.StatusBadRequest},
			{"stale ack", "ack", `{"generation":3,"owner_token":"` + remoteTestToken + `","worker_id":"worker-1","boot_id":"boot-1","batch":1,"delivered":true}`, http.StatusConflict},
			{"unknown action", "pause", attemptBody, http.StatusNotFound},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if response := remoteRequest(handler, path+tc.action, tc.body, remoteTestSecret); response.Code != tc.want {
					t.Fatalf("status=%d body=%s, want %d", response.Code, response.Body.String(), tc.want)
				}
			})
		}
	})

	t.Run("take, ack and close carry the worker and boot identity to the store", func(t *testing.T) {
		store := &liveNotesFake{}
		handler := newRemoteWorkerHandler(t, store)
		remoteRequest(handler, path+"take", attemptBody, remoteTestSecret)
		remoteRequest(handler, path+"ack", `{"generation":3,"owner_token":"`+remoteTestToken+`","worker_id":"worker-1","boot_id":"boot-1","batch":2,"delivered":true}`, remoteTestSecret)
		remoteRequest(handler, path+"close", attemptBody, remoteTestSecret)
		if len(store.handles) != 3 {
			t.Fatalf("store received %d handles, want 3", len(store.handles))
		}
		for _, handle := range store.handles {
			if handle.JobID != remoteTestJobID || handle.Generation != 3 || handle.OwnerToken != remoteTestToken || handle.WorkerID != "worker-1" || handle.BootID != "boot-1" {
				t.Fatalf("handle = %+v", handle)
			}
		}
	})

	t.Run("a store without live notes refuses them", func(t *testing.T) {
		store := &remoteWorkerStoreFake{}
		response := remoteRequest(newRemoteWorkerHandler(t, store), path+"take", attemptBody, remoteTestSecret)
		if response.Code != http.StatusNotImplemented {
			t.Fatalf("status=%d, want 501", response.Code)
		}
	})
}

func TestLiveNotesEligibilityExcludesReplyCombineAndNotebookJobs(t *testing.T) {
	h := &Handler{folders: &folderRegistry{projects: []FolderProject{{Name: "notes", Kind: projectsfolder.NotebookKind}}}}
	if !h.liveNotesEligible(restjobs.Snapshot{Request: restjobs.Request{Repository: "widget", Task: "inspect"}}) {
		t.Fatal("ordinary job is not eligible")
	}
	for name, job := range map[string]restjobs.Snapshot{
		"reply":           {Request: restjobs.Request{Repository: "widget", Reply: &restjobs.ReplyRef{}}},
		"combine":         {Request: restjobs.Request{Repository: "widget", Combine: &restjobs.Combine{}}},
		"notebook source": {Request: restjobs.Request{Repository: "widget", Sources: []string{"notes.md"}}},
		"folder notebook": {Request: restjobs.Request{Repository: "notes", Task: "draft"}},
		"notebook result": {Request: restjobs.Request{Repository: "widget", Task: "draft"}, Verification: &restjobs.VerificationEvidence{Limitations: []string{restjobs.LimitationNotebookChecksSkipped}}},
	} {
		if h.liveNotesEligible(job) {
			t.Errorf("%s job is eligible for live notes", name)
		}
	}
}
