package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type waitingStore interface {
	restjobs.Manager
	restjobs.ThreadStore
	ClaimNextAttempt() (restjobs.AttemptClaim, error)
	RecordVerificationEvidenceForAttempt(restjobs.AttemptHandle, restjobs.VerificationEvidence) error
	FinishAttempt(restjobs.AttemptHandle, restjobs.Status) error
}

// waitingFixture is alice's ticket on the projects-folder project "site", assigned to bob.
type waitingFixture struct {
	t      *testing.T
	store  waitingStore
	h      *Handler
	id     string
	report folderSyncRequest
	runs   []string
}

func newWaitingFixture(t *testing.T, store waitingStore) *waitingFixture {
	t.Helper()
	f := &waitingFixture{t: t, store: store, report: folderSyncRequest{BranchChecks: true, WorkerID: "worker", BootID: "boot", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}}}
	created, _, err := store.AdmitThreadAs("waiting-ticket", "alice", restjobs.Request{Repository: "site", Task: "change title"})
	if err != nil {
		t.Fatal(err)
	}
	f.id, f.runs = created.Thread.ID, []string{created.Jobs[0].ID}
	if _, err := store.AssignThreadOwnerAs(f.id, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	f.start()
	return f
}

// start gives the store a new Controller, which knows nothing the store does not hold.
func (f *waitingFixture) start() {
	f.h = newTestHandler(f.t, f.store, nil)
	f.h.config.DashboardOperatorID = "ops"
	f.h.folders.sync(f.report)
}

func (f *waitingFixture) followUp() {
	f.t.Helper()
	_, job, _, err := f.store.AdmitThreadJobAs(f.id, "follow-up-"+f.runs[len(f.runs)-1], "alice", restjobs.Request{Repository: "site", Task: "and now?"})
	if err != nil {
		f.t.Fatal(err)
	}
	f.runs = append(f.runs, job.ID)
}

func (f *waitingFixture) claim() restjobs.AttemptHandle {
	f.t.Helper()
	claimed, err := f.store.ClaimNextAttempt()
	if err != nil {
		f.t.Fatal(err)
	}
	return claimed.Attempt
}

func (f *waitingFixture) finish(status restjobs.Status, evidence restjobs.VerificationEvidence) {
	f.t.Helper()
	attempt := f.claim()
	if err := f.store.RecordVerificationEvidenceForAttempt(attempt, evidence); err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.FinishAttempt(attempt, status); err != nil {
		f.t.Fatal(err)
	}
}

func changed(path string) restjobs.VerificationEvidence {
	return restjobs.VerificationEvidence{Changes: []restjobs.ChangedFile{{Path: path, Added: 1}}}
}

// offered returns the run whose change p can approve, "accept" when Approve would only close the ticket, or "".
func (f *waitingFixture) offered(p restserver.Principal) string {
	f.t.Helper()
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/threads/"+f.id, nil)
	if p.Role == "operator" {
		f.h.ServeAsDashboardOperator(res, req)
	} else {
		f.h.ServeAsDashboardSubmitter(res, req, p)
	}
	var detail struct {
		Jobs []struct {
			ID        string        `json:"id"`
			CanAccept bool          `json:"can_accept"`
			Folder    *FolderResult `json:"folder_result"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &detail); err != nil || res.Code != http.StatusOK || len(detail.Jobs) != len(f.runs) {
		f.t.Fatalf("read the ticket: %d %s", res.Code, res.Body)
	}
	offer := ""
	for _, job := range detail.Jobs {
		if job.CanAccept {
			offer += "accept"
		}
		if job.Folder != nil && job.Folder.CanApprove {
			offer += job.ID
		}
	}
	return offer
}

func (f *waitingFixture) wantOffer(want string) {
	f.t.Helper()
	for _, p := range []restserver.Principal{alice, bob, ops} {
		if got := f.offered(p); got != want {
			f.t.Fatalf("%s is offered %q, want %q (runs %v)", p.ID, got, want, f.runs)
		}
	}
}

// approve posts Approve from a screen that shows seen as the latest run.
func (f *waitingFixture) approve(p restserver.Principal, seen string) *httptest.ResponseRecorder {
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/threads/"+f.id+"/merge", nil)
	if seen != "" {
		req.Header.Set("If-Match", `"`+seen+`"`)
	}
	if p.Role == "operator" {
		f.h.ServeAsDashboardOperator(res, req)
	} else {
		f.h.ServeAsDashboardSubmitter(res, req, p)
	}
	return res
}

func (f *waitingFixture) done() bool {
	f.t.Helper()
	snapshot, err := f.store.GetThread(f.id)
	if err != nil {
		f.t.Fatal(err)
	}
	return snapshot.Thread.CompletedAt != nil
}

// apply approves as p and lets the Worker apply the change; it must be run's.
func (f *waitingFixture) apply(p restserver.Principal, run string) {
	f.t.Helper()
	latest := f.runs[len(f.runs)-1]
	if res := f.approve(p, latest); res.Code != http.StatusAccepted {
		f.t.Fatalf("approve: %d %s", res.Code, res.Body)
	}
	if res := f.approve(p, latest); res.Code != http.StatusConflict {
		f.t.Fatalf("second approve while applying: %d %s", res.Code, res.Body)
	}
	actions := f.h.folders.sync(f.report).Actions
	if len(actions) != 1 || actions[0].Kind != "apply" || actions[0].ShortID != run[:8] {
		f.t.Fatalf("Worker was sent %+v, want the change of run %s", actions, run)
	}
	report := f.report
	report.Results = []folderResultDTO{{ID: actions[0].ID, OK: true}}
	f.h.folders.sync(report)
	if !f.done() {
		f.t.Fatal("the ticket is still open after its change was applied")
	}
	wantMergeError(f.t, f.approve(p, latest), http.StatusConflict, "thread_closed")
	f.wantOffer("")
}

func TestWaitingFolderChangeStaysApprovable(t *testing.T) {
	answer := restjobs.VerificationEvidence{Reply: "It is blue."}
	for _, test := range []struct {
		name  string
		later func(f *waitingFixture)
		want  int // the run Approve applies
	}{
		{"answer only", func(f *waitingFixture) { f.finish(restjobs.StatusSucceeded, answer) }, 0},
		{"second change", func(f *waitingFixture) { f.finish(restjobs.StatusSucceeded, changed("footer")) }, 1},
		{"failed run", func(f *waitingFixture) { f.finish(restjobs.StatusFailed, changed("half-done")) }, 0},
		{"stopped run", func(f *waitingFixture) {
			if _, err := f.store.Cancel(f.runs[1]); err != nil {
				f.t.Fatal(err)
			}
		}, 0},
	} {
		for _, approver := range []restserver.Principal{alice, bob, ops} {
			t.Run(test.name+"/"+approver.ID, func(t *testing.T) {
				f := newWaitingFixture(t, newTestManager(t, managerConfig(4, 16, 8)))
				f.finish(restjobs.StatusSucceeded, changed("title"))
				f.wantOffer(f.runs[0])
				f.followUp()
				test.later(f)
				f.wantOffer(f.runs[test.want])
				if res := f.approve(mallory, f.runs[1]); res.Code != http.StatusNotFound {
					t.Fatalf("someone else: %d %s", res.Code, res.Body)
				}
				wantMergeError(t, f.approve(approver, f.runs[0]), http.StatusConflict, "newer_run")
				f.apply(approver, f.runs[test.want])
			})
		}
	}
}

func TestWaitingFolderChangeIsHeldWhileALaterRunWorks(t *testing.T) {
	f := newWaitingFixture(t, newTestManager(t, managerConfig(4, 16, 8)))
	f.finish(restjobs.StatusSucceeded, changed("title"))
	f.followUp()
	f.wantOffer("")
	wantMergeError(t, f.approve(alice, f.runs[1]), http.StatusConflict, "run_in_progress")
	attempt := f.claim()
	f.wantOffer("")
	wantMergeError(t, f.approve(alice, f.runs[1]), http.StatusConflict, "run_in_progress")
	if err := f.store.FinishAttempt(attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	f.wantOffer(f.runs[0])

	// A run that starts after the approval holds the change back again.
	if res := f.approve(alice, f.runs[1]); res.Code != http.StatusAccepted {
		t.Fatalf("approve: %d %s", res.Code, res.Body)
	}
	f.followUp()
	if actions := f.h.folders.sync(f.report).Actions; len(actions) != 0 || f.done() {
		t.Fatalf("a change was applied under a newer run: %+v", actions)
	}
}

// Without If-Match the caller approves whatever change is newest when the request arrives.
func TestApproveWithoutIfMatchTakesTheNewestFolderChange(t *testing.T) {
	f := newWaitingFixture(t, newTestManager(t, managerConfig(4, 16, 8)))
	f.finish(restjobs.StatusSucceeded, changed("title"))
	f.followUp()
	f.finish(restjobs.StatusSucceeded, changed("footer"))
	if res := f.approve(alice, ""); res.Code != http.StatusAccepted {
		t.Fatalf("approve: %d %s", res.Code, res.Body)
	}
	if actions := f.h.folders.sync(f.report).Actions; len(actions) != 1 || actions[0].ShortID != f.runs[1][:8] {
		t.Fatalf("Worker was sent %+v, want the change of run %s", actions, f.runs[1])
	}
}

func TestWaitingFolderChangeNeedsTheAgentsQuestionAnswered(t *testing.T) {
	f := newWaitingFixture(t, newTestManager(t, managerConfig(4, 16, 8)))
	f.finish(restjobs.StatusSucceeded, changed("title"))
	f.followUp()
	f.finish(restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Which blue?", AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "Which blue?"}})
	f.wantOffer("")
	wantMergeError(t, f.approve(alice, f.runs[1]), http.StatusUnprocessableEntity, "not_available")
	f.followUp()
	f.finish(restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Kept as it was."})
	f.wantOffer(f.runs[0])
}

// Once the waiting change is in the project, an answer closes the ticket on its own.
func TestAppliedFolderChangeIsNotOfferedAgain(t *testing.T) {
	f := newWaitingFixture(t, newTestManager(t, managerConfig(4, 16, 8)))
	f.finish(restjobs.StatusSucceeded, changed("title"))
	action, ok := f.h.folders.queue("apply", "site", f.runs[0][:8])
	if !ok {
		t.Fatal("apply was not queued")
	}
	f.h.folders.sync(f.report)
	report := f.report
	report.Results = []folderResultDTO{{ID: action.ID, OK: true}}
	f.h.folders.sync(report)
	f.wantOffer("")
	f.followUp()
	f.finish(restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "It is blue."})
	f.wantOffer("accept")
	if res := f.approve(alice, f.runs[1]); res.Code != http.StatusOK || !f.done() {
		t.Fatalf("approve: %d %s", res.Code, res.Body)
	}
}

func TestWaitingFolderChangeSurvivesControllerRestart(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	open := func() *restjobs.SQLiteStore {
		t.Helper()
		store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "jobs.db"), managerConfig(4, 16, 8))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		return store
	}
	store := open()
	f := newWaitingFixture(t, store)
	f.finish(restjobs.StatusSucceeded, changed("title"))
	f.followUp()
	f.finish(restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "It is blue."})
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	f.store = open()
	f.h = newTestHandler(t, f.store, nil)
	f.h.config.DashboardOperatorID = "ops"
	// Until the Worker reports the project, Approve must not close the ticket without the change.
	f.wantOffer("")
	wantMergeError(t, f.approve(alice, f.runs[1]), http.StatusServiceUnavailable, "folder_unavailable")
	f.h.folders.sync(f.report)
	f.wantOffer(f.runs[0])

	// A restart cuts the next run off for good. That needs a person first, so nothing is offered until the run after it.
	f.followUp()
	f.claim()
	if err := f.store.(*restjobs.SQLiteStore).CloseStore(); err != nil {
		t.Fatal(err)
	}
	f.store = open()
	f.start()
	f.wantOffer("")
	if res := f.approve(alice, f.runs[2]); res.Code != http.StatusConflict && res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("approve after a run was cut off: %d %s", res.Code, res.Body)
	}
	f.followUp()
	f.wantOffer("")
	f.finish(restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Still blue."})
	f.wantOffer(f.runs[0])
	f.apply(alice, f.runs[0])
}
