package restapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// newStoredLiveHarness serves a handler built over store as the server builds it, so its live pages
// are kept in the store, sharing the notebook's pages and the agent's results with another handler.
func newStoredLiveHarness(t *testing.T, store restjobs.Manager, pages *recordingPages, results *fakeResults) *delegationHarness {
	t.Helper()
	folderClock := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	handler := newPrincipalTestHandler(t, store,
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true})
	handler.config.DashboardOperatorID = "admin"
	handler.config.MaxTaskBytes = 32 << 10
	handler.notebooks = newNotebookRegistry(func() time.Time { return folderClock })
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "plan", State: "ready", Kind: "notebook"}}})
	handler.pages = pages
	handler.results = results
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-User") == "alice" {
			handler.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: "alice", Role: "submitter"})
			return
		}
		handler.ServeAsDashboardOperator(w, r)
	}))
	t.Cleanup(server.Close)
	return &delegationHarness{liveHarness: &liveHarness{t: t, handler: handler, pages: pages, server: server}, results: results}
}

// stopLive ends a handler's live work as a stopped API process would, leaving its store open: its
// streams close and its delegations are no longer followed.
func stopLive(x *delegationHarness, streams ...*liveStream) {
	for _, stream := range streams {
		stream.cancel()
	}
	delegations := x.handler.live.delegations
	delegations.mu.Lock()
	clear(delegations.byID)
	delegations.mu.Unlock()
	x.server.Close()
}

// An API restart over a SQLite store keeps the page's session, its suggestions and the delegations:
// the session resumes with the same epoch, every stream from before resyncs, an undecided suggestion
// can still be kept, and a delegation still queued at the restart has its result applied after it.
func TestLivePageSurvivesAnAPIRestart(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "jobs.db")
	config := restjobs.Config{QueueCapacity: 16, MaxConcurrentJobs: 1, MaxRecords: 50, MaxEventsPerJob: 20, MaxTaskBytes: 32 << 10}
	pages := &recordingPages{fakePages: &fakePages{pages: map[string]string{"plan/pages/welcome.md": syncPage}}}
	results := &fakeResults{}

	store, err := restjobs.OpenSQLiteStore(path, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	before := newStoredLiveHarness(t, store, pages, results)
	admin := before.open("admin")
	stream := before.streamFor("admin", admin)

	// The first delegation finishes before the restart and leaves an undecided suggestion.
	first := before.delegate("d1", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Move the weekly sync to Tuesday."))
	claim, err := store.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	results.set(syncPage, "# Plan\n\nWeekly sync is on Tuesday.\n")
	if err := store.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	for frame := stream.next(); frame.event != livepage.EventDelegationDone; frame = stream.next() {
	}
	// A step after it, and a second delegation still queued when the API stops.
	before.mustStep("admin", admin, 0, "a1", `[[0,"Note\n"],34]`)
	second := before.delegate("d2", selectionBody(0, 4, 1, "Note", "Make the note a heading."))
	state := before.session().State()
	if state.Rev != 1 || state.Text != "Note\n"+syncPage {
		t.Fatalf("state before the restart %+v", state)
	}
	// The API stops while the job store stays (a graceful close would cancel the queued job).
	stopLive(before, stream)
	after := newStoredLiveHarness(t, store, pages, results)

	// The clients from before the restart are gone: their stream is refused, which tells the
	// dashboard to open the page again.
	old := after.stream("admin", fmt.Sprintf("client_id=%s&epoch=%s&from_seq=%d", admin.You.ClientID, admin.Epoch, state.Seq), "")
	wantLiveError(t, old.status, old.body, http.StatusNotFound, livepage.CodeNotFound)

	reopened := after.open("admin")
	if reopened.Epoch != admin.Epoch || reopened.Rev != 1 || reopened.Text != "Note\n"+syncPage || reopened.Seq <= state.Seq {
		t.Fatalf("reopened at epoch %s rev %d seq %d text %q", reopened.Epoch, reopened.Rev, reopened.Seq, reopened.Text)
	}
	if len(reopened.Suggestions) != 1 || reopened.Suggestions[0].DelegationID != first.ID || reopened.Suggestions[0].Status != livepage.SuggestionOpen || reopened.Suggestions[0].From != 31 {
		t.Fatalf("suggestions %+v", reopened.Suggestions)
	}
	if len(reopened.Delegations) != 1 || reopened.Delegations[0].ID != second.ID {
		t.Fatalf("delegations %+v", reopened.Delegations)
	}
	if got := after.get("admin", first.ID); got.Status != livepage.DelegationDone {
		t.Fatalf("finished delegation %+v", got)
	}
	// The epoch is the same, so a change typed against a revision from before the restart rebases on
	// the kept steps instead of being lost.
	status, data := after.step("admin", reopened, 0, "late", `[[0,"x"],39]`)
	var stale livepage.ErrorResponse
	decodeStrict(t, data, &stale)
	if status != http.StatusConflict || stale.Error.Code != livepage.CodeStaleRev || len(stale.Steps) != 1 || stale.Steps[0].StepID != "a1" {
		t.Fatalf("late step %d %s", status, data)
	}
	// A stream that resumes from a sequence number of the session before the restart resyncs: the
	// restored session numbers its events past every number it used before.
	resumed := after.stream("admin", fmt.Sprintf("client_id=%s&epoch=%s&from_seq=%d", reopened.You.ClientID, reopened.Epoch, state.Seq), "")
	frame, _ := resumed.nextAny()
	var resync livepage.ResyncEvent
	decodeStrict(t, frame.data, &resync)
	if frame.event != livepage.EventResync || resync.Epoch != admin.Epoch {
		t.Fatalf("resumed stream got %s %s", frame.event, frame.data)
	}

	// The suggestion made before the restart can still be kept.
	keep := livePath + "/suggestions/" + reopened.Suggestions[0].ID + "/keep"
	if status, _, data := after.send("admin", http.MethodPost, keep, "k1", fmt.Sprintf(`{"epoch":%q}`, reopened.Epoch)); status != http.StatusOK {
		t.Fatalf("keep %d %s", status, data)
	}
	if text := after.session().State().Text; text != "Note\n# Plan\n\nWeekly sync is on Tuesday.\n" {
		t.Fatalf("text after keep %q", text)
	}

	// The second delegation's job runs after the restart, and its result becomes a suggestion.
	claim, err = store.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	results.set(pages.disk(), strings.Replace(pages.disk(), "Note\n", "# Note\n", 1))
	if err := store.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	done := after.await(second.ID, livepage.DelegationDone)
	if done.Outcome == nil || len(done.Outcome.SuggestionIDs) != 1 {
		t.Fatalf("done %+v", done)
	}
	if suggestion := suggestionNamed(after.open("admin").Suggestions, done.Outcome.SuggestionIDs[0]); suggestion == nil || suggestion.Insert != "# " || suggestion.From != 0 {
		t.Fatalf("suggestion %+v", suggestion)
	}
}

func suggestionNamed(suggestions []livepage.Suggestion, id string) *livepage.Suggestion {
	for index := range suggestions {
		if suggestions[index].ID == id {
			return &suggestions[index]
		}
	}
	return nil
}

// A delegation whose job is gone after a restart ends as failed: its work was lost.
func TestLiveDelegationWithoutItsJobIsLostAfterARestart(t *testing.T) {
	manager := newTestManager(t, restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 10, MaxEventsPerJob: 10, MaxTaskBytes: 32 << 10})
	if err := manager.SaveLiveDelegation(restjobs.LiveDelegation{ID: "d-gone", Notebook: "plan", Page: "pages/welcome.md", JobID: "job-gone", Status: livepage.DelegationQueued,
		Delegation: []byte(`{"id":"d-gone","notebook":"plan","page":"welcome.md","status":"queued","activity":"Waiting to start.","agent":{"id":"agent","kind":"agent","name":"Agent"},"requested_by":{"id":"admin","kind":"person","name":"admin"},"target":{"kind":"page"},"instruction":"x","result":"suggestions","created_at":"2026-12-19T10:00:00Z","updated_at":"2026-12-19T10:00:00Z"}`)}); err != nil {
		t.Fatal(err)
	}
	x := newStoredLiveHarness(t, manager, &recordingPages{fakePages: &fakePages{pages: map[string]string{"plan/pages/welcome.md": syncPage}}}, &fakeResults{})
	lost := x.await("d-gone", livepage.DelegationFailed)
	if lost.Activity != activityLost {
		t.Fatalf("lost %+v", lost)
	}
	kept, err := manager.ListLiveDelegations()
	if err != nil || len(kept) != 1 || kept[0].Status != livepage.DelegationFailed {
		t.Fatalf("kept %+v %v", kept, err)
	}
}

// Text that was not saved when the server stopped is saved once the page is open again, without
// another change to it.
func TestLivePageSavesUnsavedTextAfterARestart(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "jobs.db"), restjobs.Config{QueueCapacity: 16, MaxConcurrentJobs: 1, MaxRecords: 50, MaxEventsPerJob: 20, MaxTaskBytes: 32 << 10})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	pages := &recordingPages{fakePages: &fakePages{pages: map[string]string{"plan/pages/welcome.md": "abc"}}}
	before := newStoredLiveHarness(t, store, pages, &fakeResults{})
	before.mustStep("admin", before.open("admin"), 0, "a1", `[3,[0,"d"]]`)
	stopLive(before)

	after := newStoredLiveHarness(t, store, pages, &fakeResults{})
	clock := &manualLiveClock{now: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
	after.handler.live.clock = clock
	stream := after.streamFor("admin", after.open("admin"))
	clock.Advance(liveCheckpointIdle - time.Second)
	if pages.saveCount() != 0 {
		t.Fatal("saved too early")
	}
	clock.Advance(time.Second)
	if pages.saveCount() != 1 || pages.disk() != "abcd" {
		t.Fatalf("saves %v, disk %q", pages.saves, pages.disk())
	}
	if saved := savedOf(t, stream.next()); !saved.Committed {
		t.Fatalf("saved event %+v", saved)
	}
	// A page with nothing left to save sets no save of its own.
	after.open("admin")
	clock.Advance(liveCheckpointIdle)
	if pages.saveCount() != 1 {
		t.Fatalf("saves %v", pages.saves)
	}
}
