package restapi

import (
	"testing"
	"time"
)

func TestOneOfTwoFoldersWithTheSameNameIsUsed(t *testing.T) {
	clock := time.Date(2026, 12, 31, 7, 44, 0, 0, time.UTC)
	registry := newFolderRegistry(func() time.Time { return clock })
	report := func(worker, state, title string) {
		registry.sync(folderSyncRequest{WorkerID: worker, BootID: "boot", Projects: []FolderProject{{Name: "site", State: state, Title: title}}})
	}
	for range 2 {
		report("one", "setup", "One")
		report("two", "ready", "Two")
		report("three", "ready", "Three")
	}
	registry.mu.Lock()
	worker, _ := registry.holderLocked("site")
	registry.mu.Unlock()
	if worker != "three" || len(registry.projects) != 1 || registry.projects[0].Title != "Three" {
		t.Fatalf("holder = %q, projects = %+v; want one ready folder, from one Worker", worker, registry.projects)
	}
}

func TestAFolderActionWaitsForTheWorkerThatHasTheProject(t *testing.T) {
	clock := time.Date(2026, 12, 31, 7, 44, 0, 0, time.UTC)
	registry := newFolderRegistry(func() time.Time { return clock })
	registry.sync(folderSyncRequest{WorkerID: "has-site", BootID: "boot", BranchChecks: true, Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}})
	registry.sync(folderSyncRequest{WorkerID: "empty", BootID: "boot", BranchChecks: true})
	action, _ := registry.queue("undo", "site", "0a1b2c3d")
	if got := registry.sync(folderSyncRequest{WorkerID: "empty", BootID: "boot", BranchChecks: true}).Actions; len(got) != 0 {
		t.Fatalf("the Worker without the project got the action: %+v", got)
	}
	got := registry.sync(folderSyncRequest{WorkerID: "has-site", BootID: "boot", BranchChecks: true, Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}}).Actions
	if len(got) != 1 || got[0].ID != action.ID {
		t.Fatalf("actions = %+v, want the undo", got)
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
