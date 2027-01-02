package restapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// TestPageRoutesAnswerWithTheWorkersBytes pins the status, body and Worker call of the page read,
// save and restore routes, so routing them through the page store changes no response.
func TestPageRoutesAnswerWithTheWorkersBytes(t *testing.T) {
	hash := strings.Repeat("b", 64)
	version := strings.Repeat("a", 40)
	pageData := `{"page":{"file":"welcome.md","title":"Welcome","hash":"` + hash + `"},"content":"# Welcome\n"}`
	changed := `{"error":{"code":"page_changed","message":"This page changed while you were editing. Reload it to see the new version."}}` + "\n"
	for _, tc := range []struct {
		name, method, path, body string
		result                   notebookResultDTO
		kind, args               string
		status                   int
		want                     string
	}{
		{
			name: "read", method: http.MethodGet, path: "/v1/folder/notebooks/plan/pages/welcome.md",
			result: notebookResultDTO{OK: true, Message: "Read.", Data: json.RawMessage(pageData)},
			kind:   "read_page", args: `{"path":"pages/welcome.md"}`, status: http.StatusOK, want: pageData + "\n",
		},
		{
			name: "read missing", method: http.MethodGet, path: "/v1/folder/notebooks/plan/pages/welcome.md",
			result: notebookResultDTO{OK: false, Code: "not_found", Message: projectsfolder.ErrPageNotFound.Error()},
			kind:   "read_page", args: `{"path":"pages/welcome.md"}`, status: http.StatusNotFound,
			want: `{"error":{"code":"not_found","message":"` + projectsfolder.ErrPageNotFound.Error() + `"}}` + "\n",
		},
		{
			name: "save", method: http.MethodPut, path: "/v1/folder/notebooks/plan/pages/welcome.md", body: `{"content":"# New\n","base_hash":"` + hash + `"}`,
			result: notebookResultDTO{OK: true, Message: "Saved.", Data: json.RawMessage(`{"page":{"file":"welcome.md","hash":"` + hash + `"}}`)},
			kind:   "save_page", args: `{"base_hash":"` + hash + `","content":"# New\n","path":"pages/welcome.md"}`, status: http.StatusOK,
			want: `{"page":{"file":"welcome.md","hash":"` + hash + `"}}` + "\n",
		},
		{
			name: "save changed", method: http.MethodPut, path: "/v1/folder/notebooks/plan/pages/welcome.md", body: `{"content":"# New\n","base_hash":"` + hash + `"}`,
			result: notebookResultDTO{OK: false, Code: "page_changed", Message: projectsfolder.ErrPageChanged.Error()},
			kind:   "save_page", args: `{"base_hash":"` + hash + `","content":"# New\n","path":"pages/welcome.md"}`, status: http.StatusConflict, want: changed,
		},
		{
			name: "restore", method: http.MethodPost, path: "/v1/folder/notebooks/plan/pages/welcome.md/history/" + version + "/restore", body: `{"base_hash":"` + hash + `"}`,
			result: notebookResultDTO{OK: true, Message: "Restored.", Data: json.RawMessage(`{"page":{"file":"welcome.md"}}`)},
			kind:   "restore_page", args: `{"base_hash":"` + hash + `","path":"pages/welcome.md","version":"` + version + `"}`, status: http.StatusOK,
			want: `{"page":{"file":"welcome.md"}}` + "\n",
		},
		{
			name: "restore changed", method: http.MethodPost, path: "/v1/folder/notebooks/plan/pages/welcome.md/history/" + version + "/restore", body: `{"base_hash":"` + hash + `"}`,
			result: notebookResultDTO{OK: false, Code: "page_changed", Message: projectsfolder.ErrPageChanged.Error()},
			kind:   "restore_page", args: `{"base_hash":"` + hash + `","path":"pages/welcome.md","version":"` + version + `"}`, status: http.StatusConflict, want: changed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
			handler := notebookTestHandler(t, &clock)
			response, call := historyAnswer(t, handler, tc.method, tc.path, tc.body, tc.result)
			if tc.kind == "save_page" || tc.kind == "restore_page" {
				var args map[string]string
				_ = json.Unmarshal([]byte(tc.args), &args)
				args["credits"] = handler.pageCredits("admin", "")
				encoded, _ := json.Marshal(args)
				tc.args = string(encoded)
			}
			if call.Kind != tc.kind || call.Notebook != "plan" || string(call.Args) != tc.args {
				t.Fatalf("call = %s %s %s, want %s plan %s", call.Kind, call.Notebook, call.Args, tc.kind, tc.args)
			}
			if response.Code != tc.status || withoutAssetIDs(t, response.Body.String()) != withoutAssetIDs(t, tc.want) || response.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("response = %d %q %q, want %d %q", response.Code, response.Header().Get("Content-Type"), response.Body.String(), tc.status, tc.want)
			}
		})
	}
}

// fakePages is an in-memory notebookPages, so page routes and live sessions can be tested without a database. A page is
// reached by its path or by the live key of its note; versions maps a version ID to its text.
type fakePages struct {
	mu       sync.Mutex
	pages    map[string]string
	versions map[string]string
}

// find is where the page is, for its path or the live key of its note.
func (f *fakePages) find(notebook, pagePath string) string {
	if id, ok := strings.CutPrefix(pagePath, liveNotePrefix); ok {
		for key := range f.pages {
			if name, path, _ := strings.Cut(key, "/"); name == notebook && memoryNoteID(name, path) == id {
				return key
			}
		}
	}
	return notebook + "/" + pagePath
}

func (f *fakePages) answer(pagePath, content string, withContent bool) json.RawMessage {
	digest := sha256.Sum256([]byte(content))
	answer := map[string]any{"page": map[string]string{"file": strings.TrimPrefix(pagePath, "pages/"), "hash": hex.EncodeToString(digest[:])}}
	if withContent {
		answer["content"] = content
	}
	data, _ := json.Marshal(answer)
	return data
}

func (f *fakePages) Read(_ context.Context, notebook, pagePath string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	content, ok := f.pages[f.find(notebook, pagePath)]
	if !ok {
		return nil, projectsfolder.ErrPageNotFound
	}
	return f.answer(pagePath, content, true), nil
}

func (f *fakePages) Save(_ context.Context, notebook, pagePath, content, baseHash, credits string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.saveLocked(notebook, pagePath, content, baseHash)
}

func (f *fakePages) saveLocked(notebook, pagePath, content, baseHash string) (json.RawMessage, error) {
	key := f.find(notebook, pagePath)
	current, ok := f.pages[key]
	if !ok && strings.HasPrefix(pagePath, liveNotePrefix) {
		return nil, projectsfolder.ErrPageNotFound
	}
	if ok && baseHash != "" {
		digest := sha256.Sum256([]byte(current))
		if hex.EncodeToString(digest[:]) != baseHash {
			return nil, projectsfolder.ErrPageChanged
		}
	}
	f.pages[key] = content
	return f.answer(pagePath, content, false), nil
}

func (f *fakePages) Restore(_ context.Context, notebook, pagePath, version, baseHash, credits string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	content, ok := f.versions[version]
	if !ok {
		return nil, projectsfolder.ErrVersionNotFound
	}
	return f.saveLocked(notebook, pagePath, content, baseHash)
}

func TestPageRoutesWorkOverMemoryNotes(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler, notes := noteTestHandler(t, &clock, map[string]string{"plan/pages/welcome.md": "# Welcome\n"})
	version := noteVersionID(1)
	page := "/v1/folder/notebooks/plan/pages/welcome.md"
	hashOf := func(content string) string {
		digest := sha256.Sum256([]byte(content))
		return hex.EncodeToString(digest[:])
	}

	read := operatorRequest(handler, http.MethodGet, page, "")
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), `"content":"# Welcome\n"`) || !strings.Contains(read.Body.String(), `"file":"welcome.md","hash":"`+hashOf("# Welcome\n")+`"`) {
		t.Fatalf("read = %d %q", read.Code, read.Body.String())
	}
	save := operatorRequest(handler, http.MethodPut, page, `{"content":"# New\n","base_hash":"`+hashOf("# Welcome\n")+`"}`)
	if save.Code != http.StatusOK || !strings.Contains(save.Body.String(), hashOf("# New\n")) {
		t.Fatalf("save = %d %s", save.Code, save.Body.String())
	}
	changed := `{"error":{"code":"page_changed","message":"` + projectsfolder.ErrPageChanged.Error() + `"}}` + "\n"
	stale := operatorRequest(handler, http.MethodPut, page, `{"content":"# Lost\n","base_hash":"`+hashOf("# Welcome\n")+`"}`)
	if stale.Code != http.StatusConflict || stale.Body.String() != changed {
		t.Fatalf("stale save = %d %q, want 409 %q", stale.Code, stale.Body.String(), changed)
	}
	staleRestore := operatorRequest(handler, http.MethodPost, page+"/history/"+version+"/restore", `{"base_hash":"`+hashOf("# Welcome\n")+`"}`)
	if staleRestore.Code != http.StatusConflict || staleRestore.Body.String() != changed {
		t.Fatalf("stale restore = %d %q", staleRestore.Code, staleRestore.Body.String())
	}
	restore := operatorRequest(handler, http.MethodPost, page+"/history/"+version+"/restore", `{"base_hash":"`+hashOf("# New\n")+`"}`)
	if restore.Code != http.StatusOK || notes.pages["plan/pages/welcome.md"] != "# Welcome\n" {
		t.Fatalf("restore = %d %s, page %q", restore.Code, restore.Body.String(), notes.pages["plan/pages/welcome.md"])
	}
	missing := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/plan/pages/gone.md", "")
	if want := `{"error":{"code":"not_found","message":"` + projectsfolder.ErrPageNotFound.Error() + `"}}` + "\n"; missing.Code != http.StatusNotFound || missing.Body.String() != want {
		t.Fatalf("missing page = %d %q, want 404 %q", missing.Code, missing.Body.String(), want)
	}
}

func TestWorkerPagesReportAStaleSaveAsPageChanged(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	saved := make(chan error, 1)
	go func() {
		_, err := handler.pages.Save(context.Background(), "plan", "pages/welcome.md", "# New\n", strings.Repeat("b", 64), "")
		saved <- err
	}()
	call := awaitNotebookCall(t, handler)
	notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, OK: false, Code: "page_changed", Message: projectsfolder.ErrPageChanged.Error()})
	if err := <-saved; !errors.Is(err, projectsfolder.ErrPageChanged) {
		t.Fatalf("stale save error = %v, want ErrPageChanged", err)
	}
}
