package restapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func searchWorkers(t *testing.T) *Handler {
	now := time.Now()
	h, report := notesAndEmptyWorker(t, &now)
	report("has-notes")
	h.folders.sync(folderSyncRequest{WorkerID: "second", BootID: "boot", Projects: []FolderProject{
		{Name: "plan", Kind: projectsfolder.NotebookKind, State: "ready"},
		{Name: "tea", Kind: projectsfolder.NotebookKind, State: "ready"},
	}})
	return h
}

func takeSearch(t *testing.T, h *Handler, worker, notebook string) string {
	t.Helper()
	ops := h.syncNotebooks(notebookSyncRequest{WorkerID: worker, BootID: "boot"}).Ops
	if len(ops) != 1 || ops[0].Kind != "search_pages" || string(ops[0].Args) != `{"notebooks":["`+notebook+`"],"q":"tea"}` {
		t.Fatalf("%s: want one search for %s, got %+v", worker, notebook, ops)
	}
	return ops[0].ID
}

func answerSearch(t *testing.T, h *Handler, worker, id, data string) {
	t.Helper()
	result := notebookResultDTO{ID: id, OK: data != "", Data: json.RawMessage(data), Code: "invalid", Message: notebookKindUnknownMessage}
	if ops := h.syncNotebooks(notebookSyncRequest{WorkerID: worker, BootID: "boot", Results: []notebookResultDTO{result}}).Ops; len(ops) != 0 {
		t.Fatalf("duplicate search: %+v", ops)
	}
}

func TestSearchEveryWorker(t *testing.T) {
	for _, mode := range []string{"both", "old", "silent", "failed", "gone", "all failed", "all silent"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := searchWorkers(t)
				start := time.Now()
				response := make(chan *httptest.ResponseRecorder, 1)
				go func() { response <- operatorRequest(h, "GET", "/v1/folder/notebooks/search?q=tea", "") }()
				synctest.Wait()
				first := takeSearch(t, h, "has-notes", "plan")
				second := takeSearch(t, h, "second", "tea")
				switch mode {
				case "both":
					answerSearch(t, h, "second", second, `{"limited":true,"results":[{"notebook":"tea","title":"Tea"}]}`)
				case "old":
					answerSearch(t, h, "second", second, `{"results":[{"notebook":"tea","title":"Tea"},{"notebook":"plan","title":"Wrong tea"}]}`)
				case "gone":
					h.folders.sync(folderSyncRequest{WorkerID: "second", BootID: "boot"})
					answerSearch(t, h, "second", second, `{"limited":true,"results":[{"notebook":"tea","title":"Gone"}]}`)
				case "failed", "all failed":
					answerSearch(t, h, "second", second, "")
				}
				if mode == "all failed" {
					answerSearch(t, h, "has-notes", first, "")
				} else if mode != "all silent" {
					answerSearch(t, h, "has-notes", first, `{"limited":true,"results":[{"notebook":"plan","title":"List","updated_at":"2026-12-01T00:00:00Z"}]}`)
				}
				r := <-response
				if elapsed := time.Since(start); elapsed > notebookWaitTimeout {
					t.Fatalf("search took %v", elapsed)
				}
				if mode == "all failed" || mode == "all silent" {
					if mode == "all failed" && r.Code != 409 || mode == "all silent" && r.Code != 504 {
						t.Fatalf("%d: %s", r.Code, r.Body)
					}
					return
				}
				var got projectsfolder.PageSearch
				want := 1
				if mode == "both" || mode == "old" {
					want = 2
				}
				if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &got) != nil || got.Truncated != (mode != "both") || len(got.Results) != want || got.Results[want-1].Title != "List" || want == 2 && got.Results[0].Title != "Tea" {
					t.Fatalf("%d: %s", r.Code, r.Body)
				}
				t.Log(r.Body.String())
			})
		})
	}
}

func TestSearchAcrossWorkersHasOneLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := searchWorkers(t)
		response := make(chan *httptest.ResponseRecorder, 1)
		go func() { response <- operatorRequest(h, "GET", "/v1/folder/notebooks/search?q=tea", "") }()
		synctest.Wait()
		first := takeSearch(t, h, "has-notes", "plan")
		second := takeSearch(t, h, "second", "tea")
		const match = `{"notebook":"plan","title":"Tea"}`
		answerSearch(t, h, "has-notes", first, `{"limited":true,"results":[`+strings.Repeat(match+",", 19)+match+`]}`)
		answerSearch(t, h, "second", second, `{"limited":true,"results":[{"notebook":"tea","title":"Tea time","updated_at":"2026-12-01T00:00:00Z"}]}`)
		r := <-response
		var got projectsfolder.PageSearch
		if json.Unmarshal(r.Body.Bytes(), &got) != nil || !got.Truncated || len(got.Results) != 20 || got.Results[0].Title != "Tea time" {
			t.Fatalf("combined limit: %s", r.Body)
		}
	})
}

func TestHiddenWorkerDoesNotChangeSearch(t *testing.T) {
	w := newLeakWorld(t)
	w.addLimitedNotebook()
	w.limit("alice")
	bob := leakCaller{"bob", true}
	before := w.notebooks(bob, "/search?q=paint")
	// This Worker would be first for an unnamed call. It never answers.
	w.handler.folders.sync(folderSyncRequest{WorkerID: "another", BootID: "boot", Projects: []FolderProject{
		{Name: limitedNotebook, State: "ready", Kind: projectsfolder.NotebookKind},
	}})
	if after := w.notebooks(bob, "/search?q=paint"); after != before {
		t.Fatalf("search changed from %s to %s", before, after)
	}
}

func TestConcurrentWorkerSearches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := searchWorkers(t)
		for _, names := range [][]string{{"tea"}, {}} {
			go func() {
				data, err := h.backend.callNotebook(t.Context(), "search_pages", "", pageSearchArgs{Query: "tea", Notebooks: &names})
				var got projectsfolder.PageSearch
				if err != nil || json.Unmarshal(data, &got) != nil || !got.Limited || got.Truncated || len(got.Results) != len(names) {
					t.Errorf("%v: %s, %v", names, data, err)
				}
			}()
		}
		synctest.Wait()
		if ops := h.syncNotebooks(notebookSyncRequest{WorkerID: "has-notes"}).Ops; len(ops) != 0 {
			t.Fatalf("inaccessible worker: %+v", ops)
		}
		id := takeSearch(t, h, "second", "tea")
		answerSearch(t, h, "second", id, `{"limited":true,"results":[{"notebook":"tea","title":"Tea"}]}`)
		synctest.Wait()
	})
}

// Someone without notebooks gets the same answer whether or not others have notebooks.
func TestSearchWithoutNotebooksSaysNothingAboutOthers(t *testing.T) {
	for _, reported := range []string{"", "has-notes"} {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			h, report := notesAndEmptyWorker(t, &now)
			if reported != "" {
				report(reported)
			}
			data, err := h.backend.callNotebook(t.Context(), "search_pages", "", pageSearchArgs{Query: "tea", Notebooks: &[]string{}})
			if err != nil || string(data) != `{"results":[],"truncated":false,"limited":true}` {
				t.Fatalf("%q: %s, %v", reported, data, err)
			}
		})
	}
}

// A second Worker that reports notebooks while a search waits must not take it.
func TestSearchWaitsForTheWorkerItWasMeantFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		h, report := notesAndEmptyWorker(t, &now)
		report("has-notes")
		response := make(chan *httptest.ResponseRecorder, 1)
		go func() { response <- operatorRequest(h, "GET", "/v1/folder/notebooks/search?q=tea", "") }()
		synctest.Wait()
		h.folders.sync(folderSyncRequest{WorkerID: "a-new-one", BootID: "boot", Projects: []FolderProject{{Name: "tea", Kind: projectsfolder.NotebookKind, State: "ready"}}})
		if ops := h.syncNotebooks(notebookSyncRequest{WorkerID: "a-new-one", BootID: "boot"}).Ops; len(ops) != 0 {
			t.Fatalf("the new Worker took %+v", ops)
		}
		ops := h.syncNotebooks(notebookSyncRequest{WorkerID: "has-notes", BootID: "boot"}).Ops
		if len(ops) != 1 {
			t.Fatalf("want one search, got %+v", ops)
		}
		answerSearch(t, h, "has-notes", ops[0].ID, `{"results":[{"notebook":"plan","title":"Tea"}]}`)
		if r := <-response; r.Code != 200 || !strings.Contains(r.Body.String(), `"Tea"`) {
			t.Fatalf("%d: %s", r.Code, r.Body)
		}
	})
}

// A Worker reports a limited number of projects. A notebook beyond them is not asked for, so the answer must say so.
func TestSearchSaysWhenAWorkerHasMoreProjects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := searchWorkers(t)
		h.folders.sync(folderSyncRequest{WorkerID: "second", BootID: "boot", Truncated: true, Projects: []FolderProject{{Name: "tea", Kind: projectsfolder.NotebookKind, State: "ready"}}})
		response := make(chan *httptest.ResponseRecorder, 1)
		go func() { response <- operatorRequest(h, "GET", "/v1/folder/notebooks/search?q=tea", "") }()
		synctest.Wait()
		first, second := takeSearch(t, h, "has-notes", "plan"), takeSearch(t, h, "second", "tea")
		answerSearch(t, h, "has-notes", first, `{"limited":true,"results":[]}`)
		answerSearch(t, h, "second", second, `{"limited":true,"results":[]}`)
		if r := <-response; r.Code != 200 || !strings.Contains(r.Body.String(), `"truncated":true`) {
			t.Fatalf("%d: %s", r.Code, r.Body)
		}
	})
}
