package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// notesAndEmptyWorker is a server with one Worker that has the notebook "plan" and one whose folder is empty.
func notesAndEmptyWorker(t *testing.T, clock *time.Time) (h *Handler, report func(worker string)) {
	t.Helper()
	h = notebookTestHandler(t, clock)
	h.folders = newFolderRegistry(func() time.Time { return *clock })
	report = func(worker string) {
		var projects []FolderProject
		if worker == "has-notes" {
			projects = []FolderProject{
				{Name: "plan", Title: "Plan", State: "ready", Kind: projectsfolder.NotebookKind},
				{Name: "site", State: "ready", Versioned: true},
			}
		}
		h.folders.sync(folderSyncRequest{WorkerID: worker, BootID: "boot", BranchChecks: true, Projects: projects})
		h.syncNotebooks(notebookSyncRequest{WorkerID: worker, BootID: "boot"})
	}
	return h, report
}

func TestAWorkerWithoutNotesNeverHidesAnothersNotes(t *testing.T) {
	clock := time.Date(2026, 12, 31, 7, 44, 0, 0, time.UTC)
	h, report := notesAndEmptyWorker(t, &clock)
	for _, worker := range []string{"has-notes", "empty", "has-notes", "a-empty", "empty"} {
		report(worker)
		if names := h.folders.readyNames(); !slices.Equal(names, []string{"plan", "site"}) {
			t.Fatalf("after the report of %q the ready projects are %v, want plan and site", worker, names)
		}
	}
	// The Worker with the notes goes offline. The other one stays.
	clock = clock.Add(folderReportTTL + time.Second)
	report("empty")
	if names := h.folders.readyNames(); len(names) != 0 {
		t.Fatalf("projects of an offline Worker are still ready: %v", names)
	}
	response := operatorRequest(h, http.MethodGet, "/v1/folder/notebooks/plan/pages", "")
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "notebook_unavailable") {
		t.Fatalf("pages of an offline Worker: status=%d body=%s", response.Code, response.Body)
	}
}

func TestANoteCallGoesToTheWorkerThatHasTheNote(t *testing.T) {
	clock := time.Date(2026, 12, 31, 7, 44, 0, 0, time.UTC)
	for _, path := range []string{"/v1/folder/notebooks/plan/pages", "/v1/folder/notebooks/search?q=tea"} {
		h, report := notesAndEmptyWorker(t, &clock)
		report("has-notes")
		report("empty")
		answered := make(chan *httptest.ResponseRecorder, 1)
		go func() { answered <- operatorRequest(h, http.MethodGet, path, "") }()
		var call notebookOpDeliver
		for deadline := time.Now().Add(10 * time.Second); call.ID == "" && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if got := h.syncNotebooks(notebookSyncRequest{WorkerID: "empty", BootID: "boot"}); len(got.Ops) > 0 {
				t.Fatalf("%s: the Worker without the note got the call %+v", path, got.Ops[0])
			}
			if got := h.syncNotebooks(notebookSyncRequest{WorkerID: "has-notes", BootID: "boot"}); len(got.Ops) > 0 {
				call = got.Ops[0]
			}
		}
		h.syncNotebooks(notebookSyncRequest{WorkerID: "has-notes", BootID: "boot", Results: []notebookResultDTO{{ID: call.ID, OK: true, Data: json.RawMessage(`{"pages":[],"truncated":false}`)}}})
		if response := <-answered; response.Code != http.StatusOK {
			t.Fatalf("%s: status=%d body=%s", path, response.Code, response.Body)
		}
	}
}

func TestANewNotebookIsReadFromTheWorkerThatMadeIt(t *testing.T) {
	clock := time.Date(2026, 12, 31, 7, 44, 0, 0, time.UTC)
	h, _ := notesAndEmptyWorker(t, &clock)
	sync := func(worker string, results ...notebookResultDTO) []notebookOpDeliver {
		return h.syncNotebooks(notebookSyncRequest{WorkerID: worker, BootID: "boot", Results: results}).Ops
	}
	folders := func(worker string) folderSyncResponse {
		return h.folders.sync(folderSyncRequest{WorkerID: worker, BootID: "boot"})
	}
	folders("one")
	folders("two")
	sync("two")
	if _, err := h.notebooks.enqueue("create", "", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	made := json.RawMessage(`{"name":"tea","title":"Tea"}`)
	sync("two", notebookResultDTO{ID: sync("two")[0].ID, OK: true, Data: made})
	h.noteNotebookCreated(made)
	for kind, name := range map[string]string{"list_pages": "tea", "search_pages": ""} {
		if _, err := h.notebooks.enqueue(kind, name, json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
		if got := sync("one"); len(got) != 0 {
			t.Fatalf("the other Worker got the call: %+v", got)
		}
		if got := sync("two"); len(got) != 1 {
			t.Fatalf("the Worker that made the notebook got %d calls of %s, want 1", len(got), kind)
		}
	}
	// Both Workers look at their folder again, each once.
	for _, want := range []bool{true, false} {
		for _, worker := range []string{"one", "two"} {
			if got := folders(worker).Refresh; got != want {
				t.Fatalf("refresh for %q = %v, want %v", worker, got, want)
			}
		}
	}
}

func TestOneOfTwoFoldersWithTheSameNameIsUsed(t *testing.T) {
	clock := time.Date(2026, 12, 31, 7, 44, 0, 0, time.UTC)
	registry := newFolderRegistry(func() time.Time { return clock })
	report := func(worker, state, title string) {
		registry.sync(folderSyncRequest{WorkerID: worker, BootID: "boot", Projects: []FolderProject{{Name: "plan", State: state, Title: title}}})
	}
	for range 2 {
		report("one", "setup", "One")
		report("two", "ready", "Two")
		report("three", "ready", "Three")
	}
	if worker, _ := registry.holder("plan"); worker != "three" || len(registry.projects) != 1 || registry.projects[0].Title != "Three" {
		t.Fatalf("holder = %q, projects = %+v; want the ready folder of the first Worker by ID", worker, registry.projects)
	}
}

func TestAFolderActionWaitsForTheWorkerThatHasTheProject(t *testing.T) {
	clock := time.Date(2026, 12, 31, 7, 44, 0, 0, time.UTC)
	h, report := notesAndEmptyWorker(t, &clock)
	report("has-notes")
	report("empty")
	action, _ := h.folders.queue("undo", "site", "0a1b2c3d")
	if got := h.folders.sync(folderSyncRequest{WorkerID: "empty", BootID: "boot", BranchChecks: true}).Actions; len(got) != 0 {
		t.Fatalf("the Worker without the project got the action: %+v", got)
	}
	got := h.folders.sync(folderSyncRequest{WorkerID: "has-notes", BootID: "boot", BranchChecks: true, Projects: []FolderProject{{Name: "site", State: "ready"}}}).Actions
	if len(got) != 1 || got[0].ID != action.ID {
		t.Fatalf("actions = %+v, want the undo", got)
	}
}

func TestANotebookWithItsOwnAccessIsMadeWhereTheNotesAre(t *testing.T) {
	clock := time.Date(2026, 12, 31, 7, 44, 0, 0, time.UTC)
	h, report := notesAndEmptyWorker(t, &clock)
	report("has-notes")
	report("empty")
	if _, err := h.notebooks.enqueue(notebookCreateNamedKind, "tea-1a2b", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	for worker, want := range map[string]int{"empty": 0, "has-notes": 1} {
		if got := h.syncNotebooks(notebookSyncRequest{WorkerID: worker, BootID: "boot"}).Ops; len(got) != want {
			t.Fatalf("%q got %d calls, want %d", worker, len(got), want)
		}
	}
}

func TestAChangeIsAppliedOnTheWorkerThatMadeIt(t *testing.T) {
	clock := time.Date(2026, 12, 31, 7, 44, 0, 0, time.UTC)
	registry := newFolderRegistry(func() time.Time { return clock })
	sync := func(worker string, published ...folderPublishedDTO) []folderActionDeliver {
		return registry.sync(folderSyncRequest{WorkerID: worker, BootID: "boot", BranchChecks: true, Published: published, Projects: []FolderProject{{Name: "site", State: "ready"}}}).Actions
	}
	sync("a")
	sync("b", folderPublishedDTO{JobID: "0a1b2c3d4e5f", Project: "site"})
	registry.queue("apply", "site", "0a1b2c3d")
	if got := sync("a"); len(got) != 0 {
		t.Fatalf("the other Worker with a project of this name got the change: %+v", got)
	}
	if got := sync("b"); len(got) != 1 {
		t.Fatalf("the Worker that made the change got %d actions, want 1", len(got))
	}
}

func TestAChangeFindsItsWorkerAfterARestart(t *testing.T) {
	clock := time.Date(2026, 12, 31, 7, 44, 0, 0, time.UTC)
	registry := newFolderRegistry(func() time.Time { return clock })
	sync := func(worker string) []folderActionDeliver {
		return registry.sync(folderSyncRequest{WorkerID: worker, BootID: "boot", BranchChecks: true, Projects: []FolderProject{{Name: "site", State: "ready"}}}).Actions
	}
	sync("a")
	sync("b")
	action, _ := registry.queue("apply", "site", "0a1b2c3d")
	action.worker = "b"
	if got := sync("a"); len(got) != 0 {
		t.Fatalf("the other Worker with a project of this name got the change: %+v", got)
	}
	if got := sync("b"); len(got) != 1 {
		t.Fatalf("the Worker that made the change got %d actions, want 1", len(got))
	}
}

func TestAReplacedWorkerIsUsedAtOnce(t *testing.T) {
	clock := time.Date(2026, 12, 31, 7, 44, 0, 0, time.UTC)
	registry := newFolderRegistry(func() time.Time { return clock })
	report := func(worker string) {
		registry.sync(folderSyncRequest{WorkerID: worker, BootID: "boot", Projects: []FolderProject{{Name: "plan", State: "ready", Kind: projectsfolder.NotebookKind}}})
	}
	report("a-old")
	clock = clock.Add(folderRecent + time.Second)
	report("b-new")
	for _, name := range []string{"plan", ""} {
		if registry.mayTake("a-old", name) || !registry.mayTake("b-new", name) {
			t.Fatalf("a call for %q still waits for the Worker that left", name)
		}
	}
}

func TestANewServerWaitsForTheFirstReports(t *testing.T) {
	clock := time.Date(2026, 12, 31, 7, 44, 0, 0, time.UTC)
	h, report := notesAndEmptyWorker(t, &clock)
	h.folders.settling = clock.Add(folderSettle)
	report("empty")
	if h.folders.mayTake("empty", "plan") || h.folders.mayTake("empty", "") {
		t.Fatal("a Worker without notes may answer before the others have reported")
	}
	report("has-notes")
	if h.folders.mayTake("empty", "plan") || !h.folders.mayTake("has-notes", "plan") {
		t.Fatal("the call does not go to the Worker with the note")
	}
	clock = clock.Add(folderSettle)
	if !h.folders.mayTake("empty", "gone") {
		t.Fatal("nobody may say that an unknown notebook is not there")
	}
}
