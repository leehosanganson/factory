package restapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

type workFixture struct {
	t      *testing.T
	s      *restjobs.PostgresStore
	db     *sql.DB
	h      *Handler
	a      restjobs.AttemptHandle
	thread string
}

func workingFixture(t *testing.T) *workFixture {
	s, db := newPostgresAPIDatabase(t, 4, restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 1024})
	f := &workFixture{t: t, s: s, db: db, h: newPostgresRemoteWorkerHandler(t, s)}
	f.people()
	f.check(s.CreateNotebook(t.Context(), "widget", "Widget"))
	ticket, _, err := s.AdmitSessionThreadAs("work", "alice", restjobs.Request{Repository: "widget", Task: "work"})
	f.check(err)
	f.thread = ticket.Thread.ID
	f.claim("work")
	return f
}
func (f *workFixture) people() {
	f.s.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(id string) bool { return id == "admin" }, IsEnabled: func(string) bool { return true }})
}
func (f *workFixture) claim(id string) {
	r := workingClaim(f.h, id, "worker-one", "boot-one")
	var c remoteClaimResponse
	f.check(json.Unmarshal(r.Body.Bytes(), &c))
	if c.Attempt.JobID == "" {
		f.t.Fatalf("no claim: %d", r.Code)
	}
	a := c.Attempt
	f.a = restjobs.AttemptHandle{JobID: a.JobID, Generation: a.Generation, WorkerID: a.WorkerID, BootID: a.BootID, OwnerToken: a.OwnerToken}
}
func (f *workFixture) check(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}
func (f *workFixture) request(action string, extra map[string]any) *httptest.ResponseRecorder {
	a := f.a
	p := map[string]any{"worker_id": a.WorkerID, "boot_id": a.BootID, "generation": a.Generation, "owner_token": a.OwnerToken}
	if action != "note-result" {
		p["working"] = true
	}
	for k, v := range extra {
		p[k] = v
	}
	b, err := json.Marshal(p)
	if err != nil {
		panic(err)
	}
	return remoteRequest(f.h, "/v1/worker/attempts/"+a.JobID+"/"+action, string(b), remoteTestSecret)
}
func (f *workFixture) call(action string, status int, extra map[string]any) []byte {
	f.t.Helper()
	r := f.request(action, extra)
	if r.Code != status || r.Body.Len() > 1<<20 {
		f.t.Fatalf("%s: got %d, want %d (%d bytes)", action, r.Code, status, r.Body.Len())
	}
	return r.Body.Bytes()
}
func TestPostgresWorkingNotes(t *testing.T) {
	f := workingFixture(t)
	ctx := t.Context()
	change := restjobs.NoteChange{Actor: projectsfolder.ActorYou}
	var notes []restjobs.Note
	body := strings.Repeat("x", projectsfolder.MaxPageBytes)
	for i := range 5 {
		n, err := f.s.CreateNote(ctx, "widget", fmt.Sprintf("pages/%d.md", i), body, change)
		f.check(err)
		notes = append(notes, n)
	}
	first := f.call("notes", 200, nil)
	var batch struct {
		Next  string
		Pages []struct {
			ID, Path string
			Version  int64
			Text     []byte
		}
	}
	f.check(json.Unmarshal(first, &batch))
	if batch.Next != "pages/1.md" || len(batch.Pages) != 2 || batch.Pages[0].ID != notes[0].ID || batch.Pages[0].Version != 1 {
		t.Fatal("missing snapshot metadata")
	}
	_, err := f.s.SaveNote(ctx, notes[2].NoteRef, "human", notes[2].Hash, change)
	f.check(err)
	_, err = f.s.RenameNote(ctx, notes[3].NoteRef, "pages/moved.md", change)
	f.check(err)
	f.check(f.s.RemoveNote(ctx, notes[4].NoteRef, notes[4].Hash, change))
	_, err = f.s.CreateNote(ctx, "widget", "pages/new.md", "also human", change)
	f.check(err)
	f.h = newPostgresRemoteWorkerHandler(t, f.s)
	f.people()
	if !bytes.Equal(first, f.call("notes", 200, nil)) {
		t.Fatal("different replay")
	}
	for _, start := range []int{2, 4} {
		next := batch.Next
		batch.Next = ""
		f.check(json.Unmarshal(f.call("notes", 200, map[string]any{"cursor": next}), &batch))
		if len(batch.Pages) != min(2, 5-start) {
			t.Fatal("wrong page count")
		}
		for i, p := range batch.Pages {
			if p.ID != notes[start+i].ID || p.Path != notes[start+i].Path || string(p.Text) != body {
				t.Fatal("mixed snapshot")
			}
		}
	}

	for _, bad := range []restjobs.ProposedNote{
		{ID: "missing", Operation: "remove"}, {ID: notes[0].ID, Operation: "rename", Path: "../one.md"},
		{Operation: "create", Path: "pages/NEW.md", Text: []byte(body + "x")},
		{Operation: "create", Path: "pages/0.md", Text: []byte("x")},
		{ID: notes[1].ID, Operation: "remove", Text: []byte("x")},
		{Operation: "remove", Path: "picture.png"},
	} {
		f.call("note-result", 409, map[string]any{"change": bad})
	}
	for _, c := range []restjobs.ProposedNote{
		{ID: notes[2].ID, Operation: "edit", Text: []byte("agent")},
		{ID: notes[3].ID, Operation: "rename", Path: "pages/agent.md"},
		{ID: notes[4].ID, Operation: "remove"},
		{Operation: "create", Path: "pages/new.md", Text: []byte("created")},
	} {
		f.call("note-result", 200, map[string]any{"change": c})
	}
	f.call("note-result", 200, map[string]any{"change": restjobs.ProposedNote{ID: notes[2].ID, Operation: "edit", Text: []byte("agent")}})
	f.call("note-result", 409, map[string]any{"change": restjobs.ProposedNote{ID: notes[2].ID, Operation: "edit", Text: []byte("other")}})
	f.call("note-result", 409, map[string]any{"change": restjobs.ProposedNote{ID: notes[2].ID, Operation: "remove"}})
	f.call("note-result", 409, map[string]any{"change": restjobs.ProposedNote{Operation: "create", Path: "pages/NEW.md", Text: []byte("x")}})
	final := map[string]any{"changes": 4, "files": 0}
	f.call("note-result", 409, map[string]any{"changes": 4, "files": 1})
	if _, _, err := f.s.NoteProposal(ctx, f.a.JobID, f.a.Generation); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("partial review", err)
	}
	f.h = newPostgresRemoteWorkerHandler(t, f.s)
	f.people()
	results := make(chan int, 2)
	for range 2 {
		go func() { results <- f.request("note-result", final).Code }()
	}
	for range 2 {
		if code := <-results; code != 200 {
			t.Errorf("concurrent final: %d", code)
		}
	}
	f.call("note-result", 409, map[string]any{"changes": 3, "files": 0})
	f.call("note-result", 409, map[string]any{"change": restjobs.ProposedNote{ID: notes[0].ID, Operation: "remove"}})
	rows, _, err := f.s.NoteProposal(ctx, f.a.JobID, f.a.Generation)
	f.check(err)
	if len(rows) != 4 {
		t.Fatal("unexpected changes", len(rows))
	}
	for _, r := range rows {
		if r.Operation != "create" && (r.Original.Text != body || r.Original.Version != 1) {
			t.Fatal("wrong base")
		}
		switch r.Operation {
		case "create":
			if r.Original != nil || r.Current.Text != "also human" || *r.Proposed != "created" {
				t.Fatal("creation collision")
			}
		case "edit":
			if r.Current.Text != "human" || r.Current.Version != 2 || *r.Proposed != "agent" {
				t.Fatal("edit")
			}
		case "remove":
			if r.Current != nil || r.Proposed != nil {
				t.Fatal("removal")
			}
		case "rename":
			if r.Current.Path != "pages/moved.md" || r.Path != "pages/agent.md" || *r.Proposed != body {
				t.Fatal("rename")
			}
		}
	}
	denied := f.call("notes", 404, map[string]any{"worker_id": "bad"})
	for _, wrong := range []map[string]any{{"worker_id": "other"}, {"boot_id": "other"}, {"generation": 2}, {"owner_token": strings.Repeat("b", 64)}} {
		wrong["changes"] = 4
		wrong["files"] = 0
		if !bytes.Equal(f.call("note-result", 404, wrong), denied) {
			t.Fatal("disclosed ownership")
		}
	}
	_, err = f.s.SetProjectAccess(ctx, restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"bob"}, KnownAliases: []string{"widget"}, ChangedBy: "admin"})
	f.check(err)
	if !bytes.Equal(f.call("notes", 404, nil), denied) || !bytes.Equal(f.call("note-result", 404, final), denied) {
		t.Fatal("disclosed after revocation")
	}
	f.check(f.s.RemoveProjectAccess(ctx, "widget", "admin"))
	if _, _, err = f.s.NoteProposal(ctx, f.a.JobID, f.a.Generation); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("removed project retained proposal", err)
	}
}

func TestPostgresWorkingRetry(t *testing.T) {
	f := workingFixture(t)
	ctx := t.Context()
	old := f.a
	f.call("notes", 200, nil)
	f.call("note-result", 200, map[string]any{"change": restjobs.ProposedNote{Operation: "create", Path: "pages/hello.md", Text: []byte("abandoned")}})
	f.check(f.s.FinishRemoteAttempt(old, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureStart, Checks: []restjobs.VerificationCheck{}, Limitations: []string{}}))
	f.call("note-result", 404, map[string]any{"changes": 1, "files": 0})
	_, _, _, err := f.s.AdmitThreadJobAs(f.thread, "retry", "alice", restjobs.Request{Repository: "widget", Task: "retry"})
	f.check(err)
	f.claim("retry")
	f.call("notes", 200, nil)
	f.call("note-result", 200, map[string]any{"changes": 0, "files": 0})
	rows, _, err := f.s.NoteProposal(ctx, f.a.JobID, f.a.Generation)
	f.check(err)
	if len(rows) != 0 {
		t.Fatal("inherited draft")
	}
	if _, _, err = f.s.NoteProposal(ctx, old.JobID, old.Generation); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("draft visible", err)
	}
	_, err = f.db.Exec(`DELETE FROM factory_threads WHERE id=$1`, f.thread)
	f.check(err)
	var n int
	f.check(f.db.QueryRow(`SELECT count(*) FROM factory_note_snapshots`).Scan(&n))
	if n != 0 {
		t.Fatal("ticket deletion left snapshots")
	}
}

func TestPostgresWorkingLimits(t *testing.T) {
	f := workingFixture(t)
	sqlRun := func(q string) { _, err := f.db.Exec(q); f.check(err) }
	sqlRun(`UPDATE factory_notebook_homes SET home='worker',state='copying'`)
	f.call("notes", 404, nil)
	sqlRun(`UPDATE factory_notebook_homes SET home='database',state='ready'`)
	sqlRun(`INSERT INTO factory_note_files SELECT i::text,'widget','picture',i||'.png','',1,'','ready',1,1 FROM generate_series(1,501) i`)
	f.call("notes", 413, nil)
	sqlRun(`DELETE FROM factory_note_files WHERE object_key='501'`)
	sqlRun(`INSERT INTO factory_notes SELECT i::text,'widget','pages/'||i||'.md','','',1,NULL FROM generate_series(1,201) i`)
	sqlRun(`INSERT INTO factory_note_versions SELECT id,1,path,'x',1,'','create','you','','','',0,1 FROM factory_notes`)
	f.call("notes", 413, nil)
	sqlRun(`UPDATE factory_notes SET deleted_us=1 WHERE id='201'`)
	var batch WorkerNotes
	f.check(json.Unmarshal(f.call("notes", 200, nil), &batch))
	if len(batch.Pages) != 200 || len(batch.Pictures) != 500 {
		t.Fatal("partial copy")
	}
	f.call("note-result", 409, map[string]any{"change": restjobs.ProposedNote{Operation: "create", Path: "pages/extra.md", Text: []byte("x")}})
	for _, p := range batch.Pages {
		f.call("note-result", 200, map[string]any{"change": restjobs.ProposedNote{Operation: "remove", ID: p.ID}})
	}
	f.call("note-result", 409, map[string]any{"change": restjobs.ProposedNote{Operation: "create", Path: "pages/extra.md", Text: []byte("x")}})
}

func TestPostgresWorkingPicture(t *testing.T) {
	f := workingFixture(t)
	ctx := t.Context()
	f.h.config.FileStore = filestore.NewFolder(t.TempDir())
	pic := testPicture(512<<10+1, 'a')
	key := filestore.NewKey()
	hash := fmt.Sprintf("%x", sha256.Sum256(pic))
	size := int64(len(pic))
	f.check(f.s.BeginNoteFile(ctx, restjobs.NoteFile{Key: key, Notebook: "widget", Name: "one.png", Kind: restjobs.NotePicture, Size: size, SHA256: hash}))
	f.check(f.s.PublishNoteFile(ctx, key))
	first := f.call("notes", 200, nil)
	file := map[string]any{"file": "one.png", "offset": 0}
	f.call("note-file", 404, file)
	f.check(f.h.config.FileStore.Put(ctx, key, bytes.NewReader(pic), size, hash))
	f.check(f.s.DeleteNoteFile(ctx, "widget", key))
	if !bytes.Equal(first, f.call("notes", 200, nil)) {
		t.Fatal("picture directory changed on replay")
	}
	keys, err := f.s.ExpiredNoteFiles(ctx, time.Now().Add(2*restjobs.NoteFileKeep))
	f.check(err)
	if len(keys) != 0 {
		t.Fatal("lost pinned picture")
	}
	stored := &countingFiles{Store: f.h.config.FileStore}
	f.h.config.FileStore = stored
	var got []byte
	for _, offset := range []int{0, 512 << 10} {
		file["offset"] = offset
		var piece struct{ Data []byte }
		f.check(json.Unmarshal(f.call("note-file", 200, file), &piece))
		got = append(got, piece.Data...)
	}
	if reads := stored.reads.Load(); reads != 1 || !bytes.Equal(got, pic) {
		t.Fatalf("picture changed, or was read %d times", reads)
	}
}

func TestPostgresWorkingExpired(t *testing.T) {
	f := workingFixture(t)
	f.call("notes", 200, nil)
	// Expire the locked lease during the final write, without a timing race.
	_, err := f.db.Exec(`CREATE FUNCTION expire_on_final() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
 UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp() WHERE job_id=NEW.job_id;
 RETURN NEW;
 END $$;
 CREATE TRIGGER expire_on_final AFTER UPDATE ON factory_note_snapshots FOR EACH ROW EXECUTE FUNCTION expire_on_final()`)
	f.check(err)
	f.call("note-result", 404, map[string]any{"changes": 0, "files": 0})
	if _, _, err := f.s.NoteProposal(t.Context(), f.a.JobID, f.a.Generation); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("expired final committed", err)
	}
	_, err = f.db.Exec(`UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()-interval '1 second' WHERE job_id=$1`, f.a.JobID)
	f.check(err)
	denied := f.call("notes", 404, nil)
	if !bytes.Equal(f.call("note-result", 404, map[string]any{"changes": 0, "files": 0}), denied) {
		t.Fatal("expired attempt disclosed")
	}
}

func TestPostgresWorkingGroupDeletion(t *testing.T) {
	f := workingFixture(t)
	ctx := t.Context()
	var group string
	f.check(f.s.ChangeProjectGroups(ctx, "admin", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		id, err := tx.Create(ctx, "Example", "")
		if err != nil {
			return err
		}
		group = id
		return tx.PlaceFolder(ctx, "widget", id, false)
	}))
	f.call("notes", 200, nil)
	f.call("note-result", 200, map[string]any{"changes": 0, "files": 0})
	f.check(f.s.ChangeProjectGroups(ctx, "admin", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error { return tx.Delete(ctx, group) }))
	if _, _, err := f.s.NoteProposal(ctx, f.a.JobID, f.a.Generation); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("group deletion retained proposal", err)
	}
	f.call("notes", 404, nil)
	f.call("note-result", 404, map[string]any{"changes": 0, "files": 0})
}

func (f *workFixture) race(action string, a, b map[string]any) (*httptest.ResponseRecorder, *httptest.ResponseRecorder) {
	start := make(chan struct{})
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		<-start
		first <- f.request(action, a)
	}()
	close(start)
	second := f.request(action, b)
	return <-first, second
}

func TestPostgresWorkingProjectDeletion(t *testing.T) {
	f := workingFixture(t)
	ctx := t.Context()
	for i := range 3 {
		_, err := f.s.CreateNote(ctx, "widget", fmt.Sprintf("pages/%d.md", i), strings.Repeat("x", projectsfolder.MaxPageBytes), restjobs.NoteChange{Actor: projectsfolder.ActorYou})
		f.check(err)
	}
	a, b := f.race("notes", nil, nil)
	if a.Code != 200 || b.Code != 200 || !bytes.Equal(a.Body.Bytes(), b.Body.Bytes()) {
		t.Fatalf("first copies differ: %d, %d", a.Code, b.Code)
	}
	var batch WorkerNotes
	f.check(json.Unmarshal(a.Body.Bytes(), &batch))
	if batch.Next == "" {
		t.Fatal("expected another batch")
	}
	f.check(f.s.RemoveProjectAccess(ctx, "widget", "admin"))
	f.call("notes", 404, map[string]any{"cursor": batch.Next})
	f.call("notes", 404, nil)
	f.call("note-result", 404, map[string]any{"changes": 0, "files": 0})
}

func TestPostgresWorkingRenames(t *testing.T) {
	for _, target := range []string{"pages/c.md", "pages/a.md"} {
		t.Run(target, func(t *testing.T) {
			f := workingFixture(t)
			create := func(path string) string {
				n, err := f.s.CreateNote(t.Context(), "widget", path, "x", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
				f.check(err)
				return n.ID
			}
			a, b := create("pages/a.md"), create("pages/b.md")
			f.call("notes", 200, nil)
			rename := func(id, path string) {
				f.call("note-result", 200, map[string]any{"change": restjobs.ProposedNote{Operation: "rename", ID: id, Path: path}})
			}
			path := "pages/b.md"
			if target == "pages/c.md" {
				path = "pages/B.md"
			}
			rename(a, path)
			one := map[string]any{"changes": 1, "files": 0}
			f.call("note-result", 409, one)
			rename(b, target)
			good, bad := f.race("note-result", map[string]any{"changes": 2, "files": 0}, one)
			if good.Code != 200 || bad.Code != 409 {
				t.Fatalf("concurrent counts: %d, %d", good.Code, bad.Code)
			}
			rows, _, err := f.s.NoteProposal(t.Context(), f.a.JobID, f.a.Generation)
			f.check(err)
			want := map[string]string{a: path, b: target}
			for _, row := range rows {
				if row.Path != want[row.ID] {
					t.Fatal("wrong rename target")
				}
				delete(want, row.ID)
			}
			if len(want) != 0 {
				t.Fatal("lost rename")
			}
		})
	}
}

func TestWorkingUnsupported(t *testing.T) {
	for _, s := range []any{&restjobs.SQLiteStore{}, &restjobs.LocalManager{}} {
		if _, ok := s.(workingStore); ok {
			t.Fatalf("%T unexpectedly supports working notes", s)
		}
	}
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{})
	for _, action := range []string{"notes", "note-file", "note-result"} {
		body := fmt.Sprintf(`{"worker_id":"one","boot_id":"two","generation":1,"owner_token":"%s","working":true,"file":"one.png"}`, strings.Repeat("a", 64))
		if action == "notes" {
			body = strings.Replace(body, `,"file":"one.png"`, "", 1)
		}
		if action == "note-result" {
			body = `{"changes":0,"files":0}`
		}
		res := remoteRequest(h, "/v1/worker/attempts/00000000-0000-4000-8000-000000000001/"+action, body, remoteTestSecret)
		if res.Code != 501 || !strings.Contains(res.Body.String(), "PostgreSQL") {
			t.Fatal(action, res.Code)
		}
	}
}
