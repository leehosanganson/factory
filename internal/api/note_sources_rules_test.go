package restapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// storedNotes is a store with one notebook in the database. Calls that a test does not expect panic.
type storedNotes struct {
	restjobs.NoteStore
	copying bool
	files   []restjobs.NoteFile
}

func (s *storedNotes) NotebookHomes(context.Context, ...string) ([]restjobs.NotebookHome, error) {
	return []restjobs.NotebookHome{{Notebook: "plan", Copying: s.copying}}, nil
}

func (s *storedNotes) ReadyNoteFiles(context.Context, string) ([]restjobs.NoteFile, error) {
	return s.files, nil
}

func (s *storedNotes) BeginNoteFile(context.Context, restjobs.NoteFile) error { return nil }

// A ticket on notes in the database says what it waits for, and says nothing when a Worker can take it.
func TestNoteSourcesWait(t *testing.T) {
	able := workerIsolation{workingNotes: true, noteSources: true, noteResearch: true}
	plain := workerIsolation{workingNotes: true}
	documents := restjobs.Request{Sources: []string{"plan.txt"}}
	research := restjobs.Request{WebResearch: true}
	for _, test := range []struct {
		name    string
		workers []workerIsolation
		paused  bool
		copying bool
		request restjobs.Request
		want    string
	}{
		{"nobody is there", nil, false, false, restjobs.Request{}, "Waiting for a helper that can work on these notes."},
		{"a Worker can take it", []workerIsolation{able}, false, false, documents, ""},
		{"no documents need no newer Worker", []workerIsolation{plain}, false, false, restjobs.Request{}, ""},
		{"a Worker too old for documents", []workerIsolation{plain}, false, false, documents, "Update Factory's helper to use documents with these notes."},
		{"no Worker searches the web", []workerIsolation{{workingNotes: true, noteSources: true}}, false, false, research, "Waiting for a helper that can search the web."},
		{"one of two can", []workerIsolation{plain, able}, false, false, documents, ""},
		{"an old sandbox image", []workerIsolation{{oldNotesImage: true}}, false, false, documents, "Update the sandbox image for Factory's helper to work on these notes."},
		{"a Worker that loses what the agent hands in", []workerIsolation{{oldNotes: true}}, false, false, restjobs.Request{}, "Update Factory's helper to work on these notes."},
		{"the computer is paused", []workerIsolation{able}, true, false, documents, computePausedWait},
		{"the notes are on their way", []workerIsolation{able}, false, true, documents, "These notes are being moved. The ticket will start after the move."},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
			h.notes = &storedNotes{copying: test.copying}
			h.harness.isolation = map[string]workerIsolation{}
			for i, worker := range test.workers {
				id := fmt.Sprintf("worker-%d", i)
				worker.seen, worker.offer = time.Now(), &workerOffer{agents: []string{"pi"}}
				h.harness.isolation[id] = worker
				if test.paused {
					h.harness.compute = map[string]computeRecord{id: {paused: true}}
				}
			}
			test.request.Repository, test.request.Agent = "plan", "pi"
			job := restjobs.Snapshot{ID: "job", Status: restjobs.StatusQueued, Request: test.request}
			if got := h.waitingRun(job, ""); got != test.want {
				t.Errorf("waits for %q, want %q", got, test.want)
			}
		})
	}
}

// A new ticket is refused when its documents are gone, or when nobody can search the web.
func TestNoteSourcesRefused(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	notes := &storedNotes{files: []restjobs.NoteFile{{Kind: restjobs.NoteSource, Name: "plan.txt"}, {Kind: restjobs.NotePicture, Name: "house.png"}}}
	h.notes = notes
	ask := func(sources ...string) string {
		return h.notebookSourcesError(t.Context(), restjobs.Request{Repository: "plan", Sources: sources})
	}
	if got := ask("plan.txt"); !strings.Contains(got, "cannot be checked") {
		t.Errorf("without a file store: %q", got)
	}
	h.config.FileStore = filestore.NewFolder(t.TempDir())
	if got := ask("plan.txt"); got != "" {
		t.Errorf("a document that is there: %q", got)
	}
	for _, sources := range [][]string{{"gone.txt"}, {"house.png"}, {"plan.txt", "plan.txt"}} {
		if ask(sources...) == "" {
			t.Errorf("accepted %v", sources)
		}
	}
	if got := h.webResearchError(t.Context(), "plan"); got != webResearchOff {
		t.Errorf("without a Worker that searches: %q", got)
	}
	h.harness.isolation = map[string]workerIsolation{"worker": {seen: time.Now(), noteResearch: true}}
	if got := h.webResearchError(t.Context(), "plan"); got != "" {
		t.Errorf("with a Worker that searches: %q", got)
	}
}

// workingSourcesFake is the store that a Worker's calls meet. after runs once the document was found.
type workingSourcesFake struct {
	remoteWorkerStoreFake
	workingStore
	file      restjobs.NoteFile
	lost      bool
	after     func()
	published []string
}

var errLost = errors.New("no access")

func (s *workingSourcesFake) WorkingSource(_ context.Context, _ restjobs.AttemptHandle, name string) (restjobs.NoteFile, error) {
	if s.lost || name != s.file.Name {
		return restjobs.NoteFile{}, errLost
	}
	if s.after != nil {
		s.after()
	}
	return s.file, nil
}

func (s *workingSourcesFake) WorkingResearch(context.Context, restjobs.AttemptHandle) (string, error) {
	if s.lost {
		return "", errLost
	}
	return "plan", nil
}

func (s *workingSourcesFake) PublishWebPage(_ context.Context, _ restjobs.AttemptHandle, file restjobs.NoteFile) error {
	s.published = append(s.published, file.Name)
	return nil
}

func workingSourcesHandler(t *testing.T) (*workingSourcesFake, *Handler, func(action, fields string) *httptest.ResponseRecorder) {
	t.Helper()
	store := &workingSourcesFake{}
	h := newRemoteWorkerHandler(t, store).(*Handler)
	h.notes, h.config.FileStore = &storedNotes{}, filestore.NewFolder(t.TempDir())
	return store, h, func(action, fields string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"worker_id":"one","boot_id":"two","generation":1,"owner_token":"%s",%s}`, strings.Repeat("a", 64), fields)
		return remoteRequest(h, "/v1/worker/attempts/00000000-0000-4000-8000-000000000001/"+action, body, remoteTestSecret)
	}
}

// A Worker reads only the document of its ticket, and nothing once the person lost access.
func TestWorkingDocument(t *testing.T) {
	store, h, call := workingSourcesHandler(t)
	data := []byte("measured twice")
	store.file = restjobs.NoteFile{Key: filestore.NewKey(), Kind: restjobs.NoteSource, Name: "plan.txt", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	if err := h.config.FileStore.Put(t.Context(), store.file.Key, strings.NewReader(string(data)), store.file.Size, store.file.SHA256); err != nil {
		t.Fatal(err)
	}
	read := func(name string, offset int) *httptest.ResponseRecorder {
		return call("note-file", fmt.Sprintf(`"working":true,"document":true,"file":%q,"offset":%d`, name, offset))
	}
	var piece WorkerDocument
	res := read("plan.txt", 9)
	if err := json.Unmarshal(res.Body.Bytes(), &piece); res.Code != http.StatusOK || err != nil || string(piece.Data) != "twice" || piece.Size != store.file.Size || piece.SHA256 != store.file.SHA256 {
		t.Fatalf("%d %s", res.Code, res.Body)
	}
	for name, res := range map[string]*httptest.ResponseRecorder{"another document": read("other.txt", 0), "past the end": read("plan.txt", 99), "before the start": read("plan.txt", -1)} {
		if res.Code != http.StatusNotFound {
			t.Errorf("%s: %d", name, res.Code)
		}
	}
	store.after = func() { store.lost = true }
	if res := read("plan.txt", 0); res.Code != http.StatusNotFound || strings.Contains(res.Body.String(), "data") {
		t.Errorf("access lost during the read: %d %s", res.Code, res.Body)
	}
}

// Web pages are kept under a name of the Controller, and only whole, readable ones.
func TestWorkingWebPage(t *testing.T) {
	store, h, call := workingSourcesHandler(t)
	send := func(number int, data, more string) int {
		return call("note-result", fmt.Sprintf(`"web_page":{"number":%d,"data":%q}%s`, number, base64.StdEncoding.EncodeToString([]byte(data)), more)).Code
	}
	if code := send(1, "URL: https://example.org\n", ""); code != http.StatusOK || fmt.Sprint(store.published) != "[web-00000000-1.md]" {
		t.Fatal(code, store.published)
	}
	for name, code := range map[string]int{"number": send(0, "text", ""), "too many": send(1000, "text", ""), "empty": send(1, "", ""), "not text": send(1, "a\x00b", ""), "two things at once": send(1, "text", `,"changes":0`)} {
		if code != http.StatusConflict {
			t.Errorf("%s: %d", name, code)
		}
	}
	h.config.FileStore = nil
	if code := send(2, "text", ""); code != http.StatusNotFound {
		t.Error("without a file store:", code)
	}
	store.lost = true
	if code := send(2, "text", ""); code != http.StatusNotFound {
		t.Error("without access:", code)
	}
	if len(store.published) != 1 {
		t.Error("published", store.published)
	}
}
