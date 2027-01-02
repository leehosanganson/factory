package restapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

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
