package restapi

import (
	"slices"
	"testing"
	"time"
)

func TestFolderRegistryDeliversOneActionAndRecordsItsResult(t *testing.T) {
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	registry := newFolderRegistry(func() time.Time { return clock })
	registry.sync(folderSyncRequest{WorkerID: "w1", BootID: "b1", Projects: []FolderProject{{Name: "site", State: "ready"}}})

	action, ok := registry.queue("setup", "site", "")
	if !ok {
		t.Fatal("first action was refused")
	}
	if _, ok := registry.queue("undo", "site", "ab12cd34"); ok {
		t.Fatal("a second action was queued while the first was waiting")
	}

	response := registry.sync(folderSyncRequest{WorkerID: "w1", BootID: "b1"})
	if len(response.Actions) != 1 || response.Actions[0].ID != action.ID || response.Actions[0].Kind != "setup" {
		t.Fatalf("worker was not handed the action: %+v", response.Actions)
	}
	if again := registry.sync(folderSyncRequest{WorkerID: "w1", BootID: "b1"}); len(again.Actions) != 0 {
		t.Fatal("a running action was handed out again")
	}

	registry.sync(folderSyncRequest{WorkerID: "w1", BootID: "b1", Results: []folderResultDTO{{ID: action.ID, OK: true, Message: "Version control is set up for site."}}})
	done, _ := registry.action(action.ID)
	if done.Status != "done" {
		t.Fatalf("action status = %q, want done", done.Status)
	}
}

func TestFolderRegistryFailsAnActionTheWorkerNeverFinishes(t *testing.T) {
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	registry := newFolderRegistry(func() time.Time { return clock })
	registry.sync(folderSyncRequest{WorkerID: "w1", BootID: "b1"})
	action, _ := registry.queue("new", "fresh", "")
	registry.sync(folderSyncRequest{WorkerID: "w1", BootID: "b1"})

	clock = clock.Add(folderActionTimeout + time.Second)
	got, _ := registry.action(action.ID)
	if got.Status != "failed" {
		t.Fatalf("stalled action status = %q, want failed", got.Status)
	}
}

func TestANewNotebookStaysListedUntilTheWorkerSeesIt(t *testing.T) {
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	registry := newFolderRegistry(func() time.Time { return clock })
	handler := &Handler{folders: registry}
	listed := func() bool {
		return slices.ContainsFunc(registry.projects, func(project FolderProject) bool { return project.Name == "garden" })
	}
	old := folderSyncRequest{WorkerID: "w1", BootID: "b1", Projects: []FolderProject{{Name: "site", State: "ready"}}}
	registry.sync(old)
	handler.noteNotebookCreated([]byte(`{"name":"garden","title":"Garden"}`))

	// The Worker sends the list it read before the notebook was made.
	if response := registry.sync(old); !response.Refresh || !listed() {
		t.Fatalf("refresh = %v, listed = %v after an older report; want both", response.Refresh, listed())
	}
	if names := registry.workerFolders("w1", "b1").Names; slices.Contains(names, "garden") {
		t.Fatalf("a Worker is offered work in a folder it did not report: %v", names)
	}
	registry.sync(folderSyncRequest{WorkerID: "w1", BootID: "b1", Projects: []FolderProject{{Name: "garden", State: "ready", Title: "Garden"}}})
	if len(registry.projects) != 1 {
		t.Fatalf("projects = %+v, want the Worker's own entry only", registry.projects)
	}
	// From here on the Worker's report is the truth, so a notebook deleted from the folder leaves.
	if registry.sync(old); listed() {
		t.Fatal("a notebook the Worker no longer reports is still listed")
	}

	handler.noteNotebookCreated([]byte(`{"name":"garden","title":"Garden"}`))
	clock = clock.Add(folderReportTTL + time.Second)
	if registry.sync(old); listed() {
		t.Fatal("a notebook no report ever named is still listed")
	}
}

func TestFolderReportGoesStaleAndHidesReadyProjects(t *testing.T) {
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	registry := newFolderRegistry(func() time.Time { return clock })
	registry.sync(folderSyncRequest{WorkerID: "w1", BootID: "b1", Projects: []FolderProject{{Name: "site", State: "ready"}}})
	if names := registry.readyNames(); len(names) != 1 || names[0] != "site" {
		t.Fatalf("ready names = %v, want [site]", names)
	}
	clock = clock.Add(folderReportTTL + time.Second)
	if names := registry.readyNames(); len(names) != 0 {
		t.Fatalf("stale report still offers projects: %v", names)
	}
}

func TestFolderRoutesMatchOnlyTheirPaths(t *testing.T) {
	if !routeAllowed(dashboardAdmin, "/v1/folder/projects/site/apply", "POST") || needsSignIn("/v1/folders") {
		t.Fatal("folder route matching is wrong")
	}
	if routeAllowed(dashboardAdmin, "/v1/folder/projects", "POST") {
		t.Fatal("listing accepted a POST")
	}
	if !routeAllowed(dashboardAdmin, "/v1/folder/projects/new", "POST") {
		t.Fatal("new project route refused a POST")
	}
}
