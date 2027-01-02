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
	restserver "github.com/leehosanganson/factory/internal/server"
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

// A Worker that still reports a folder of kind notebook gets accepted, the folder is shown as an old format naming
// revision b4cd906, and it is never treated as a code project.
func TestOldFolderNotebookIsNeverACodeProject(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := folderOperatorHandler(t, &clock)
	syncBody := `{"worker_id":"w1","boot_id":"b1","projects":[{"name":"oldnotes","versioned":true,"state":"ready","reason":"","kind":"notebook","title":"Old notes"},{"name":"site","versioned":true,"state":"ready","reason":""}],"truncated":false,"results":[]}`
	req := httptest.NewRequest(http.MethodPost, folderSyncPath, strings.NewReader(syncBody))
	req.Header.Set("Content-Type", "application/json")
	syncRes := httptest.NewRecorder()
	handler.remoteFolderSync(syncRes, req)
	if syncRes.Code != http.StatusOK {
		t.Fatalf("folder sync = %d %s", syncRes.Code, syncRes.Body.String())
	}

	listRes := operatorRequest(handler, http.MethodGet, "/v1/folder/projects", "")
	if listRes.Code != http.StatusOK {
		t.Fatalf("folder list = %d %s", listRes.Code, listRes.Body.String())
	}
	var status struct {
		Projects []FolderProject `json:"projects"`
	}
	if err := json.Unmarshal(listRes.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	var oldFolder *FolderProject
	for i := range status.Projects {
		if status.Projects[i].Name == "oldnotes" {
			oldFolder = &status.Projects[i]
		}
	}
	if oldFolder == nil || oldFolder.State != string(projectsfolder.StateUnsupported) || !strings.Contains(oldFolder.Reason, "old folder format") || !strings.Contains(oldFolder.Reason, "b4cd906") {
		t.Fatalf("old folder status = %+v", oldFolder)
	}

	// Never treated as a code project anywhere in folder registry, project lists, threads, or folder actions.
	if got := handler.folders.workerFolders("w1", "b1").Names; slices.Contains(got, "oldnotes") || !slices.Contains(got, "site") {
		t.Errorf("workerFolders = %v", got)
	}
	if got := handler.folders.readyNames(); slices.Contains(got, "oldnotes") || !slices.Contains(got, "site") {
		t.Errorf("readyNames = %v", got)
	}
	if got := handler.folders.reportedNames(); slices.Contains(got, "oldnotes") || !slices.Contains(got, "site") {
		t.Errorf("reportedNames = %v", got)
	}
	if handler.folders.readyProject("oldnotes") || handler.folders.hasProject("oldnotes") {
		t.Error("oldnotes reported as ready/existing code project")
	}
	all, folderNames, _, err := handler.ProjectNames(restserver.Principal{ID: "admin", Role: "operator"})
	if err != nil || slices.Contains(all, "oldnotes") || slices.Contains(folderNames, "oldnotes") {
		t.Errorf("ProjectNames = %v %v %v", all, folderNames, err)
	}
	for _, p := range func() []knownProject { projects, _ := handler.knownProjects(); return projects }() {
		if p.alias == "oldnotes" {
			t.Errorf("knownProjects included oldnotes: %+v", p)
		}
	}
	if threadRes := postHandOff(handler, `{"repository":"oldnotes","task":"Do work"}`, "old-notes-thread"); threadRes.Code < 400 {
		t.Errorf("thread admitted on oldnotes: %d %s", threadRes.Code, threadRes.Body.String())
	}
	for _, action := range []string{"setup", "apply", "undo"} {
		body := `{}`
		if action != "setup" {
			body = `{"job_id":"job-1"}`
		}
		if res := operatorRequest(handler, http.MethodPost, "/v1/folder/projects/oldnotes/"+action, body); res.Code < 400 {
			t.Errorf("folder action %s accepted on oldnotes: %d %s", action, res.Code, res.Body.String())
		}
	}
	if len(handler.folders.actions) != 0 {
		t.Errorf("actions queued for oldnotes: %+v", handler.folders.actions)
	}
}

func TestFolderListSaysWhenNotesCannotBeRead(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := folderOperatorHandler(t, &clock)
	req := httptest.NewRequest(http.MethodPost, folderSyncPath, strings.NewReader(`{"worker_id":"w1","boot_id":"b1","projects":[{"name":"oldnotes","versioned":true,"state":"ready","reason":"","kind":"notebook","title":"Old notes"}],"truncated":false,"results":[]}`))
	req.Header.Set("Content-Type", "application/json")
	handler.remoteFolderSync(httptest.NewRecorder(), req)
	handler.notes = missingHomes{failed: func() {}}
	res := operatorRequest(handler, http.MethodGet, "/v1/folder/projects", "")
	if body := res.Body.String(); res.Code != http.StatusOK || !strings.Contains(body, notesUnreadable) || strings.Contains(body, "b4cd906") {
		t.Fatalf("folder list while notes cannot be read = %d %s", res.Code, body)
	}
}
