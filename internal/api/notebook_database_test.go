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

// noteServer is a server on PostgreSQL with the notebook "plan".
type noteServer struct {
	t       *testing.T
	store   *restjobs.PostgresStore
	db      *sql.DB
	handler *Handler
	// worker is there only for newMixedNoteServer.
	worker *leakWorker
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
	return s
}

func (s *noteServer) check(err error) {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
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
	same("notebooks", s.want(200, "", "GET", "/v1/folder/notebooks", ""), `{"notebooks":[{"name":"plan","title":"Plan"}]}`)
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
		t.Fatal("wrong compute", code)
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
		t.Fatal("chosen compute", code)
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

// No one reads what PostgreSQL said.
func TestPostgresAFailedDatabaseSaysNothingOfItself(t *testing.T) {
	s := newNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("start", ""))
	_, err := s.db.Exec(`ALTER TABLE factory_notebook_homes RENAME TO away`)
	s.check(err)
	for _, body := range []string{
		s.want(500, "notebook_failed", "GET", planPage, ""),
		s.want(500, "notebook_failed", "PUT", planPage, saveBody("late", textHash("start"))),
		s.want(500, "notebook_failed", "GET", planPage+"/history", ""),
		s.want(500, "notebook_failed", "GET", planPage+"/live", ""),
		s.want(500, "notebook_failed", "GET", "/v1/folder/notebooks/search?q=old", ""),
	} {
		if strings.Contains(body, "factory_notebook_homes") || strings.Contains(body, "SQLSTATE") {
			t.Errorf("a person reads %s", body)
		}
	}
	s.want(503, "folder_unavailable", "GET", "/v1/folder/notebooks", "")
	if _, complete := s.handler.knownProjects(); complete {
		t.Error("the list of projects reads as complete")
	}
	_, err = s.db.Exec(`ALTER TABLE away RENAME TO factory_notebook_homes`)
	s.check(err)
	s.want(200, "", "GET", planPage, "")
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

func TestPostgresSearchFollowsTheNote(t *testing.T) {
	s := newNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("# Paint", ""))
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
	if due, _ := s.handler.dueReminders(t.Context(), "2026-12-29"); len(due) != 1 || due[0].notebook != "plan" || due[0].line.Text != "Pay rent" {
		t.Errorf("due = %+v", due)
	}
	if body := s.want(200, "", "GET", "/v1/digest?tz=UTC&week_start=2026-12-28", ""); !strings.Contains(body, "Pay rent") {
		t.Errorf("digest = %s", body)
	}
}

func TestPostgresLimitedNotebooksOfTheDatabase(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	w.writeNote(limitedNotebook, leakMarker+".md", leakText)
	for i := range 21 {
		w.writeNote(limitedNotebook, fmt.Sprintf("hidden%d.md", i), "# Paint "+leakMarker)
	}
	w.writeNote(openNotebook, "visible.md", "# Paint")
	w.limit("alice")
	// The hidden matches cannot crowd out an accessible database result or change its flags.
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
