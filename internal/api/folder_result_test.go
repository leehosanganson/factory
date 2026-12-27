package restapi

import (
	"testing"
	"time"
)

func TestFolderResultFollowsPublishApplyAndUndo(t *testing.T) {
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	registry := newFolderRegistry(func() time.Time { return clock })
	const jobID = "0a1b2c3d-0000-4000-8000-000000000009"
	registry.sync(folderSyncRequest{WorkerID: "w1", BootID: "b1", Published: []folderPublishedDTO{{JobID: jobID, Project: "site"}}})

	result, ok := registry.resultFor(jobID)
	if !ok || result.Project != "site" || result.Branch != "factory/0a1b2c3d" || result.Applied || result.Undone {
		t.Fatalf("published result = %+v, %v", result, ok)
	}
	if _, ok := registry.resultFor("ffffffff-0000-4000-8000-000000000009"); ok {
		t.Fatal("a job without a published result has one")
	}

	apply, _ := registry.queue("apply", "site", "0a1b2c3d")
	first := registry.sync(folderSyncRequest{WorkerID: "w1", BootID: "b1", BranchChecks: true})
	registry.sync(folderSyncRequest{WorkerID: "w1", BootID: "b1", Results: []folderResultDTO{{ID: apply.ID, OK: true}}})
	if len(first.Actions) != 1 {
		t.Fatalf("apply not delivered: %+v", first.Actions)
	}
	if result, _ := registry.resultFor(jobID); !result.Applied || result.Undone {
		t.Fatalf("after apply = %+v", result)
	}

	undo, _ := registry.queue("undo", "site", "0a1b2c3d")
	registry.sync(folderSyncRequest{WorkerID: "w1", BootID: "b1", BranchChecks: true})
	registry.sync(folderSyncRequest{WorkerID: "w1", BootID: "b1", Results: []folderResultDTO{{ID: undo.ID, OK: true}}})
	if result, _ := registry.resultFor(jobID); result.Applied || !result.Undone {
		t.Fatalf("after undo = %+v", result)
	}
}

func TestProjectsDisplayNeverCarriesAFullPath(t *testing.T) {
	for _, value := range []string{"~", "~/.factory/projects", "projects", "my-projects"} {
		if validProjectsDisplay(value) != value {
			t.Errorf("shortened display %q refused", value)
		}
	}
	for _, value := range []string{"", "/home/ansonlee/.factory/projects", "/srv/projects", "~/../etc", "C:\\Users\\me\\projects", "projects/nested", "a\nb"} {
		if got := validProjectsDisplay(value); got != "" {
			t.Errorf("display %q accepted as %q", value, got)
		}
	}
}

func TestFolderResultsAreCapped(t *testing.T) {
	registry := newFolderRegistry(time.Now)
	for i := 0; i < maxFolderResults+5; i++ {
		short := []byte("00000000")
		short[0] = "0123456789abcdef"[i%16]
		short[1] = "0123456789abcdef"[(i/16)%16]
		short[2] = "0123456789abcdef"[(i/256)%16]
		registry.mu.Lock()
		registry.recordResultLocked(string(short), FolderResult{Project: "site", Branch: "factory/" + string(short)})
		registry.mu.Unlock()
	}
	if len(registry.results) != maxFolderResults {
		t.Fatalf("kept %d results, want %d", len(registry.results), maxFolderResults)
	}
}
