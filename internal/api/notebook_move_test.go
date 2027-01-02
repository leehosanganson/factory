package restapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const movePath = "/v1/folder/notebooks/plan/move-check"

func moveReport(worker, boot string) folderSyncRequest {
	return folderSyncRequest{WorkerID: worker, BootID: boot, ownFoldersOnly: true, Projects: []FolderProject{{Name: "plan", State: "ready", Kind: projectsfolder.NotebookKind}}}
}

func TestMoveCheckHiddenAndDuplicate(t *testing.T) {
	clock := time.Now()
	h := notebookTestHandler(t, &clock)
	h.folders.sync(moveReport("worker-one", "boot-one"))
	notebookWorkerSync(h)
	for _, path := range []string{movePath, strings.Replace(movePath, "plan", "missing", 1), strings.Replace(movePath, "move-check", "move_read", 1)} {
		w := httptest.NewRecorder()
		h.ServeAsDashboardSubmitter(w, httptest.NewRequest("GET", path, nil), restserver.Principal{ID: "alice", Role: "submitter"})
		if w.Code != 404 || !strings.Contains(w.Body.String(), "not_found") {
			t.Fatalf("%s %d %s", path, w.Code, w.Body)
		}
	}
	h.folders.sync(moveReport("worker-two", "boot-two"))
	if len(h.folders.workerFolders("worker-two", "boot-two").Names) != 0 {
		t.Fatal("second Worker got the folder")
	}
	w := operatorRequest(h, "GET", movePath, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "More than one compute") || len(h.notebooks.ops) > 0 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

type moveJobs struct{ restjobs.Manager }

func (moveJobs) UnfinishedJobs(context.Context) ([]restjobs.Snapshot, error) {
	return []restjobs.Snapshot{
		{Status: restjobs.StatusQueued, Request: restjobs.Request{Repository: "plan", Combine: &restjobs.Combine{}}},
		{Status: restjobs.StatusRunning, Request: restjobs.Request{Repository: "plan"}},
	}, nil
}

func (moveJobs) ListJobs(context.Context, uint64, uint64, int) (restjobs.JobPage, error) {
	return restjobs.JobPage{Jobs: []restjobs.JobSummary{{ID: "12345678-abcd", Status: restjobs.StatusSucceeded}, {ID: "87654321-abcd", Status: restjobs.StatusSucceeded}}}, nil
}
func (moveJobs) Get(id string) (restjobs.Snapshot, error) {
	repo := "other"
	if id == "12345678-abcd" {
		repo = "plan"
	}
	return restjobs.Snapshot{ID: id, Request: restjobs.Request{Repository: repo}}, nil
}

func TestMoveCheckReviewLinks(t *testing.T) {
	links := moveReviewLinks(t.Context(), moveJobs{}, "plan", []string{"12345678", "87654321", "expired"})
	if len(links) != 1 || links[0] != "#notebook/plan/result/12345678-abcd" {
		t.Fatal(links)
	}
}

func TestMoveCheckWorkAndTimeout(t *testing.T) {
	clock := time.Now()
	h := notebookTestHandler(t, &clock)
	h.manager = moveJobs{h.manager}
	h.folders.sync(moveReport("worker-one", "boot-one"))
	notebookWorkerSync(h)
	req := httptest.NewRequest("GET", movePath, nil)
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); h.ServeAsDashboardOperator(w, req.WithContext(ctx)) }()
	awaitNotebookCall(t, h)
	cancel()
	<-done
	for _, want := range []string{`"complete":false`, "An agent is working", projectsfolder.MoveUnfinished, "stopped before"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatal(w.Body)
		}
	}
	if len(h.notebooks.ops) != 0 {
		t.Fatal("a canceled call is still waiting")
	}
}

func TestMoveCheckFolder(t *testing.T) {
	clock := time.Now()
	h := notebookTestHandler(t, &clock)
	h.folders.sync(moveReport("worker-one", "boot-one"))
	notebookWorkerSync(h)
	root := t.TempDir()
	f, err := projectsfolder.Open(root, projectsfolder.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.NewNotebookNamed(t.Context(), "plan", "Plan", "blank"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "plan/sources"), 0755); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{"pages/welcome.md": "outside", "pages/a.png": "\x89PNG\r\n\x1a\n" + strings.Repeat("x", 512<<10), "sources/file.txt": "sample"} {
		if err := os.WriteFile(filepath.Join(root, "plan", path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest("GET", movePath, nil)
		req.Header.Set("Authorization", "Bearer "+namedPrincipalToken("admin"))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		answered <- w
	}()
	var reader projectsfolder.MoveReader
	reads := 0
	for {
		call := awaitNotebookCall(t, h)
		var q projectsfolder.MoveRequest
		if err := json.Unmarshal(call.Args, &q); err != nil {
			t.Fatal(err)
		}
		var reply any
		switch call.Kind {
		case "move_list":
			reply, err = reader.List(t.Context(), f, call.Notebook, q)
		case "move_read":
			if reads == 0 {
				if busy := operatorRequest(h, "GET", movePath, ""); !strings.Contains(busy.Body.String(), notebookBusyMessage) {
					t.Fatal(busy.Body)
				}
			}
			reads++
			reply, err = reader.Read(t.Context(), f, call.Notebook, q)
		default:
			t.Fatal(call.Kind)
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(reply)
		if err != nil {
			t.Fatal(err)
		}
		notebookWorkerSync(h, notebookResultDTO{ID: call.ID, OK: true, Data: data})
		if q.Verify {
			break
		}
	}
	w := <-answered
	t.Log(w.Body.String())
	var got moveCheck
	if json.Unmarshal(w.Body.Bytes(), &got) != nil || w.Code != 200 || !got.Complete || got.Notes != 1 || got.Versions != 2 || got.Pictures != 1 || got.Uploads != 1 || got.Bytes != 44+7+8+(512<<10)+6 || len(got.SHA256) != 64 || reads != 2 {
		t.Fatalf("%d %s (%d reads)", w.Code, w.Body, reads)
	}
}

func TestMoveCheckReasons(t *testing.T) {
	for _, tc := range []struct{ code, reason string }{
		{"timeout", "Reading these notes took too long."}, {"page_too_large", "This notebook is too large to move."}, {"notebook_too_large", "This notebook is too large to move."},
		{"", projectsfolder.ErrUnsafeGitConfig.Error()}, {"", projectsfolder.ErrSecretsTracked.Error()}, {"", "Factory cannot move notes from a SHA-256 repository."}, {"", "This notebook is too large to move."},
	} {
		t.Run(tc.code+tc.reason, func(t *testing.T) {
			clock := time.Now()
			h := notebookTestHandler(t, &clock)
			h.folders.sync(moveReport("worker-one", "boot-one"))
			notebookWorkerSync(h)
			answered := make(chan *httptest.ResponseRecorder, 1)
			go func() { answered <- operatorRequest(h, "GET", movePath, "") }()
			call := awaitNotebookCall(t, h)
			result := notebookResultDTO{ID: call.ID, Code: tc.code}
			if tc.code == "" {
				result.OK = true
				result.Data, _ = json.Marshal(projectsfolder.MoveList{Blockers: []string{tc.reason}})
			}
			notebookWorkerSync(h, result)
			w := <-answered
			var got moveCheck
			if json.Unmarshal(w.Body.Bytes(), &got) != nil || w.Code != 200 || got.Complete || len(got.Blockers) != 3 || got.Blockers[2] != tc.reason {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		})
	}
}

func TestMoveCheckPending(t *testing.T) {
	clock := time.Now()
	h := notebookTestHandler(t, &clock)
	h.folders.sync(moveReport("worker-one", "boot-one"))
	notebookWorkerSync(h)
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- operatorRequest(h, "GET", movePath, "") }()
	head := strings.Repeat("a", 40)
	for i, list := range []projectsfolder.MoveList{
		{Head: head, Pending: true}, {Head: head, Items: []projectsfolder.MoveItem{}},
		{Head: head, Pending: true}, {Head: head, Verified: true},
	} {
		call := awaitNotebookCall(t, h)
		var q projectsfolder.MoveRequest
		if call.Kind != "move_list" || json.Unmarshal(call.Args, &q) != nil || i > 0 && q.Head != head || q.Verify != (i >= 2) {
			t.Fatal(call.Kind, q)
		}
		raw, _ := json.Marshal(list)
		notebookWorkerSync(h, notebookResultDTO{ID: call.ID, OK: true, Data: raw})
	}
	w := <-answered
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"complete":true`) {
		t.Fatal(w.Body)
	}
}

func TestMoveReportLimits(t *testing.T) {
	var omitted int
	var names []string
	for range 110 {
		names = moveNames(names, &omitted, []string{strings.Repeat("x", 1101), "short"})
	}
	if len(names) != 100 || names[0] != "short" || omitted != 120 {
		t.Fatalf("%d returned, %d omitted", len(names), omitted)
	}
}

func TestMoveCheckInline(t *testing.T) {
	for _, data := range []string{"ab", "abd"} {
		clock := time.Now()
		h := notebookTestHandler(t, &clock)
		h.folders.sync(moveReport("worker-one", "boot-one"))
		notebookWorkerSync(h)
		answered := make(chan *httptest.ResponseRecorder, 1)
		go func() { answered <- operatorRequest(h, "GET", movePath, "") }()
		call := awaitNotebookCall(t, h)
		raw, _ := json.Marshal(projectsfolder.MoveList{Head: strings.Repeat("a", 40), Items: []projectsfolder.MoveItem{{Path: "pages/a.md", Size: 3, SHA256: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", Data: []byte(data)}}})
		notebookWorkerSync(h, notebookResultDTO{ID: call.ID, OK: true, Data: raw})
		w := <-answered
		if w.Code != 200 || !strings.Contains(w.Body.String(), moveChanged) || !strings.Contains(w.Body.String(), `"complete":false`) {
			t.Fatal(w.Body)
		}
	}
}

func TestMoveCheckWorker(t *testing.T) {
	for _, scenario := range []string{"complete", "old", "away", "restart", "duplicate", "checksum"} {
		t.Run(scenario, func(t *testing.T) {
			clock := time.Now()
			h := notebookTestHandler(t, &clock)
			h.folders.sync(moveReport("worker-one", "boot-one"))
			notebookWorkerSync(h)
			answered := make(chan *httptest.ResponseRecorder, 1)
			go func() { answered <- operatorRequest(h, "GET", movePath, "") }()
			call := awaitNotebookCall(t, h)
			if call.Kind != "move_list" {
				t.Fatal(call)
			}
			want := "\"complete\":false"
			if scenario == "old" {
				notebookWorkerSync(h, notebookResultDTO{ID: call.ID, Code: "invalid", Message: notebookKindUnknownMessage})
				want = "Update Factory"
			} else {
				head := strings.Repeat("a", 40)
				hash := "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
				list := json.RawMessage(`{"head":"` + head + `","items":[{"path":"pages/a.md","size":3,"sha256":"` + hash + `"}],"more":false}`)
				notebookWorkerSync(h, notebookResultDTO{ID: call.ID, OK: true, Data: list})
				call = awaitNotebookCall(t, h)
				if call.Kind != "move_read" || len(h.notebooks.ops) != 1 {
					t.Fatal(call)
				}
				switch scenario {
				case "away":
					h.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one"})
					want = "not connected"
				case "restart":
					h.folders.sync(moveReport("worker-one", "new"))
				case "duplicate":
					h.folders.sync(moveReport("worker-two", "boot-two"))
					want = "More than one compute"
				case "checksum":
					hash = strings.Repeat("a", 64)
				}
				notebookWorkerSync(h, notebookResultDTO{ID: call.ID, OK: true, Data: json.RawMessage(`{"data":"YWJj","sha256":"` + hash + `"}`)})
				if scenario == "complete" {
					want = `"complete":true`
					call = awaitNotebookCall(t, h)
					if call.Kind != "move_list" {
						t.Fatal(call)
					}
					notebookWorkerSync(h, notebookResultDTO{ID: call.ID, OK: true, Data: json.RawMessage(`{"head":"` + head + `","verified":true}`)})
				}
			}
			w := <-answered
			t.Log(w.Body.String())
			if w.Code != 200 || !strings.Contains(w.Body.String(), want) || strings.Contains(w.Body.String(), "YWJj") {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		})
	}
}
