package restapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// noteServer is a server on PostgreSQL. Its Worker has the folders of two notebooks: "garden", and an old one of "plan",
// which the database keeps.
type noteServer struct {
	t       *testing.T
	store   *restjobs.PostgresStore
	db      *sql.DB
	handler *Handler
	worker  *leakWorker
}

const (
	planPages = "/v1/folder/notebooks/plan/pages"
	planPage  = planPages + "/a.md"
)

func newNoteServer(t *testing.T) *noteServer {
	t.Helper()
	store, db := newPostgresAPIDatabase(t, 4, restjobs.Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 1024})
	s := &noteServer{t: t, store: store, db: db, handler: newPostgresRemoteWorkerHandler(t, store)}
	s.check(store.CreateNotebook(t.Context(), "plan", "Plan"))
	s.report("plan", "garden")
	s.worker = &leakWorker{pages: map[string]string{"plan": "# Old folder\n", "garden": "# Garden\n"}}
	t.Cleanup(serveNotebookWorker(s.handler, s.worker.answer))
	return s
}

func (s *noteServer) check(err error) {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
}

// report is what a Worker of any version says: its folders, with no word about the database.
func (s *noteServer) report(names ...string) {
	var folders []FolderProject
	for _, name := range names {
		folders = append(folders, FolderProject{Name: name, State: "ready", Kind: projectsfolder.NotebookKind, Versioned: true, Title: "Folder of " + name})
	}
	s.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: folders})
}

func (s *noteServer) ask(method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", "note-server-test-key")
	response := httptest.NewRecorder()
	s.handler.config.DashboardOperatorID = "admin"
	s.handler.ServeAsDashboardOperator(response, r)
	return response
}

// want sends a request and compares the status, and the error code of a refusal.
func (s *noteServer) want(status int, code, method, path, body string) string {
	s.t.Helper()
	response := s.ask(method, path, body)
	var refusal struct {
		Error struct{ Code string }
	}
	_ = json.Unmarshal(response.Body.Bytes(), &refusal)
	if response.Code != status || refusal.Error.Code != code {
		s.t.Errorf("%s %s %.200s = %d %.300s, want %d %s", method, path, body, response.Code, response.Body, status, code)
	}
	return response.Body.String()
}

// noWorker fails when a call reached the Worker for the notebook of the database, or for no notebook at all.
func (s *noteServer) noWorker() {
	s.t.Helper()
	if calls := append(s.worker.asked("plan"), s.worker.asked("")...); len(calls) > 0 {
		s.t.Errorf("the Worker was asked %q", calls)
	}
}

func saveBody(text, base string) string {
	body, _ := json.Marshal(map[string]string{"content": text, "base_hash": base})
	return string(body)
}

type pageHistoryAnswer struct {
	Versions  []projectsfolder.Version
	Truncated bool
}

func (s *noteServer) history(page string) (history pageHistoryAnswer) {
	s.t.Helper()
	s.check(json.Unmarshal([]byte(s.want(200, "", "GET", page+"/history", "")), &history))
	return history
}

func (s *noteServer) rename(from, to string) {
	s.t.Helper()
	note, _, err := s.store.ReadNote(s.t.Context(), "plan", "pages/"+from)
	s.check(err)
	_, err = s.store.RenameNote(s.t.Context(), note.NoteRef, "pages/"+to, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	s.check(err)
}

// The answers have the fields a Worker's have, down to the empty lists.
func TestPostgresDatabaseNotebookAnswersLikeAWorker(t *testing.T) {
	s := newNoteServer(t)
	same := func(what, got, want string) {
		t.Helper()
		var g, w any
		s.check(json.Unmarshal([]byte(withoutAssetIDs(t, got)), &g))
		s.check(json.Unmarshal([]byte(want), &w))
		gotJSON, _ := json.Marshal(g)
		wantJSON, _ := json.Marshal(w)
		if string(gotJSON) != string(wantJSON) {
			t.Errorf("%s = %s, want %s", what, gotJSON, wantJSON)
		}
	}
	same("no pages", s.want(200, "", "GET", planPages, ""), `{"pages":[],"pictures":[],"truncated":false,"skipped":[]}`)

	created := s.want(200, "", "PUT", planPage, saveBody("# First\n", ""))
	note, _, err := s.store.ReadNote(t.Context(), "plan", "pages/a.md")
	s.check(err)
	at := func(moment time.Time) string { data, _ := json.Marshal(moment); return string(data) }
	page := fmt.Sprintf(`{"file":"a.md","title":"First","type":"page","hash":%q,"size":8,"updated_at":%s}`, textHash("# First\n"), at(note.UpdatedAt))
	page = strings.Replace(page, `"type":"page"`, fmt.Sprintf(`"type":%q`, note.Type), 1)
	same("created", created, `{"page":`+page+`}`)
	same("read", s.want(200, "", "GET", planPage, ""), `{"page":`+page+`,"content":"# First\n"}`)
	same("one page", s.want(200, "", "GET", planPages, ""), `{"pages":[`+page+`],"pictures":[],"truncated":false,"skipped":[]}`)

	versions, _, err := s.store.NoteHistory(t.Context(), note.NoteRef)
	s.check(err)
	version := fmt.Sprintf(`{"id":"%039d1","time":%s,"who":"you","description":%q,"makers":[{"name":"you"}]}`, 0, at(versions[0].CreatedAt.Truncate(time.Second)), strings.Replace(versions[0].Summary, "You edited", "Edited", 1))
	same("history", s.want(200, "", "GET", planPage+"/history", ""), `{"versions":[`+version+`],"truncated":false}`)
	same("version", s.want(200, "", "GET", planPage+"/history/"+noteVersionID(1), ""), `{"version":`+version+`,"content":"# First\n"}`)

	// A caller that does not hide the writers by itself gets no names.
	raw, err := s.handler.backend.callNotebook(t.Context(), "history", "plan", map[string]string{"path": "pages/a.md"})
	if err != nil || strings.Contains(string(raw), "credits") {
		t.Errorf("history without asking for the writers = %s %v", raw, err)
	}
	same("notebooks", s.want(200, "", "GET", "/v1/folder/notebooks", ""), `{"notebooks":[{"name":"garden","title":"Folder of garden"},{"name":"plan","title":"Plan"}]}`)
	s.noWorker()
}

func TestPostgresDatabaseNotebookSavesAndRestores(t *testing.T) {
	s := newNoteServer(t)
	one, two, three := "# One\n", "# Two\n", "# Three\n"
	s.want(200, "", "PUT", planPage, saveBody(one, ""))
	s.want(409, "page_exists", "PUT", planPage, saveBody(two, ""))
	s.want(200, "", "PUT", planPage, saveBody(two, textHash(one)))
	s.want(200, "", "PUT", planPage, saveBody(two, textHash(one))) // The first answer was lost.
	s.want(409, "page_changed", "PUT", planPage, saveBody(three, textHash(one)))
	if versions := s.history(planPage).Versions; len(versions) != 2 {
		t.Errorf("versions after a repeated and a refused save: %+v", versions)
	}
	restore := func(version string) string { return planPage + "/history/" + version + "/restore" }
	base := func(text string) string { return `{"base_hash":"` + textHash(text) + `"}` }
	s.want(409, "page_changed", "POST", restore(noteVersionID(1)), base(one))
	s.want(200, "", "POST", restore(noteVersionID(1)), base(two))
	s.want(200, "", "POST", restore(noteVersionID(1)), base(one)) // It has this text already.
	if body := s.want(200, "", "GET", planPage, ""); !strings.Contains(body, `"content":"# One\n"`) {
		t.Errorf("after the restore: %s", body)
	}
	if versions := s.history(planPage).Versions; len(versions) != 3 || versions[0].ID != noteVersionID(3) {
		t.Errorf("versions after the restores: %+v", versions)
	}

	missing := planPages + "/none.md"
	s.want(404, "not_found", "GET", missing, "")
	s.want(404, "not_found", "PUT", missing, saveBody(one, textHash(two)))
	s.want(404, "not_found", "GET", missing+"/history/"+noteVersionID(1), "")
	s.want(404, "not_found", "POST", missing+"/history/"+noteVersionID(1)+"/restore", base(one))
	if history := s.history(missing); len(history.Versions) != 0 {
		t.Errorf("history of no page: %+v", history)
	}
	for _, version := range []string{
		noteVersionID(0), noteVersionID(99), strings.Repeat("a", 40), strings.Repeat("0", 39) + "A", strings.Repeat("0", 23) + "8" + strings.Repeat("0", 16), "1", "+" + strings.Repeat("0", 38) + "1",
	} {
		s.want(404, "not_found", "GET", planPage+"/history/"+version, "")
		s.want(404, "not_found", "POST", restore(version), base(one))
		if number, err := noteVersionNumber(version); err == nil && number != 99 {
			t.Errorf("%q names version %d", version, number)
		}
	}

	s.want(200, "", "PUT", planPages+"/empty.md", saveBody("", ""))
	s.want(200, "", "GET", planPages+"/empty.md", "")
	s.want(200, "", "PUT", planPages+"/%C3%96ffnungszeiten%20%E6%97%A5%E6%9C%AC.md", saveBody("日本\n", ""))
	if body := s.want(200, "", "GET", planPages, ""); !strings.Contains(body, "Öffnungszeiten 日本.md") {
		t.Errorf("list with an international name: %s", body)
	}
	s.want(400, "invalid_request", "PUT", planPages+"/con.md", saveBody("x", ""))
	s.want(413, "page_too_large", "PUT", planPages+"/big.md", saveBody(strings.Repeat("x", projectsfolder.MaxPageBytes+1), ""))
	s.want(422, "unsupported", "PUT", planPages+"/zero.md", saveBody("a\x00b", ""))

	// The page is one note through all its names.
	s.rename("a.md", "b.md")
	s.want(404, "not_found", "GET", planPage, "")
	if versions := s.history(planPages + "/b.md").Versions; len(versions) != 4 {
		t.Errorf("versions after a rename: %+v", versions)
	}
	s.noWorker()
}

func TestPostgresDatabaseNotebookKeepsItsLimits(t *testing.T) {
	s := newNoteServer(t)
	text := "0"
	s.want(200, "", "PUT", planPage, saveBody(text, ""))
	note, _, err := s.store.ReadNote(t.Context(), "plan", "pages/a.md")
	s.check(err)
	you := restjobs.NoteChange{Actor: projectsfolder.ActorYou}
	for i := range projectsfolder.MaxHistoryVersions {
		next := fmt.Sprint(i + 1)
		_, err := s.store.SaveNote(t.Context(), note.NoteRef, next, textHash(text), you)
		s.check(err)
		text = next
	}
	if history := s.history(planPage); len(history.Versions) != projectsfolder.MaxHistoryVersions || !history.Truncated {
		t.Errorf("a long history has %d versions, truncated %v", len(history.Versions), history.Truncated)
	}
	for i := range projectsfolder.MaxNotebookPages - 1 {
		_, err := s.store.CreateNote(t.Context(), "plan", fmt.Sprintf("pages/n%d.md", i), "x", you)
		s.check(err)
	}
	s.want(409, "notebook_full", "PUT", planPages+"/one-more.md", saveBody("x", ""))
	var list struct{ Pages []notePage }
	s.check(json.Unmarshal([]byte(s.want(200, "", "GET", planPages, "")), &list))
	if len(list.Pages) != projectsfolder.MaxNotebookPages {
		t.Errorf("%d pages are listed", len(list.Pages))
	}
}

func TestPostgresTwoPeopleSaveADatabasePageAtOnce(t *testing.T) {
	s := newNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("start", ""))
	var codes [2]int
	var bodies [2]string
	var both sync.WaitGroup
	for i, person := range []string{"alice", "bob"} {
		both.Go(func() {
			r := httptest.NewRequest("PUT", planPage, strings.NewReader(saveBody(person, textHash("start"))))
			r.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			s.handler.ServeAsDashboardSubmitter(response, r, restserver.Principal{ID: person, Role: "submitter"})
			codes[i], bodies[i] = response.Code, response.Body.String()
		})
	}
	both.Wait()
	late := slices.Index(codes[:], http.StatusConflict)
	if late < 0 || codes[1-late] != http.StatusOK || !strings.Contains(bodies[late], `"page_changed"`) {
		t.Errorf("two saves = %v %q", codes, bodies)
	}
	s.report("plan")
	for i, word := range []string{"alice", "bob"} {
		if hits := s.search(word).Results; (len(hits) == 1) != (codes[i] == http.StatusOK) {
			t.Errorf("search for %s after concurrent writes: %+v", word, hits)
		}
	}
	if versions := s.history(planPage).Versions; len(versions) != 2 {
		t.Errorf("versions: %+v", versions)
	}
}

// renamedMeanwhile is a store where a note gets a new name just after a caller read it.
type renamedMeanwhile struct {
	restjobs.NoteStore
	rename func()
}

func (s renamedMeanwhile) ReadNote(ctx context.Context, notebook, path string) (restjobs.Note, string, error) {
	note, text, err := s.NoteStore.ReadNote(ctx, notebook, path)
	s.rename()
	return note, text, err
}

func TestPostgresASaveFollowsARenamedNote(t *testing.T) {
	s := newNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("start", ""))
	rename := func() {
		s.rename("a.md", "b.md")
		s.want(200, "", "PUT", planPage, saveBody("another note under the old name", ""))
	}
	pages := databasePages{renamedMeanwhile{s.store, rename}}
	args := map[string]string{"path": "pages/a.md", "content": "mine", "base_hash": textHash("start")}
	if answer, err := pages.callNotebook(t.Context(), "save_page", "plan", args); err != nil || !strings.Contains(string(answer), `"file":"b.md"`) {
		t.Errorf("save = %s %v", answer, err)
	}
	if body := s.want(200, "", "GET", planPages+"/b.md", ""); !strings.Contains(body, `"content":"mine"`) {
		t.Errorf("the renamed note = %s", body)
	}
	if body := s.want(200, "", "GET", planPage, ""); !strings.Contains(body, "another note") {
		t.Errorf("the new note = %s", body)
	}
}

// Every other route of a notebook answers one refusal. A new route needs a decision here.
func TestPostgresDatabaseNotebookRefusesTheRest(t *testing.T) {
	s := newNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("start", ""))
	served := []string{"", "working", "{name}/download/{docx}", "{name}/pictures", "{name}/pictures/{file}", "{name}/sources", "{name}/download", "{name}/pages", "{name}/pages/{file}/links", "{name}/pages/{file}", "{name}/pages/{file}/history", "{name}/pages/{file}/history/{version}", "{name}/pages/{file}/history/{version}/restore", "{name}/delegations", "{name}/delegations/{delegation}", "{name}/delegations/{delegation}/cancel"}
	fill := strings.NewReplacer("{name}", "plan", "{file}", "a.md", "{docx}", "a.docx", "{version}", noteVersionID(1), "{suggestion}", "s-1", "{decision}", "keep",
		"{comment}", "pc-1", "{message}", "m-1", "{delegation}", "d-1", "{result}", unknownID, "{action}", "keep")
	for _, spec := range notebookRoutes {
		if slices.Contains(served, spec.pattern) || spec.pattern == "search" || strings.Contains(spec.pattern, "/live") {
			continue
		}
		path := strings.Replace(fill.Replace(spec.path()), "/pictures/a.md", "/pictures/a.png", 1)
		for _, method := range spec.methods {
			body := ""
			if method != http.MethodGet {
				body = "{}"
			}
			if method == "GET" && strings.Contains(spec.pattern, "/results/") {
				s.want(404, "not_found", method, path, body)
				continue
			}
			s.want(422, "not_available", method, path, body)
		}
	}
	s.want(200, "", "GET", planPages+"?links=true", "")
	for _, kind := range []string{
		"create", "create_named", "add_picture", "read_picture", "add_source", "prepare_source_file", "review",
		"result_page", "keep", "keep_supported", "keep_reviewed", "keep_both", "discard", "restore_before", "combine_check", "tick_line", "one of a later version",
	} {
		if data, err := s.handler.backend.callNotebook(t.Context(), kind, "plan", map[string]any{"path": "pages/a.md", "links": "true"}); !refusedAs(err, notebookNotAvailableCode) {
			t.Errorf("%s = %s %v", kind, data, err)
		}
	}
	if _, err := s.handler.live.ensure(t.Context(), s.handler.pages, "plan", "pages/a.md"); !refusedAs(err, notebookNotAvailableCode) {
		t.Errorf("path-only agent session: %v", err)
	}
	s.noWorker()
	if live := s.handler.live.lookup("garden", "pages/a.md"); live != nil {
		t.Fatal("a live page is open before anyone opened it")
	}
	s.want(200, "", "GET", "/v1/folder/notebooks/garden/pages/a.md/live", "")
	s.want(200, "", "GET", "/v1/folder/notebooks/garden/pages?links=true", "")
}

// A Worker keeps reporting the folder of a notebook that moved, and may come back after a restart of either side.
func TestPostgresTheDatabaseOverrulesFolderReports(t *testing.T) {
	s := newNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("in the database", ""))
	states := map[string]func(){
		"reported":           func() {},
		"not reported":       func() { s.report("garden") },
		"the report is old":  func() { s.handler.folders.now = func() time.Time { return time.Now().Add(2 * folderReportTTL) } },
		"restart, no Worker": func() { s.handler = newPostgresRemoteWorkerHandler(t, s.store) },
		"restart, then a Worker": func() {
			s.handler = newPostgresRemoteWorkerHandler(t, s.store)
			s.report("plan", "garden")
		},
	}
	before := s.handler
	for name, state := range states {
		t.Run(name, func(t *testing.T) {
			s.t, s.handler, s.handler.folders.now = t, before, time.Now
			s.report("plan", "garden")
			state()
			if body := s.want(200, "", "GET", planPage, ""); !strings.Contains(body, "in the database") {
				t.Errorf("read = %s", body)
			}
			if body := s.want(200, "", "GET", "/v1/folder/notebooks", ""); strings.Count(body, `"plan"`) != 1 || !strings.Contains(body, `"title":"Plan"`) {
				t.Errorf("notebooks = %s", body)
			}
			names, err := s.handler.claimableFolderNames(t.Context())
			s.check(err)
			if !s.handler.repositoryAllowed("plan") || slices.Contains(names, "plan") || !s.handler.assignmentAllowed("plan") {
				t.Error("wrong admission or old folder still eligible")
			}
			s.want(202, "", "POST", "/v1/threads", `{"repository":"plan","task":"Draft"}`)
			s.noWorker()
		})
	}
}

func workingClaim(h *Handler, id, worker, boot string, able ...string) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"claim_id":%q,"worker_id":%q,"boot_id":%q,"repositories":["widget"],"thread_sessions":true,"execution_ready":true}`, id, worker, boot)
	req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
	req.Header.Set("Factory-Working-Notes", "1")
	req.Header.Set("Factory-Notes-Hand-In", "1")
	for _, header := range able {
		req.Header.Set(header, "1")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestPostgresWorkingClaims(t *testing.T) {
	s := newNoteServer(t)
	s.report("garden")
	if created := principalRequest(s.handler, "POST", "/v1/threads", `{"repository":"plan","task":"Draft"}`, namedPrincipalToken("admin")); created.Code >= 300 {
		t.Fatalf("create %d %s", created.Code, created.Body)
	}
	if got := claimFolderJob(s.handler, "old"); got.Code != 204 {
		t.Fatal(got.Code)
	}
	if wait := s.handler.placeWait("", "", "plan", nil); !strings.Contains(wait, "helper") {
		t.Fatal(wait)
	}
	claimed := make(chan string, 2)
	for _, worker := range []string{"east", "west"} {
		go func() {
			w := workingClaim(s.handler, worker, worker, "boot")
			switch w.Code {
			case 204:
				claimed <- ""
			case 200:
				if !strings.Contains(w.Body.String(), `"working_notes":true`) || strings.Contains(w.Body.String(), `"folder_project"`) {
					t.Error("bad routing")
				}
				claimed <- worker
			default:
				t.Error(w.Code)
				claimed <- ""
			}
		}()
	}
	first, second := <-claimed, <-claimed
	if (first == "") == (second == "") {
		t.Fatal("want exactly one claim")
	}
	winner := first + second
	if w := workingClaim(s.handler, winner, winner, "boot"); w.Code != 200 || !strings.Contains(w.Body.String(), `"working_notes":true`) {
		t.Fatal("replay", w.Code)
	}
	if w := workingClaim(s.handler, winner, winner, "restart"); w.Code == 200 {
		t.Fatal("boot replay")
	}
	if _, _, err := s.store.AdmitSessionThreadAs("other", "admin", restjobs.Request{Repository: "plan", Task: "Another"}); err != nil {
		t.Fatal(err)
	}
	if w := workingClaim(s.handler, "other", "another", "boot"); w.Code != 200 {
		t.Fatal("independent ticket", w.Code)
	}
}

// The Worker released before new notebooks moved here works on these notes, but leaves the agent's new notes, tickets and
// proof behind. It gets no such work while the server is newer than it is.
func TestPostgresAWorkerWithoutTheHandInGetsNoNotes(t *testing.T) {
	s := newNoteServer(t)
	s.report("garden")
	if created := principalRequest(s.handler, "POST", "/v1/threads", `{"repository":"plan","task":"Draft"}`, namedPrincipalToken("admin")); created.Code >= 300 {
		t.Fatalf("create %d %s", created.Code, created.Body)
	}
	claim := func(id string, more ...string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"claim_id":%q,"worker_id":"east","boot_id":"boot","repositories":["widget"],"thread_sessions":true,"reply_jobs":true,"project_replies":true,"hand_in":true,"execution_ready":true}`, id)
		r := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+remoteTestSecret)
		r.Header.Set("Factory-Criteria", "2")
		r.Header.Set("Factory-Continue-PR", "2")
		for _, header := range append(more, "Agent-Sessions", "No-Publish", "Agent-Prompt", "Return-Files", "Ticket-Steps", "Delivery", "Move-PR", "Fresh-Copy", "Ticket-Start", "Ticket-Files", "Steps", "Secret-Check", "Database-Notes", "Working-Notes", "Note-Sources", "Note-Research") {
			r.Header.Set("Factory-"+header, "1")
		}
		w := httptest.NewRecorder()
		s.handler.ServeHTTP(w, r)
		return w
	}
	if got := claim("old"); got.Code != http.StatusNoContent {
		t.Fatalf("the Worker of before got %d %s", got.Code, got.Body)
	}
	if wait := s.handler.placeWait("", "", "plan", nil); wait != "Update Factory's helper to work on these notes." {
		t.Errorf("waits for %q", wait)
	}
	if got := claim("new", "Notes-Hand-In"); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"hand_in":true`) {
		t.Errorf("the updated Worker got %d %s", got.Code, got.Body)
	}
}

func TestPostgresWorkingPinnedAgent(t *testing.T) {
	s := newNoteServer(t)
	h := s.handler
	h.config.HarnessSettingsFile = t.TempDir() + "/agents.json"
	h.config.DashboardOperatorID = "admin"
	h.config.People = []Person{{ID: "alice", Role: "submitter", Enabled: true}}
	f := &harnessFixture{t: t, h: h}
	w := f.join("one", "boot", map[string]string{"claude": "passed"})
	w.moves, w.makes = true, true
	w.keys = []string{"anthropic"}
	w.report()
	id := f.create("Writer", w.id, "claude")
	rounds(2, w)
	_, _, err := s.store.AdmitSessionThreadAs("pinned", "alice", restjobs.Request{Repository: "plan", Task: "Draft", Agent: id})
	s.check(err)
	claim := func(worker, capability string) int {
		body := fmt.Sprintf(`{"claim_id":%q,"worker_id":%q,"boot_id":"boot","repositories":["widget"],"thread_sessions":true,"sandboxed":true,"ready_agents":[%q]}`, worker+capability, worker, id)
		req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Factory-Agent-Sessions", "1")
		req.Header.Set("Factory-Working-Notes", capability)
		req.Header.Set("Factory-Notes-Hand-In", capability)
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		return res.Code
	}
	if code := claim("other", "1"); code != 204 {
		t.Fatal("wrong computer", code)
	}
	if code := claim("one", ""); code != 204 {
		t.Fatal("old Worker", code)
	}
	if wait := h.placeWait("", id, "plan", nil); !strings.Contains(wait, "Waiting for a helper") {
		t.Fatal(wait)
	}
	if code := claim("one", "0"); code != 204 {
		t.Fatal("old image", code)
	}
	if wait := h.placeWait("", id, "plan", nil); !strings.Contains(wait, "sandbox image") {
		t.Fatal(wait)
	}
	if code := claim("one", "1"); code != 200 {
		t.Fatal("chosen computer", code)
	}
}

func TestPostgresWorkingMove(t *testing.T) {
	s := newNoteServer(t)
	s.report("moved")
	_, _, err := s.store.AdmitSessionThreadAs("moving", "admin", restjobs.Request{Repository: "moved", Task: "Write"})
	s.check(err)
	s.check(s.store.CreateNotebook(t.Context(), "moved", "Moved"))
	for _, state := range []string{"copying", "frozen"} {
		_, err := s.db.Exec("UPDATE factory_notebook_homes SET home='worker',state=$1 WHERE notebook='moved'", state)
		s.check(err)
		if workingClaim(s.handler, state, "east", "boot").Code != 204 || claimFolderJob(s.handler, "old-"+state).Code != 204 {
			t.Fatal(state)
		}
	}
	_, err = s.db.Exec("UPDATE factory_notebook_homes SET home='database',state='ready' WHERE notebook='moved'")
	s.check(err)
	if w := workingClaim(s.handler, "ready", "east", "boot"); w.Code != 200 || !strings.Contains(w.Body.String(), `"working_notes":true`) {
		t.Fatal(w.Code)
	}
}

// A run queued before a move must not start in the old folder.
func TestPostgresNoRunStartsInTheOldFolder(t *testing.T) {
	s := newNoteServer(t)
	s.report("plan", "garden", "moved")
	if created := principalRequest(s.handler, "POST", "/v1/threads", `{"repository":"moved","task":"Draft"}`, namedPrincipalToken("admin")); created.Code >= 300 {
		t.Fatalf("a run before the move = %d %s", created.Code, created.Body)
	}
	s.check(s.store.CreateNotebook(t.Context(), "moved", "Moved"))
	if claim := claimFolderJob(s.handler, "claim-one"); claim.Code != http.StatusNoContent {
		t.Fatalf("claim after the move = %d %s", claim.Code, claim.Body)
	}
	_, err := s.db.Exec(`UPDATE factory_notebook_homes SET home='worker' WHERE notebook='moved'`)
	s.check(err)
	if claim := claimFolderJob(s.handler, "claim-two"); claim.Code != http.StatusOK {
		t.Fatalf("claim of a Worker's notebook = %d %s", claim.Code, claim.Body)
	}
}

func TestPostgresOpenEditorStopsWhenNotebookMoves(t *testing.T) {
	store, db := newPostgresAPIDatabase(t, 4, restjobs.Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 1024})
	x := newLiveHarness(t, "abc")
	x.handler.keepNotebooksIn(store)
	x.handler.pages = x.pages
	open := x.open("admin")
	x.mustStep("admin", open, 0, "first", `[3,[0,"d"]]`)
	if err := store.CreateNotebook(t.Context(), "plan", "Plan"); err != nil {
		t.Fatal(err)
	}
	x.handler.pages = x.handler.backend
	if _, err := x.handler.pages.Save(t.Context(), "plan", "pages/welcome.md", "abc", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE factory_notebook_homes SET home='worker',state='frozen' WHERE notebook='plan'`); err != nil {
		t.Fatal(err)
	}
	if status, data := x.step("admin", open, 1, "late", `[4,[0,"e"]]`); status != 409 {
		t.Errorf("typing while frozen: %d %s", status, data)
	}
	if _, err := x.handler.live.ensure(t.Context(), x.handler.pages, "plan", "pages/welcome.md"); !refusedAs(err, "notebook_busy") {
		t.Errorf("reusing the frozen session: %v", err)
	}
	if _, err := db.Exec(`UPDATE factory_notebook_homes SET home='database',state='ready' WHERE notebook='plan'`); err != nil {
		t.Fatal(err)
	}
	live := x.handler.live.lookup("plan", "pages/welcome.md")
	if _, err := x.handler.checkpointLive(t.Context(), live, false); !refusedAs(err, "not_available") {
		t.Errorf("delayed save after the switch: %v", err)
	}
	if _, text, err := store.ReadNote(t.Context(), "plan", "pages/welcome.md"); err != nil || text != "abc" {
		t.Errorf("database page after the delayed save: %q, %v", text, err)
	}
}

func TestPostgresConnectedAgentCreatesDatabasePage(t *testing.T) {
	s := newNoteServer(t)
	x := newLiveHarness(t, "")
	x.handler.keepNotebooksIn(s.store)
	if status, data := x.sendAgent("PUT", agentPagePath, pageBody("# Tools\n", "")); status != 200 {
		t.Errorf("agent create: %d %s", status, data)
	}
	s.saved(welcomePath, "# Tools\n")
}

func TestPostgresANotebookBeingCopiedIsReadOnly(t *testing.T) {
	s := newNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("half a copy", ""))
	for _, state := range []string{"copying", "frozen"} {
		_, err := s.db.Exec(`UPDATE factory_notebook_homes SET home='worker',state=$1 WHERE notebook='plan'`, state)
		s.check(err)
		if body := s.want(200, "", "GET", planPage, ""); !strings.Contains(body, "Old folder") {
			t.Errorf("read while %s = %s", state, body)
		}
		names, err := s.handler.claimableFolderNames(t.Context())
		s.check(err)
		if s.handler.repositoryAllowed("plan") || slices.Contains(names, "plan") || s.handler.assignmentAllowed("plan") {
			t.Errorf("an agent may write while %s", state)
		}
		s.want(200, "", "GET", planPages+"?links=true", "")
		asked := len(s.worker.asked("plan"))
		if asked != 2 {
			t.Errorf("reads while %s: %q", state, s.worker.asked("plan"))
		}
		s.want(409, "notebook_busy", "PUT", planPage, saveBody("late", textHash("# Old folder\n")))
		s.want(409, "notebook_busy", "PUT", planPages+"/new.md", saveBody("late", ""))
		s.want(409, "notebook_busy", "POST", planPage+"/history/"+strings.Repeat("a", 40)+"/restore", `{"base_hash":"`+textHash("x")+`"}`)
		for _, kind := range []string{"add_picture", "add_source", "keep", "discard", "restore_before", "tick_line", "one of a later version"} {
			if _, err := s.handler.backend.callNotebook(t.Context(), kind, "plan", map[string]string{}); !refusedAs(err, "notebook_busy") {
				t.Errorf("%s while %s: %v", kind, state, err)
			}
		}
		if got := len(s.worker.asked("plan")); got != asked {
			t.Errorf("a change while %s reached the Worker: %q", state, s.worker.asked("plan"))
		}
		if body := s.want(200, "", "GET", "/v1/folder/notebooks", ""); strings.Count(body, `"plan"`) != 1 || !strings.Contains(body, "Folder of plan") {
			t.Errorf("notebooks while %s = %s", state, body)
		}
		s.worker.mu.Lock()
		s.worker.calls = nil
		s.worker.mu.Unlock()
	}
	// It moved between the question where it is and the save.
	if _, err := (databasePages{s.store}).callNotebook(t.Context(), "read_page", "plan", map[string]string{"path": "pages/a.md"}); !refusedAs(err, "notebook_busy") {
		t.Errorf("a notebook that left the database: %v", err)
	}
}

// Without the database nobody knows where a notebook is. No folder stands in, and no one reads what PostgreSQL said.
func TestPostgresAFailedDatabaseIsNeverAFolder(t *testing.T) {
	s := newNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("start", ""))
	_, err := s.db.Exec(`ALTER TABLE factory_notebook_homes RENAME TO away`)
	s.check(err)
	for _, page := range []string{planPage, "/v1/folder/notebooks/garden/pages/a.md"} {
		for _, body := range []string{
			s.want(500, "notebook_failed", "GET", page, ""),
			s.want(500, "notebook_failed", "PUT", page, saveBody("late", textHash("start"))),
			s.want(500, "notebook_failed", "GET", page+"/history", ""),
			s.want(500, "notebook_failed", "GET", page+"/live", ""),
			s.want(500, "notebook_failed", "GET", "/v1/folder/notebooks/search?q=old", ""),
		} {
			if strings.Contains(body, "factory_notebook_homes") || strings.Contains(body, "SQLSTATE") {
				t.Errorf("a person reads %s", body)
			}
		}
	}
	s.want(503, "folder_unavailable", "GET", "/v1/folder/notebooks", "")
	if names, err := s.handler.claimableFolderNames(t.Context()); err == nil || s.handler.repositoryAllowed("garden") || len(names) > 0 {
		t.Error("an agent may work in a folder that may be an old one")
	}
	if _, complete := s.handler.knownProjects(); complete {
		t.Error("the list of projects reads as complete")
	}
	s.noWorker()
	if calls := s.worker.asked("garden"); len(calls) > 0 {
		t.Errorf("the Worker was asked %q", calls)
	}
	_, err = s.db.Exec(`ALTER TABLE away RENAME TO factory_notebook_homes`)
	s.check(err)
	s.want(200, "", "GET", planPage, "")
	s.want(200, "", "GET", "/v1/folder/notebooks/garden/pages/a.md", "")
}

func TestPostgresNoteFailuresHaveWordsForPeople(t *testing.T) {
	if err := noteFailure(t.Context(), errors.New("dial tcp 10.0.0.1: refused")); !refusedAs(err, "") {
		t.Errorf("an unknown failure = %v", err)
	}
	if err := noteFailure(t.Context(), context.DeadlineExceeded); !refusedAs(err, "timeout") {
		t.Errorf("a slow database = %v", err)
	}
	ended, end := context.WithCancel(t.Context())
	end()
	if err := noteFailure(ended, errors.New("canceled")); !errors.Is(err, context.Canceled) {
		t.Errorf("a request that ended = %v", err)
	}
}

func (s *noteServer) search(q string) projectsfolder.PageSearch {
	s.t.Helper()
	var found projectsfolder.PageSearch
	s.check(json.Unmarshal([]byte(s.want(200, "", "GET", "/v1/folder/notebooks/search?q="+q, "")), &found))
	return found
}

func TestPostgresSearchBothHomes(t *testing.T) {
	s := newNoteServer(t)
	s.check(s.store.CreateNotebook(t.Context(), limitedNotebook, "Moved"))
	s.report("plan", openNotebook, limitedNotebook)
	s.want(200, "", "PUT", planPage, saveBody("# Paint", ""))
	for _, old := range []bool{false, true} {
		s.worker.mu.Lock()
		s.worker.old = old
		s.worker.mu.Unlock()
		found := s.search("paint")
		if len(found.Results) != 2 || found.Results[0].Notebook != "plan" || found.Results[1].Notebook != openNotebook || found.Truncated != old {
			t.Errorf("old %v: search = %+v", old, found)
		}
	}
	// An equal match on the Worker is newer than the one in the database, so the order does not follow the home.
	s.want(200, "", "PUT", "/v1/folder/notebooks/plan/pages/body.md", saveBody("Some paint", ""))
	if _, err := s.db.Exec(`UPDATE factory_note_versions SET created_us=-62135596800000001 WHERE path='pages/body.md'`); err != nil {
		t.Fatal(err)
	}
	if found := s.search("paint"); len(found.Results) != 3 || found.Results[1].Notebook != openNotebook || found.Results[2].File != "body.md" {
		t.Errorf("newest first across homes: %+v", found)
	}
	body, _, err := s.store.ReadNote(t.Context(), "plan", "pages/body.md")
	s.check(err)
	s.check(s.store.RemoveNote(t.Context(), body.NoteRef, body.Hash, restjobs.NoteChange{Actor: projectsfolder.ActorYou}))
	s.report("plan", limitedNotebook)
	s.rename("a.md", "new.md")
	if got := s.search("paint"); len(got.Results) != 1 || got.Results[0].File != "new.md" || got.Truncated {
		t.Fatalf("rename: %+v", got)
	}
	note, _, err := s.store.ReadNote(t.Context(), "plan", "pages/new.md")
	s.check(err)
	s.check(s.store.RemoveNote(t.Context(), note.NoteRef, note.Hash, restjobs.NoteChange{Actor: projectsfolder.ActorYou}))
	if got := s.search("paint"); len(got.Results) != 0 || got.Truncated {
		t.Fatal(got)
	}
}

// The whole way of a new notebook with its Worker gone: made, written, found and read again after a restart.
func TestPostgresANewNotebookWithoutAWorker(t *testing.T) {
	s := newNoteServer(t)
	s.handler = newPostgresRemoteWorkerHandler(t, s.store)
	made := func() string {
		var notebook notebookSummary
		s.check(json.Unmarshal([]byte(s.want(201, "", "POST", "/v1/folder/notebooks", `{"title":"Plan"}`)), &notebook))
		return notebook.Name
	}
	names := make(chan string, 2)
	for range 2 {
		go func() { names <- made() }()
	}
	name, other := <-names, <-names
	if name == other || name == "plan" || other == "plan" {
		t.Fatalf("names = %q %q", name, other)
	}
	page := "/v1/folder/notebooks/" + name + "/pages/Seeds.md"
	s.want(200, "", "PUT", page, saveBody("# Seeds\n\nTomatoes and basil.\n", ""))
	s.want(200, "", "GET", page+"/live", "")
	if found := s.search("basil"); len(found.Results) != 1 || found.Results[0].Notebook != name || found.Truncated {
		t.Errorf("found %+v", found)
	}
	s.want(200, "", "GET", "/v1/folder/notebooks/"+name+"/download/Seeds.docx", "")
	s.want(200, "", "GET", "/v1/folder/notebooks/"+name+"/download", "")
	s.handler = newPostgresRemoteWorkerHandler(t, s.store)
	if body := s.want(200, "", "GET", page, ""); !strings.Contains(body, "Tomatoes and basil.") {
		t.Errorf("after a restart: %s", body)
	}
	if body := s.want(200, "", "GET", "/v1/folder/notebooks", ""); !strings.Contains(body, name) || !strings.Contains(body, other) {
		t.Errorf("notebooks = %s", body)
	}
	s.noWorker()
}

// The database fails in the middle of a new notebook. Nobody, also no admin, then sees a project that is not there.
func TestPostgresAFailedNotebookLeavesNothing(t *testing.T) {
	store, db := openLeakDatabaseWithSQL(t)
	w := newLeakWorldWithStore(t, store)
	w.handler.keepNotebooksIn(store.(restjobs.NoteStore))
	w.limit("alice")
	before, err := store.ProjectAccess(t.Context())
	w.check(err)
	projects := w.must(adminAsks, "GET", "/v1/project-groups", "").Body.String()
	_, err = db.Exec(`ALTER TABLE factory_notebook_homes ADD CONSTRAINT full_disk CHECK (false) NOT VALID`)
	w.check(err)
	for _, caller := range []leakCaller{bobAsks, adminAsks} {
		if answer := w.ask(caller, "POST", "/v1/folder/notebooks", `{"title":"No"}`); answer.Code < 500 {
			t.Errorf("%s: %d %s", caller, answer.Code, answer.Body)
		}
	}
	after, err := store.ProjectAccess(t.Context())
	w.check(err)
	if len(after.Projects) != len(before.Projects) || w.must(adminAsks, "GET", "/v1/project-groups", "").Body.String() != projects {
		t.Errorf("access = %+v\nwas %+v", after.Projects, before.Projects)
	}
	_, err = db.Exec(`ALTER TABLE factory_notebook_homes DROP CONSTRAINT full_disk`)
	w.check(err)
	w.opensOnlyFor(w.made(bobAsks, "Yes"), "bob", "admin")
}

func TestPostgresRemindersIncludeDatabaseNotebooks(t *testing.T) {
	s := newNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("Pay rent @2026-12-29", ""))
	if due, complete := s.handler.dueReminders(t.Context(), "2026-12-29"); !complete || len(due) != 1 || due[0].notebook != "plan" || due[0].line.Text != "Pay rent" {
		t.Errorf("due = %+v, complete %v", due, complete)
	}
	if calls := s.worker.asked("garden"); len(calls) != 1 {
		t.Errorf("the Worker was asked %q", calls)
	}
	s.noWorker()
	if body := s.want(200, "", "GET", "/v1/digest?tz=UTC&week_start=2026-12-28", ""); !strings.Contains(body, "Pay rent") {
		t.Errorf("digest = %s", body)
	}
	// A Worker that reports its folders and then says nothing does not hold up the notes of the database.
	budget := reminderPassBudget
	reminderPassBudget = 300 * time.Millisecond
	defer func() { reminderPassBudget = budget }()
	s.handler = newPostgresRemoteWorkerHandler(t, s.store)
	s.report("plan", "garden")
	notebookWorkerSync(s.handler)
	if due, complete := s.handler.dueReminders(t.Context(), "2026-12-29"); complete || len(due) != 1 {
		t.Errorf("silent Worker: due %+v, complete %v", due, complete)
	}
	s.handler.folders.now = func() time.Time { return time.Now().Add(2 * folderReportTTL) }
	if due, complete := s.handler.dueReminders(t.Context(), "2026-12-29"); complete || len(due) != 1 {
		t.Errorf("stale Worker: due %+v, complete %v", due, complete)
	}
}

// Servers without PostgreSQL ask the Worker at once, as before.
func TestNotebooksStayWithTheWorkerInMemoryAndSQLite(t *testing.T) {
	memory, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 1, MaxTaskBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	for name, manager := range map[string]restjobs.Manager{"memory": memory, "SQLite": openLeakDatabase(t)} {
		handler := newPrincipalTestHandler(t, manager)
		if _, ok := handler.backend.(workerPages); !ok || handler.notes != nil || handler.live.refuse != nil {
			t.Errorf("%s keeps notebooks in %T", name, handler.backend)
		}
	}
}

// The limited notebook moves to the database. Nobody who may not open it learns that from any answer.
func TestPostgresLimitedNotebooksOfTheDatabase(t *testing.T) {
	w := newLeakWorld(t)
	notes, ok := w.store.leakDatabase.(restjobs.NoteStore)
	if !ok {
		t.Skip("only PostgreSQL keeps notebooks")
	}
	w.addOpenWork()
	w.worker = &leakWorker{pages: map[string]string{limitedNotebook: leakText, openNotebook: "# Open\n"}}
	t.Cleanup(serveNotebookWorker(w.handler, w.worker.answer))
	w.handler.keepNotebooksIn(notes)
	w.limit("alice")
	reads := []string{"/v1/folder/notebooks", "/v1/folder/notebooks/search?q=paint", "/v1/projects", secretNotes + "/pages"}
	type key struct{ caller, call string }
	answers := func(moment string) map[key]string {
		seen := map[key]string{}
		for _, caller := range outsiders {
			for _, path := range reads {
				path = strings.ReplaceAll(path, "{notebook}", limitedNotebook)
				seen[key{caller.String(), moment + path}] = w.answer(caller, "GET", path, "", leakTarget{}.filled(), "", limitedNotebook)
			}
		}
		return seen
	}
	compare := func(moment string, before map[key]string) {
		for of, answer := range answers(moment) {
			if before[of] != answer || strings.Contains(answer, leakMarker) {
				t.Errorf("%s: %s\nwas %s", of, answer, before[of])
			}
		}
	}
	fresh := answers("fresh ")
	old := func() { w.handler.folders.now = func() time.Time { return time.Now().Add(2 * folderReportTTL) } }
	old()
	stale := answers("stale ")
	w.handler.folders.now = time.Now

	w.check(notes.CreateNotebook(t.Context(), limitedNotebook, leakMarker))
	_, err := notes.CreateNote(t.Context(), limitedNotebook, "pages/"+leakMarker+".md", leakText, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	w.check(err)
	for i := range 21 {
		_, err = notes.CreateNote(t.Context(), limitedNotebook, fmt.Sprintf("pages/hidden%d.md", i), "# Paint "+leakMarker, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
		w.check(err)
	}
	compare("fresh ", fresh)
	old()
	compare("stale ", stale)
	w.handler.folders.now = time.Now

	// The hidden matches cannot crowd out an accessible database result or change its flags.
	w.check(notes.CreateNotebook(t.Context(), openNotebook, "Open notes"))
	_, err = notes.CreateNote(t.Context(), openNotebook, "pages/visible.md", "# Paint", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	w.check(err)
	for _, caller := range outsiders {
		if !caller.dashboard {
			continue
		} // Tokens cannot use the search route.
		var found projectsfolder.PageSearch
		body := w.notebooks(caller, "/search?q=paint")
		w.check(json.Unmarshal([]byte(body), &found))
		if len(found.Results) != 1 || found.Results[0].File != "visible.md" || found.Truncated || strings.Contains(body, leakMarker) {
			t.Errorf("%s sees %s", caller, body)
		}
	}
	// Every call for the notebook reads like one for a notebook that never was.
	eachLeakCall(t, func(route route, method string, call leakCall) {
		if route.access != accessNotebook && !strings.Contains(call.path+call.body, "{notebook}") {
			return
		}
		for _, caller := range append([]leakCaller{signedOut}, outsiders...) {
			if limited, missing := w.both(caller, method, call, leakTarget{}); limited != missing {
				t.Errorf("%s %s %s: %s\nwant %s", caller, method, call.path, limited, missing)
			}
		}
	})
	for _, caller := range outsiders {
		start := func(name string) string {
			return w.ask(caller, "POST", "/v1/threads", `{"repository":"`+name+`","task":"Draft"}`).Body.String()
		}
		if limited, missing := start(limitedNotebook), start(unknownProject); limited != missing {
			t.Errorf("%s starts work: %s, want %s", caller, limited, missing)
		}
	}
	if calls := w.worker.asked(limitedNotebook); len(calls) > 0 {
		t.Errorf("the Worker was asked %q", calls)
	}
	// A new notebook is its maker's own as soon as one project is limited.
	w.opensOnlyFor(w.made(bobAsks, "Own"), "bob", "admin")
	for _, caller := range []leakCaller{{"alice", true}, {"admin", true}} {
		if body := w.must(caller, "GET", "/v1/folder/notebooks/"+limitedNotebook+"/pages/"+leakMarker+".md", "").Body.String(); !strings.Contains(body, "See ["+leakMarker) {
			t.Errorf("%s reads %s", caller, body)
		}
	}
}

// Runs are routed by project name, so a new repository must not get the name of a notebook, also while it moves.
func TestPostgresNewRepositoryAvoidsNotebookNames(t *testing.T) {
	s := newNoteServer(t)
	connected := newGitHubTestHandler(t, "")
	s.handler.gitLinks, s.handler.config.GitHubProjectsRemote = connected.gitLinks, true
	s.check(s.store.CreateNotebook(t.Context(), "moved", "Moved"))
	_, err := s.db.Exec("UPDATE factory_notebook_homes SET home='worker',state='copying' WHERE notebook='moved'")
	s.check(err)
	for _, name := range []string{"plan", "moved"} {
		taken, err := s.handler.namesForNewProject(t.Context())
		s.check(err)
		project, err := s.handler.gitLinks.add("https://gitlab.com/group/"+name, taken, s.handler.now(), func(string) error { return nil })
		s.check(err)
		if project.Alias != name+"-2" {
			t.Fatalf("a repository called %s became %s", name, project.Alias)
		}
	}
	_, err = s.db.Exec("ALTER TABLE factory_notebook_homes RENAME TO away")
	s.check(err)
	if _, err := s.handler.namesForNewProject(t.Context()); err == nil {
		t.Fatal("names were given out without knowing the notebooks")
	}
}

func TestPostgresDatabaseNotesSayWhenTheyChange(t *testing.T) {
	s := newNoteServer(t)
	_, sub := s.handler.threadEvents.subscribe(s.store)
	news := func(what string, want ...string) {
		t.Helper()
		if got := sub.takeNotes(func(string) bool { return true }); !slices.Equal(got, want) {
			t.Errorf("%s told of %q, want %q", what, got, want)
		}
	}
	made := s.want(200, "", "PUT", planPage, `{"content":"one","base_hash":""}`)
	news("a new note", "plan")
	var saved struct{ Page struct{ Hash string } }
	s.check(json.Unmarshal([]byte(made), &saved))
	s.want(200, "", "GET", planPage, "")
	news("a read")
	s.want(200, "", "PUT", planPage, `{"content":"two","base_hash":"`+saved.Page.Hash+`"}`)
	news("a save", "plan")
	s.want(409, "page_changed", "PUT", planPage, `{"content":"three","base_hash":"`+saved.Page.Hash+`"}`)
	news("a refused save")
}

// While the Workers are away, a note must not go to another notebook of the project, nor be refused for good.
func TestPostgresNoteHomeWhileAWorkerIsAway(t *testing.T) {
	s := newNoteServer(t)
	s.handler.manager = s.store
	person := s.handler.viewerOf(restserver.Principal{ID: "admin", Role: "operator"})
	project := func(name, main string, folders ...string) {
		t.Helper()
		s.check(s.store.ChangeProjectGroups(t.Context(), "admin", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
			id, err := tx.Create(ctx, name, "")
			for _, folder := range folders {
				err = errors.Join(err, tx.PlaceFolder(ctx, folder, id, folder == main))
			}
			return err
		}))
	}
	project("Away", "garden", "garden")
	project("Main away", "shed", "plan", "shed")
	s.check(s.store.CreateNotebook(t.Context(), "older", "Older"))
	s.check(s.store.CreateNotebook(t.Context(), "alone", "Alone"))
	project("Code first", "code", "code", "older", "newer")
	project("Only code away", "code-two", "code-two", "alone")
	s.report("garden", "shed", "newer")
	s.handler.folders.sync(folderSyncRequest{WorkerID: "worker-two", BootID: "boot-two", Projects: []FolderProject{
		{Name: "code", State: "ready", Versioned: true}, {Name: "code-two", State: "ready", Versioned: true},
	}})
	home := func(folder, want string, unknown bool) {
		t.Helper()
		got, err := person.noteNotebook(t.Context(), folder)
		if got != want || errors.Is(err, errProjectsUnavailable) != unknown {
			t.Errorf("%s: %q, %v", folder, got, err)
		}
	}
	home("garden", "garden", false)
	home("plan", "shed", false)
	s.handler.folders.now = func() time.Time { return time.Now().Add(2 * folderReportTTL) }
	home("garden", "", true)
	home("plan", "", true)
	home("older", "", true)
	home("alone", "alone", false)
}
