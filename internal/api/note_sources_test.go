package restapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func addDocument(t *testing.T, h *Handler, notebook, name string, data []byte) {
	t.Helper()
	if _, err := h.storeNoteFile(t.Context(), func(file restjobs.NoteFile) error { return h.notes.PublishNoteFile(t.Context(), file.Key) }, noteUploadID{notebook: notebook, kind: restjobs.NoteSource}, name, data); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresNoteSourcesAdmission(t *testing.T) {
	s := newNoteServer(t)
	s.handler.config.FileStore = filestore.NewFolder(t.TempDir())
	addDocument(t, s.handler, "plan", "report.txt", []byte("facts"))
	asked := 0
	ask := func(extra string) (int, string) {
		asked++
		r := httptest.NewRequest("POST", "/v1/threads", strings.NewReader(`{"repository":"plan","task":"Draft",`+extra+"}"))
		r.Header.Set("Authorization", "Bearer "+namedPrincipalToken("admin"))
		r.Header.Set("Idempotency-Key", fmt.Sprint("note-sources-ticket-", asked))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.handler.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	many := `"sources":["` + strings.Join(strings.Split(strings.Repeat("a", projectsfolder.MaxHandOffSources+1), ""), `.txt","`) + `.txt"]`
	for _, test := range []struct{ extra, says string }{
		{`"sources":["missing.txt"]`, "no longer there"},
		{`"sources":["report.txt","missing.txt"]`, "no longer there"},
		{`"sources":["report.txt","report.txt"]`, "cannot be used"},
		{`"sources":["../report.txt"]`, "cannot be used"},
		{many, "at most 10"},
		{`"web_research":true`, "not turned on"},
	} {
		if code, body := ask(test.extra); code != 400 || !strings.Contains(body, test.says) {
			t.Errorf("%s = %d %s", test.extra, code, body)
		}
	}
	offered := func(want bool) {
		t.Helper()
		if body := s.want(200, "", "GET", planSources, ""); !strings.Contains(body, fmt.Sprintf(`"web_research":%v`, want)) {
			t.Errorf("list = %s", body)
		}
	}
	// An older Worker is connected: documents wait for a newer one, and web research is not offered.
	workingClaim(s.handler, "old", "old", "boot")
	offered(false)
	if code, body := ask(`"web_research":true`); code != 400 {
		t.Errorf("research with an old Worker = %d %s", code, body)
	}
	if code, body := ask(`"sources":["report.txt"]`); code >= 300 {
		t.Fatalf("documents = %d %s", code, body)
	}
	if w := workingClaim(s.handler, "old-2", "old", "boot"); w.Code != 204 {
		t.Fatal("an old Worker got the documents", w.Code)
	}
	queued := func() restjobs.Snapshot {
		t.Helper()
		recent, err := s.store.RecentJobs(t.Context(), 10)
		s.check(err)
		for _, job := range recent.Jobs {
			if job.Status == restjobs.StatusQueued {
				full, err := s.store.Get(job.ID)
				s.check(err)
				return full
			}
		}
		t.Fatal("nothing waits")
		return restjobs.Snapshot{}
	}
	if wait := s.handler.waitingRun(queued(), ""); !strings.Contains(wait, "Update Factory's helper to use documents") {
		t.Errorf("wait = %q", wait)
	}
	if w := workingClaim(s.handler, "new", "new", "boot", "Factory-Note-Sources"); w.Code != 200 || !strings.Contains(w.Body.String(), `"sources":["report.txt"]`) {
		t.Fatal("a newer Worker did not get the documents", w.Code, w.Body)
	}
	workingClaim(s.handler, "web", "web", "boot", "Factory-Note-Sources", "Factory-Note-Research")
	offered(true)
	if code, body := ask(`"web_research":true`); code >= 300 {
		t.Fatalf("research = %d %s", code, body)
	}
	job := queued()
	if wait := s.handler.waitingRun(job, ""); wait != "" {
		t.Errorf("wait = %q with an able Worker", wait)
	}
	s.handler.harness.mu.Lock()
	delete(s.handler.harness.isolation, "web")
	s.handler.harness.mu.Unlock()
	if wait := s.handler.waitingRun(job, ""); !strings.Contains(wait, "search the web") {
		t.Errorf("wait = %q", wait)
	}
	// Only a Worker with the sandbox may take private notes, so another does not count for them.
	if _, err := s.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "plan", Limited: true, Members: []string{"alice"}, KnownAliases: []string{"plan", "widget"}, ChangedBy: "admin"}); err != nil {
		t.Fatal(err)
	}
	s.handler.harness.mu.Lock()
	s.handler.harness.isolation["web"] = workerIsolation{seen: s.handler.now(), noteResearch: true}
	s.handler.harness.mu.Unlock()
	if s.handler.noteResearchOffered("plan") != !s.handler.limitedProject("plan") {
		t.Error("a Worker without the sandbox counts for private notes")
	}
}

// A ticket with documents waits in the queue while its notes move, and then goes to a Worker that is able.
func TestPostgresNoteSourcesAfterMove(t *testing.T) {
	s := newMixedNoteServer(t)
	s.report("moved")
	job, _, err := s.store.AdmitSessionThreadAs("moving", "admin", restjobs.Request{Repository: "moved", Task: "Write", Sources: []string{"a.txt"}, WebResearch: true})
	s.check(err)
	s.check(s.store.CreateNotebook(t.Context(), "moved", "Moved"))
	if wait := s.handler.waitingRun(job.Jobs[0], ""); wait == "" {
		t.Error("it waits without a reason")
	}
	if w := workingClaim(s.handler, "half", "east", "boot", "Factory-Note-Sources"); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if wait := s.handler.waitingRun(job.Jobs[0], ""); !strings.Contains(wait, "search the web") {
		t.Errorf("wait = %q", wait)
	}
	if w := workingClaim(s.handler, "able", "west", "boot", "Factory-Note-Sources", "Factory-Note-Research"); w.Code != 200 {
		t.Fatal(w.Code)
	}
}

// The list of tickets gives the same reason as the ticket, but only to a person who may still open the notes.
func TestPostgresNoteSourcesWaitInTheList(t *testing.T) {
	s := newNoteServer(t)
	s.store.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(id string) bool { return id == "admin" }, IsEnabled: func(string) bool { return true }})
	for _, person := range []string{"alice", "admin"} {
		_, _, err := s.store.AdmitSessionThreadAs("waits-"+person, person, restjobs.Request{Repository: "plan", Task: "Write", WebResearch: true})
		s.check(err)
	}
	s.handler.config.DashboardOperatorID = "admin"
	workingClaim(s.handler, "half", "east", "boot", "Factory-Note-Sources")
	page, err := s.store.ListThreads(t.Context(), 0, 0, 10)
	s.check(err)
	waits := func(person string) (told bool) {
		for _, row := range s.handler.projectDashboardThreadSummaries(page.Threads, person) {
			told = told || strings.Contains(row.Waiting, "search the web")
		}
		return told
	}
	if !waits("alice") || !waits("admin") || waits("bob") {
		t.Errorf("told alice %v, admin %v, bob %v", waits("alice"), waits("admin"), waits("bob"))
	}
	_, err = s.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "plan", Limited: true, Members: []string{"bob"}, KnownAliases: []string{"plan", "widget"}, ChangedBy: "admin"})
	s.check(err)
	workingClaim(s.handler, "half-2", "east", "boot", "Factory-Note-Sources")
	if waits("alice") || waits("bob") {
		t.Error("the reason was given without access to the notes")
	}
}

// slowStore runs a change while the file store answers.
type slowStore struct {
	filestore.Store
	during func()
}

func (s slowStore) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if s.during != nil {
		s.during()
	}
	return s.Store.Get(ctx, key)
}

func (s slowStore) Put(ctx context.Context, key string, r io.Reader, size int64, sum string) error {
	if s.during != nil {
		s.during()
	}
	return s.Store.Put(ctx, key, r, size, sum)
}

func TestPostgresWorkingDocument(t *testing.T) {
	f := sourcesFixture(t)
	files := slowStore{Store: filestore.NewFolder(t.TempDir())}
	f.h.config.FileStore = files
	big := bytes.Repeat([]byte("0123456789abcdef"), (projectsfolder.SourceReadBytes+4096)/16)
	addDocument(t, f.h, "widget", "big.txt", big)
	addDocument(t, f.h, "widget", "other.txt", []byte("not named"))
	var got []byte
	for range 2 {
		var piece WorkerDocument
		r := f.request("note-file", map[string]any{"document": true, "file": "big.txt", "offset": len(got)})
		f.check(json.Unmarshal(r.Body.Bytes(), &piece))
		if r.Code != 200 || piece.Size != int64(len(big)) || piece.SHA256 != fmt.Sprintf("%x", sha256.Sum256(big)) {
			t.Fatal(r.Code, piece.Size)
		}
		got = append(got, piece.Data...)
	}
	if !bytes.Equal(got, big) {
		t.Fatal("wrong bytes")
	}
	for _, extra := range []map[string]any{
		{"file": "other.txt"}, {"file": "missing.txt"}, {"file": "../big.txt"}, {"offset": len(big) + 1}, {"offset": -1},
		{"working": false}, {"notebook": "widget"}, {"previous": f.a.JobID}, {"worker_id": "someone-else"}, {"owner_token": strings.Repeat("0", 64)},
	} {
		ask := map[string]any{"document": true, "file": "big.txt"}
		for key, value := range extra {
			ask[key] = value
		}
		if r := f.request("note-file", ask); r.Code != 404 || strings.Contains(r.Body.String(), ".txt") {
			t.Errorf("%v = %d %s", extra, r.Code, r.Body)
		}
	}
	// The person stops the ticket while the file store answers.
	files.during = func() { _, _ = f.s.Cancel(f.a.JobID) }
	f.h.config.FileStore = files
	f.call("note-file", 404, map[string]any{"document": true, "file": "big.txt"})
}

func TestPostgresWorkingWebPage(t *testing.T) {
	f := sourcesFixture(t)
	files := slowStore{Store: filestore.NewFolder(t.TempDir())}
	f.h.config.FileStore = files
	page := func(number int, data string) map[string]any {
		return map[string]any{"web_page": map[string]any{"number": number, "data": []byte(data)}}
	}
	for range 2 { // The second is the same call again after a lost answer.
		f.call("note-result", 200, page(1, "# Page"))
	}
	name := "web-" + f.a.JobID[:8] + "-1.md"
	kept := func() []restjobs.NoteFile {
		t.Helper()
		found, err := f.s.ReadyNoteFiles(t.Context(), "widget")
		f.check(err)
		return found
	}
	if found := kept(); len(found) != 1 || found[0].Name != name || found[0].Kind != restjobs.NoteSource {
		t.Fatal(found)
	}
	f.call("note-result", 404, page(1, "# Another page")) // A page that is there is never replaced.
	for _, bad := range []map[string]any{page(0, "x"), page(projectsfolder.MaxWebSources+1, "x"), page(2, ""), page(2, "a\x00b"), page(2, strings.Repeat("x", projectsfolder.MaxSourceChunkBytes+1))} {
		f.call("note-result", 409, bad)
	}
	both := page(2, "x")
	both["changes"] = 0
	f.call("note-result", 409, both)
	f.call("notes", 200, map[string]any{"check": true})
	files.during = func() { _, _ = f.s.Cancel(f.a.JobID) }
	f.h.config.FileStore = files
	f.call("note-result", 404, page(2, "# Late"))
	if found := kept(); len(found) != 1 {
		t.Error("a page was kept after the ticket was stopped", found)
	}
	f.call("notes", 404, map[string]any{"check": true})

	plain := workingFixture(t)
	plain.h.config.FileStore = filestore.NewFolder(t.TempDir())
	plain.call("note-result", 404, page(1, "# Nobody asked"))
	// The document is in the ticket's own notes. Only the ticket does not name it.
	addDocument(t, plain.h, "widget", "big.txt", []byte("not named"))
	plain.call("notes", 200, map[string]any{"check": true})
	plain.call("note-file", 404, map[string]any{"document": true, "file": "big.txt"})
	if _, err := plain.s.WorkingSource(t.Context(), plain.a, "big.txt"); !errors.Is(err, sql.ErrNoRows) {
		t.Error("a ticket without documents read one", err)
	}
}

func (f *workFixture) takeAwayAccess() error {
	_, err := f.s.SetProjectAccess(context.Background(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"bob"}, KnownAliases: []string{"widget"}, ChangedBy: "admin"})
	return err
}

// The check of a page and its publication are one step: what would forbid the page comes before both or after both.
func TestPostgresWorkingWebPageIsOneStep(t *testing.T) {
	page := map[string]any{"web_page": map[string]any{"number": 1, "data": []byte("# Page")}}
	for name, forbid := range map[string]func(*workFixture) error{
		"stopped":        func(f *workFixture) error { _, err := f.s.Cancel(f.a.JobID); return err },
		"access removed": (*workFixture).takeAwayAccess,
	} {
		t.Run(name+" before", func(t *testing.T) {
			f := sourcesFixture(t)
			f.h.config.FileStore = slowStore{Store: filestore.NewFolder(t.TempDir()), during: func() { f.check(forbid(f)) }}
			f.call("note-result", 404, page)
			if found, err := f.s.ReadyNoteFiles(t.Context(), "widget"); err != nil || len(found) != 0 {
				t.Error("a page was kept", found, err)
			}
		})
		t.Run(name+" between", func(t *testing.T) {
			f := sourcesFixture(t)
			f.h.config.FileStore = filestore.NewFolder(t.TempDir())
			// The publication stops in its own UPDATE, after the check, until hold ends.
			_, err := f.db.Exec(`CREATE FUNCTION hold_page() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_xact_lock(981); RETURN NEW; END $$;
CREATE TRIGGER hold_page BEFORE UPDATE ON factory_note_files FOR EACH ROW WHEN (NEW.state='ready') EXECUTE FUNCTION hold_page()`)
			f.check(err)
			hold, err := f.db.Begin()
			f.check(err)
			defer hold.Rollback()
			_, err = hold.Exec(`SELECT pg_advisory_xact_lock(981)`)
			f.check(err)
			waiting := func(want int) bool {
				var n int
				f.check(f.db.QueryRow(`SELECT count(DISTINCT pid) FROM pg_locks WHERE NOT granted AND pid IN (SELECT pid FROM pg_stat_activity WHERE datname=current_database())`).Scan(&n))
				return n >= want
			}
			until := func(done func() bool) {
				t.Helper()
				for end := time.Now().Add(8 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatal("nothing waited")
					}
				}
			}
			answer, forbidden := make(chan int, 1), make(chan error, 1)
			go func() { answer <- f.request("note-result", page).Code }()
			until(func() bool { return waiting(1) })
			go func() { forbidden <- forbid(f) }()
			until(func() bool { return len(forbidden) == 1 || waiting(2) })
			if len(forbidden) == 1 {
				t.Error("it came between the check and the publication")
			}
			f.check(hold.Commit())
			f.check(<-forbidden)
			if code := <-answer; code != 200 {
				t.Error("the page that came first was refused", code)
			}
			f.call("notes", 404, map[string]any{"check": true})
		})
	}
}

func sourcesFixture(t *testing.T) *workFixture {
	s, db := newPostgresAPIDatabase(t, 4, restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 1024})
	f := &workFixture{t: t, s: s, db: db, h: newPostgresRemoteWorkerHandler(t, s)}
	f.people()
	f.check(s.CreateNotebook(t.Context(), "widget", "Widget"))
	_, _, err := s.AdmitSessionThreadAs("work", "alice", restjobs.Request{Repository: "widget", Task: "work", Sources: []string{"big.txt", "missing.txt"}, WebResearch: true})
	f.check(err)
	r := workingClaim(f.h, "work", "worker-one", "boot-one", "Factory-Note-Sources", "Factory-Note-Research")
	var c remoteClaimResponse
	f.check(json.Unmarshal(r.Body.Bytes(), &c))
	a := c.Attempt
	f.a = restjobs.AttemptHandle{JobID: a.JobID, Generation: a.Generation, WorkerID: a.WorkerID, BootID: a.BootID, OwnerToken: a.OwnerToken}
	return f
}
