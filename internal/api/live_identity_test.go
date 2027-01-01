package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
)

// openIdentity opens a page live and answers its identity and epoch.
func openIdentity(t *testing.T, h *Handler, file string) (identity, epoch string) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeAsDashboardOperator(w, httptest.NewRequest(http.MethodGet, planPages+"/"+file+"/live", nil))
	var page struct{ Identity, Epoch string }
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK || page.Identity == "" {
		t.Fatalf("open %s: %d %s", file, w.Code, w.Body)
	}
	return page.Identity, page.Epoch
}

func sqliteAt(t *testing.T, path string) *restjobs.SQLiteStore {
	t.Helper()
	store, err := restjobs.OpenSQLiteStore(path, managerConfig(4, 64, 8))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func privateFile(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, name)
}

// Without lasting storage the asset numbers start again at 1 after a restart, so the same number can be another note's.
func TestLiveIdentityAfterARestart(t *testing.T) {
	before, beforeEpoch := openIdentity(t, newLiveHarness(t, "").handler, "welcome.md")
	after, afterEpoch := openIdentity(t, newLiveHarness(t, "").handler, "welcome.md")
	if before == after || beforeEpoch == afterEpoch {
		t.Errorf("memory: %q and then %q", before, after)
	}
	path, seen := privateFile(t, "live.db"), ""
	for range 2 {
		store := sqliteAt(t, path)
		h := newTestHandler(t, store, nil)
		h.config.DashboardOperatorID = "admin"
		h.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Plan"}}})
		h.pages = &fakePages{pages: map[string]string{"plan/pages/welcome.md": "abc"}}
		identity, _ := openIdentity(t, h, "welcome.md")
		if seen != "" && identity != seen {
			t.Errorf("sqlite: %q and then %q", seen, identity)
		}
		seen = identity
		store.CloseStore()
	}
}

type numberless struct{ *restjobs.LocalManager }

func (numberless) AssetNumbers(context.Context, []restjobs.AssetRef) (map[restjobs.AssetRef]int64, error) {
	return nil, errors.New("the database is away")
}

// A page that the server cannot name is not opened: the tab could not tell later whether it is the same note.
func TestLivePageWithoutAnIdentityIsNotOpened(t *testing.T) {
	x := newLiveHarness(t, "abc")
	manager := x.handler.manager
	x.handler.manager = numberless{manager.(*restjobs.LocalManager)}
	status, _, data := x.send("admin", http.MethodGet, livePath, "", "")
	wantLiveError(t, status, data, http.StatusServiceUnavailable, livepage.CodeNotebookUnavailable)
	if people := x.session().Participants(); len(people) != 0 {
		t.Errorf("on the page: %+v", people)
	}
	x.handler.manager = manager
	openIdentity(t, x.handler, "welcome.md")
}

// In a folder an asset ID belongs to the file name. A page that a kept result removes takes its ID with it, so another
// page with that name is another note, and it has its ID again when the result is put back.
func TestAFolderPageThatReplacesARemovedOneIsAnotherNote(t *testing.T) {
	stores := map[string]func() approvalStore{
		"memory": func() approvalStore { return newTestManager(t, managerConfig(4, 64, 8)) },
		"sqlite": func() approvalStore {
			store := sqliteAt(t, privateFile(t, "removed.db"))
			t.Cleanup(func() { store.CloseStore() })
			return store
		},
	}
	for name, store := range stores {
		t.Run(name, func(t *testing.T) {
			b := newKeepBench(t, store())
			pages := &fakePages{pages: map[string]string{"plan/pages/plan.md": ""}}
			b.h.pages = pages
			b.renamed = `{"done":true,"changed":["new.md"],"added":["new.md"],"removed":["plan.md"]}`
			b.restored = `{"done":true,"added":["plan.md"],"removed":["new.md"]}`
			first, _ := openIdentity(t, b.h, "plan.md")
			id := b.h.pageAssetID("plan", "plan.md")
			job := b.result("admin", "Remove the plan")
			b.must(keepAdmin, job, "keep", "", http.StatusOK)
			if b.h.live.lookup("plan", "pages/plan.md") != nil {
				t.Error("the removed page still has its session")
			}
			w := httptest.NewRecorder()
			b.h.ServeAsDashboardOperator(w, httptest.NewRequest(http.MethodGet, "/v1/assets/"+id, nil))
			if w.Code != http.StatusNotFound {
				t.Errorf("the ID of the removed page: %d %s", w.Code, w.Body)
			}
			if second, _ := openIdentity(t, b.h, "plan.md"); second == first {
				t.Errorf("another page at the old name is also %q", first)
			}
			b.must(keepAdmin, job, "restore-before", "", http.StatusOK)
			if again, _ := openIdentity(t, b.h, "plan.md"); again != first {
				t.Errorf("put back as %q, was %q", again, first)
			}
		})
	}
}

// The address of a page is not part of what was asked, so the same request after a rename gets the same comment.
func TestACommentSentAgainAfterARenameIsTheSameComment(t *testing.T) {
	x := newLiveHarness(t, "Hello world\n")
	admin := x.open("admin")
	live := x.handler.live.lookup("plan", "pages/welcome.md")
	post := func(route notebookRoute, path, key, body string) livepage.PageComment {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		x.handler.postLiveComment(w, r, live, route, "admin")
		var comment livepage.PageComment
		if err := json.Unmarshal(w.Body.Bytes(), &comment); err != nil || w.Code != http.StatusCreated {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return comment
	}
	body := commentBody(admin.Epoch, 0, 6, 11, "x")
	comment := post(notebookRoute{live: "comment"}, commentsPath, "c1", body)
	renamed := planPages + "/next.md/live/comments"
	if again := post(notebookRoute{live: "comment"}, renamed, "c1", body); again.ID != comment.ID {
		t.Errorf("another comment %+v", again)
	}
	reply := notebookRoute{live: "reply", comment: comment.ID}
	post(reply, commentsPath+"/"+comment.ID+"/replies", "r1", `{"body":"y"}`)
	if again := post(reply, renamed+"/"+comment.ID+"/replies", "r1", `{"body":"y"}`); len(again.Messages) != 2 {
		t.Errorf("another reply %+v", again)
	}
	// A decision is remembered in the same way.
	for _, path := range []string{livePath, planPages + "/next.md/live"} {
		r := httptest.NewRequest(http.MethodPost, path+"/save", strings.NewReader(fmt.Sprintf(`{"epoch":%q}`, admin.Epoch)))
		r.Header.Set("Idempotency-Key", "s1")
		w := httptest.NewRecorder()
		x.handler.postLiveDecision(w, r, live, notebookRoute{live: "save"}, "admin")
		if w.Code != http.StatusOK {
			t.Errorf("save at %s: %d %s", path, w.Code, w.Body)
		}
	}
}
