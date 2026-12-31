package restapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type testPick struct {
	ID   string `json:"id"`
	Seen string `json:"seen"`
	Pick string `json:"pick"`
}

func (f *workFixture) picks() []testPick {
	var review struct {
		Pages []struct {
			ID, Seen string
			Choice   bool
		}
	}
	f.check(json.Unmarshal(f.review("alice", f.a.JobID, "", 200), &review))
	picks := []testPick{}
	for _, p := range review.Pages {
		pick := "keep"
		if p.Choice {
			pick = "agent"
		}
		picks = append(picks, testPick{p.ID, p.Seen, pick})
	}
	return picks
}

func (f *workFixture) decide(who, job string, picks any) *httptest.ResponseRecorder {
	return f.decideContext(context.Background(), who, job, picks)
}
func (f *workFixture) decideContext(ctx context.Context, who, job string, picks any) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]any{"decisions": picks})
	r := httptest.NewRequestWithContext(ctx, "POST", "/v1/folder/notebooks/widget/results/"+job+"/decide", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	if who == "admin" {
		f.h.ServeAsDashboardOperator(w, r)
	} else {
		f.h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: who, Role: "submitter"})
	}
	return w
}

func (f *workFixture) confirm(picks any, status int) string {
	f.t.Helper()
	w := f.decide("alice", f.a.JobID, picks)
	if w.Code != status {
		f.t.Fatalf("decide: got %d %s, want %d", w.Code, w.Body, status)
	}
	f.t.Logf("POST decide: %d %s", w.Code, w.Body)
	return w.Body.String()
}

func (f *workFixture) changes(proposals ...restjobs.ProposedNote) {
	for _, c := range proposals {
		f.call("note-result", 200, map[string]any{"change": c})
	}
	f.call("note-result", 200, map[string]any{"changes": len(proposals), "files": 0})
	f.succeed()
}

func newDecision(t *testing.T, names ...string) *workFixture {
	f := workingFixture(t)
	f.call("notes", 200, nil)
	var changes []restjobs.ProposedNote
	for _, name := range names {
		changes = append(changes, restjobs.ProposedNote{Operation: "create", Path: "pages/" + name + ".md", Text: []byte(name)})
	}
	f.changes(changes...)
	return f
}

func TestPostgresDecideReplacement(t *testing.T) {
	for _, outcome := range []string{"changed", "nothing", "failed", "stopped"} {
		t.Run(outcome, func(t *testing.T) {
			f := newDecision(t, "first")
			old := f.a
			oldPicks := f.picks()
			_, _, _, err := f.s.AdmitThreadJobAs(f.thread, "revise", "alice", restjobs.Request{Repository: "widget", Task: "revise"})
			f.check(err)
			f.claim("second")
			f.call("notes", 200, nil)
			want := "first"
			keep := old
			switch outcome {
			case "changed":
				f.changes(restjobs.ProposedNote{Operation: "create", Path: "pages/second.md", Text: []byte("second")})
				want = "second"
				keep = f.a
				f.review("alice", old.JobID, "", 404)
				if w := f.decide("alice", old.JobID, oldPicks); w.Code == 200 {
					t.Fatal("stale decision accepted")
				}
			case "nothing":
				f.changes()
			case "failed", "stopped":
				status := restjobs.StatusFailed
				failure := restjobs.FailureUnknown
				if outcome == "stopped" {
					_, err := f.s.Cancel(f.a.JobID)
					f.check(err)
					status = restjobs.StatusCanceled
					failure = ""
				}
				f.check(f.s.FinishRemoteAttempt(f.a, status, restjobs.VerificationEvidence{Failure: failure, Checks: []restjobs.VerificationCheck{}, Limitations: []string{}}))
			}
			ids, err := f.s.WaitingNotes(t.Context(), "widget")
			f.check(err)
			if len(ids) != 1 || ids[0] != keep.JobID[:8] {
				t.Fatal(ids)
			}
			f.a = keep
			f.confirm(f.picks(), 200)
			f.readSaved(want, want)
		})
	}
}

func TestPostgresDecideEmpty(t *testing.T) {
	f := newDecision(t)
	if !strings.Contains(f.confirm(f.picks(), 200), `"kept":false`) {
		t.Fatal("not discarded")
	}
}

func TestPostgresDecideInvalid(t *testing.T) {
	f := newDecision(t, "a", "b")
	p := f.picks()
	f.confirm(nil, 400)
	f.confirm(p[:1], 400)
	f.confirm([]testPick{p[0], p[0]}, 400)
	f.confirm([]map[string]string{{"text": "reject this"}}, 400)
	for _, bad := range []testPick{{"unknown", p[0].Seen, "keep"}, {p[0].ID, "", "keep"}, {p[0].ID, p[0].Seen, "agent"}} {
		f.confirm([]testPick{bad, p[1]}, 400)
	}
	p[0].Pick = "drop"
	p[1].Pick = "drop"
	if !strings.Contains(f.confirm(p, 200), `"kept":false`) {
		t.Fatal("not discarded")
	}
	ticket, err := f.s.GetThread(f.thread)
	f.check(err)
	if ticket.Thread.KeptJobID != "" {
		t.Fatal("discard finished ticket")
	}
}

func (f *workFixture) note(name, body string) restjobs.Note {
	f.t.Helper()
	n, err := f.s.CreateNote(f.t.Context(), "widget", "pages/"+name+".md", body, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	f.check(err)
	return n
}

func (f *workFixture) readSaved(name, want string) restjobs.Note {
	f.t.Helper()
	n, text, err := f.s.ReadNote(f.t.Context(), "widget", "pages/"+name+".md")
	f.check(err)
	if text != want {
		f.t.Fatalf("%s: got %.60q, want %.60q", name, text, want)
	}
	return n
}

func (f *workFixture) absent(path string) {
	f.t.Helper()
	_, _, err := f.s.ReadNote(f.t.Context(), "widget", path)
	if !errors.Is(err, projectsfolder.ErrPageNotFound) {
		f.t.Fatalf("%s: %v", path, err)
	}
}

func TestPostgresDecideChanges(t *testing.T) {
	f := workingFixture(t)
	ctx := t.Context()
	actor := restjobs.NoteChange{Actor: projectsfolder.ActorYou}
	const base = "a\nb\nc\n"
	const theirs = "a\nb\nC\n"
	apart, same, gone, moved, remove := f.note("apart", base), f.note("same", base), f.note("gone", base), f.note("moved", base), f.note("remove", base)
	left, right := f.note("left", "left"), f.note("right", "right")
	f.call("notes", 200, nil)
	_, err := f.s.SaveNote(ctx, apart.NoteRef, "A\nb\nc\n", apart.Hash, actor)
	f.check(err)
	_, err = f.s.SaveNote(ctx, same.NoteRef, "a\nb\nD\n", same.Hash, actor)
	f.check(err)
	_, err = f.s.SaveNote(ctx, remove.NoteRef, "changed", remove.Hash, actor)
	f.check(err)
	f.check(f.s.RemoveNote(ctx, gone.NoteRef, gone.Hash, actor))
	_, err = f.s.RenameNote(ctx, moved.NoteRef, "pages/elsewhere.md", actor)
	f.check(err)
	long := strings.Repeat("x", projectsfolder.MaxPageBytes)
	edit := func(n restjobs.Note) restjobs.ProposedNote {
		return restjobs.ProposedNote{ID: n.ID, Operation: "edit", Text: []byte(theirs)}
	}
	f.changes(edit(apart), edit(same), edit(gone), edit(moved), restjobs.ProposedNote{ID: remove.ID, Operation: "remove"}, restjobs.ProposedNote{ID: left.ID, Operation: "rename", Path: right.Path, Text: []byte("updated")}, restjobs.ProposedNote{ID: right.ID, Operation: "rename", Path: left.Path}, restjobs.ProposedNote{Operation: "create", Path: "pages/empty.md", Text: []byte{}}, restjobs.ProposedNote{Operation: "create", Path: "pages/long.md", Text: []byte(long)})
	p := f.picks()
	pick := func(id, action string) {
		for i := range p {
			if p[i].ID == id {
				p[i].Pick = action
				return
			}
		}
		t.Fatal(id)
	}
	pick(gone.ID, "mine")
	pick(moved.ID, "mine")
	pick(same.ID, "keep")
	f.confirm(p, 400)
	pick(same.ID, "agent")
	pick(left.ID, "drop")
	if !strings.Contains(f.confirm(p, 409), right.ID) {
		t.Fatal("missing conflict")
	}
	f.readSaved("left", "left")
	f.absent("pages/empty.md")
	pick(left.ID, "keep")
	receipt := f.confirm(p, 200)
	slices.Reverse(p)
	if f.confirm(p, 200) != receipt {
		t.Fatal("reordered retry")
	}
	f.readSaved("apart", "A\nb\nC\n")
	f.readSaved("same", theirs)
	f.readSaved("elsewhere", base)
	f.absent(gone.Path)
	f.absent(remove.Path)
	f.readSaved("empty", "")
	f.readSaved("long", long)
	if f.readSaved("left", "right").ID != right.ID || f.readSaved("right", "updated").ID != left.ID {
		t.Fatal("lost identity")
	}
	for _, n := range []restjobs.Note{apart, remove} {
		history, _, err := f.s.NoteHistory(ctx, n.NoteRef)
		f.check(err)
		if len(history) != 3 || history[0].Actor != projectsfolder.ActorFactory || history[0].RunID != f.a.JobID || n.ID == remove.ID && history[0].Kind != "remove" {
			t.Fatal(history)
		}
		credits := projectsfolder.DecodeContributors(history[0].Credits)
		job, err := f.s.Get(f.a.JobID)
		f.check(err)
		if len(credits) != 1 || credits[0].Person != "alice" || credits[0].Agent != job.ClaimedAgent {
			t.Fatal(credits)
		}
	}
	ticket, err := f.s.GetThread(f.thread)
	f.check(err)
	if ticket.Thread.KeptJobID != f.a.JobID {
		t.Fatalf("ticket not finished: %q", ticket.Thread.KeptJobID)
	}
}

func TestPostgresDecideStale(t *testing.T) {
	f := workingFixture(t)
	n := f.note("old", "first")
	f.call("notes", 200, nil)
	f.changes(restjobs.ProposedNote{Operation: "create", Path: "pages/new.md", Text: []byte("new")}, restjobs.ProposedNote{Operation: "edit", ID: n.ID, Text: []byte("second")}, restjobs.ProposedNote{Operation: "create", Path: "pages/other.md", Text: []byte("other")})
	p := f.picks()
	f.note("new", "taken")
	_, err := f.s.SaveNote(t.Context(), n.NoteRef, "third", n.Hash, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	f.check(err)
	result := f.confirm(p, 409)
	if !strings.Contains(result, n.ID) || !strings.Contains(result, "pages/new.md") {
		t.Fatal("missing affected notes")
	}
	f.confirm(f.picks(), 409)
	f.absent("pages/other.md")
	f.readSaved("new", "taken")
	f.readSaved("old", "third")
}

func TestPostgresDecideRollback(t *testing.T) {
	f := newDecision(t, "a", "b")
	p := f.picks()
	_, err := f.db.Exec(`ALTER TABLE factory_note_versions ADD CONSTRAINT fail_second CHECK (path <> 'pages/b.md')`)
	f.check(err)
	f.confirm(p, 500)
	f.absent("pages/a.md")
	f.absent("pages/b.md")
	_, err = f.db.Exec(`ALTER TABLE factory_note_versions DROP CONSTRAINT fail_second`)
	f.check(err)
	f.confirm(p, 200)
}

func TestPostgresDecideRace(t *testing.T) {
	f := newDecision(t, "a")
	p := f.picks()
	drop := slices.Clone(p)
	drop[0].Pick = "drop"
	f.h.config.DashboardOperatorID = "admin"
	c := make(chan *httptest.ResponseRecorder, 1)
	go func() { c <- f.decide("alice", f.a.JobID, p) }()
	b := f.decide("admin", f.a.JobID, drop)
	a := <-c
	if a.Code == 409 {
		a, b = b, a
		p = drop
	}
	t.Logf("Concurrent decisions: %d %s / %d %s", a.Code, a.Body, b.Code, b.Body)
	if a.Code != 200 || b.Code != 409 || !strings.Contains(b.Body.String(), strings.TrimSpace(a.Body.String())) {
		t.Fatalf("%d %s / %d %s", a.Code, a.Body, b.Code, b.Body)
	}
	f.h = newPostgresRemoteWorkerHandler(t, f.s)
	f.people()
	if !bytes.Contains(f.review("alice", f.a.JobID, "", 200), bytes.TrimSpace(a.Body.Bytes())) {
		t.Fatal("missing result on reload")
	}
	if f.confirm(p, 200) != a.Body.String() {
		t.Fatal("receipt changed")
	}
	if p[0].Pick == "drop" {
		f.absent(p[0].ID)
	} else if f.readSaved("a", "a").Version != 1 {
		t.Fatal("saved twice")
	}
}

func TestPostgresDecideAccess(t *testing.T) {
	f := newDecision(t, "a")
	p := f.picks()
	missing := f.decide("alice", unknownID, p).Body.String()
	hidden := func(who string) {
		t.Helper()
		w := f.decide(who, f.a.JobID, p)
		if w.Code != 404 || w.Body.String() != missing {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	hidden("bob")
	_, err := f.db.Exec("UPDATE factory_notebook_homes SET home='worker',state='ready'")
	f.check(err)
	hidden("alice")
	_, err = f.db.Exec("UPDATE factory_notebook_homes SET home='worker',state='copying'")
	f.check(err)
	f.confirm(p, 409)
	_, err = f.db.Exec("UPDATE factory_notebook_homes SET home='database',state='ready'")
	f.check(err)
	_, err = f.s.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"bob"}, KnownAliases: []string{"widget"}, ChangedBy: "admin"})
	f.check(err)
	hidden("alice")
	f.check(f.s.RemoveProjectAccess(t.Context(), "widget", "admin"))
	hidden("alice")
	f.absent("pages/a.md")
}

func TestPostgresDecidePictures(t *testing.T) {
	for _, taken := range []bool{false, true} {
		f := workingFixture(t)
		ctx := t.Context()
		f.h.config.FileStore = filestore.NewFolder(t.TempDir())
		n := f.note("photo", "![photo](old.png)")
		f.call("notes", 200, nil)
		data := testPicture(512, 'x')
		f.piece(200, proposedPicture("photo.png", data))
		f.piece(200, proposedPicture("unused.png", data))
		const text = "![photo](photo.png)"
		f.call("note-result", 200, map[string]any{"change": restjobs.ProposedNote{ID: n.ID, Operation: "edit", Text: []byte(text)}})
		f.call("note-result", 200, map[string]any{"changes": 1, "files": 2})
		f.succeed()
		p := f.picks()
		if taken {
			file := restjobs.NoteFile{Key: filestore.NewKey(), Notebook: "widget", Name: "photo.png", Kind: restjobs.NotePicture, Size: 512, SHA256: strings.Repeat("a", 64)}
			f.check(f.s.BeginNoteFile(ctx, file))
			f.check(f.s.PublishNoteFile(ctx, file.Key))
			if !strings.Contains(f.confirm(p, 409), n.ID) {
				t.Fatal("no picture conflict")
			}
			f.readSaved("photo", "![photo](old.png)")
			continue
		}
		f.confirm(p, 200)
		f.sweep(1)
		files, err := f.s.ReadyNoteFiles(ctx, "widget")
		f.check(err)
		if len(files) != 1 || files[0].Name != "photo.png" {
			t.Fatal(files)
		}
		f.readSaved("photo", text)
		var key string
		f.check(f.db.QueryRow("SELECT object_key FROM factory_note_version_files WHERE note_id=$1 AND version=2", n.ID).Scan(&key))
		if key != files[0].Key {
			t.Fatal("wrong picture")
		}
		got, err := readStoredFile(ctx, f.h.config.FileStore, key, 512, files[0].SHA256)
		f.check(err)
		if !bytes.Equal(got, data) {
			t.Fatal("lost picture")
		}
	}
}

func TestPostgresDecideIndex(t *testing.T) {
	f := workingFixture(t)
	f.note("target", "destination")
	f.call("notes", 200, nil)
	f.changes(restjobs.ProposedNote{Operation: "create", Path: "pages/source.md", Text: []byte("[[target]]\nPay rent @2026-12-29")})
	f.confirm(f.picks(), 200)
	links, err := f.h.backend.callNotebook(t.Context(), "page_links", "widget", map[string]string{"path": "pages/target.md"})
	f.check(err)
	if !bytes.Contains(links, []byte("source.md")) {
		t.Fatal(string(links))
	}
	due, _ := f.h.dueReminders(t.Context(), "2026-12-29")
	if len(due) != 1 || due[0].line.Text != "Pay rent" {
		t.Fatal(due)
	}
	w := httptest.NewRecorder()
	f.h.ServeAsDashboardSubmitter(w, httptest.NewRequest("GET", "/v1/folder/notebooks/search?q=rent", nil), restserver.Principal{ID: "alice", Role: "submitter"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "source.md") {
		t.Fatal(w.Code, w.Body)
	}
}

func TestPostgresDecideRestore(t *testing.T) {
	f := workingFixture(t)
	n := f.note("gone", "first")
	asset := f.h.pageAssetID("widget", "gone.md")
	f.call("notes", 200, nil)
	f.check(f.s.RemoveNote(t.Context(), n.NoteRef, n.Hash, restjobs.NoteChange{Actor: projectsfolder.ActorYou}))
	f.changes(restjobs.ProposedNote{Operation: "edit", ID: n.ID, Text: []byte("back")})
	p := f.picks()
	if p[0].Pick != "agent" {
		t.Fatal("agent needs explicit approval")
	}
	f.confirm(p, 200)
	got := f.readSaved("gone", "back")
	if got.ID != n.ID || got.Version != 3 || f.h.pageAssetID("widget", "gone.md") != asset {
		t.Fatal(got)
	}
}

func TestPostgresDecideLive(t *testing.T)       { testPendingLive(t, "edit") }
func TestPostgresDecideLiveRemove(t *testing.T) { testPendingLive(t, "remove") }
func TestPostgresDecideLiveRename(t *testing.T) { testPendingLive(t, "rename") }

func testPendingLive(t *testing.T, op string) {
	f := workingFixture(t)
	ctx := t.Context()
	n := f.note("live", "a\nb\nc")
	f.call("notes", 200, nil)
	proposal := restjobs.ProposedNote{ID: n.ID, Operation: op}
	if op == "edit" {
		proposal.Text = []byte("a\nb\nc!")
	}
	if op == "rename" {
		proposal.Path = "pages/new.md"
	}
	f.changes(proposal)
	live, opened, err := f.h.live.open(ctx, f.h.pages, "widget", liveNotePrefix+n.ID, livepage.User{ID: "alice", Kind: livepage.KindPerson}, true)
	f.check(err)
	var changes livepage.ChangeSet
	f.check(json.Unmarshal([]byte(`[[0,"?"],5]`), &changes))
	_, err = live.session.Step(livepage.StepsRequest{Epoch: opened.Epoch, ClientID: opened.You.ClientID, StepID: "a1", Changes: changes})
	f.check(err)
	if got := f.confirm(f.picks(), 409); !strings.Contains(got, "notes_changed") || !strings.Contains(got, n.ID) {
		t.Fatal(got)
	}
	f.readSaved("live", "?a\nb\nc")
	if op == "edit" {
		f.confirm(f.picks(), 200)
		if got := live.session.State().Text; got != "?a\nb\nc!" {
			t.Fatal(got)
		}
	}
}

func TestPostgresDecideLiveRacingRemove(t *testing.T) {
	for _, late := range []bool{false, true} {
		f := workingFixture(t)
		n := f.note("a", "abc")
		f.call("notes", 200, nil)
		f.changes(restjobs.ProposedNote{ID: n.ID, Operation: "remove"})
		p := f.picks()
		live, opened, err := f.h.live.open(t.Context(), f.h.pages, "widget", liveNotePrefix+n.ID, livepage.User{ID: "alice", Kind: livepage.KindPerson}, true)
		f.check(err)
		if late {
			f.confirm(p, 200)
		}
		var changes livepage.ChangeSet
		f.check(json.Unmarshal([]byte(`[[0,"?"],3]`), &changes))
		_, err = live.session.Step(livepage.StepsRequest{Epoch: opened.Epoch, ClientID: opened.You.ClientID, StepID: "racing", Changes: changes})
		if late {
			if err == nil {
				t.Error("accepted a step after removal")
			}
			continue
		}
		f.check(err)
		// A different handler cannot checkpoint this session but must see the journal.
		f.h = newPostgresRemoteWorkerHandler(t, f.s)
		f.people()
		if got := f.decide("alice", f.a.JobID, p); got.Code != 409 {
			t.Errorf("removed with a pending step: %d", got.Code)
		}
	}
}

func TestPostgresDecideReplay(t *testing.T) {
	for _, mode := range []string{"stopped", "reopened", "lost", "lostThenChanged"} {
		t.Run(mode, func(t *testing.T) {
			f := newDecision(t, "a")
			p := f.picks()
			next := func() string {
				_, run, _, err := f.s.AdmitThreadJobAs(f.thread, "later", "alice", restjobs.Request{Repository: "widget", Task: "again"})
				f.check(err)
				return run.ID
			}
			var id string
			if mode == "stopped" {
				id = next()
			}
			if strings.HasPrefix(mode, "lost") {
				_, err := f.db.Exec(`CREATE FUNCTION fail_finish() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'lost'; END $$; CREATE TRIGGER lost BEFORE UPDATE OF completed_at ON factory_threads FOR EACH ROW EXECUTE FUNCTION fail_finish()`)
				f.check(err)
			}
			first := f.confirm(p, 200)
			if strings.HasPrefix(mode, "lost") {
				_, err := f.db.Exec("DROP TRIGGER lost ON factory_threads")
				f.check(err)
				if mode == "lostThenChanged" {
					id = next()
				}
			}
			if id != "" {
				_, err := f.s.Cancel(id)
				f.check(err)
			}
			if mode == "reopened" {
				_, err := f.s.ReopenKeptThreadAs(f.thread, "alice", false, f.a.JobID)
				f.check(err)
			}
			ticket, err := f.s.GetThread(f.thread)
			f.check(err)
			if ticket.Thread.KeptJobID != "" {
				t.Fatal("expected open ticket")
			}
			f.h = newPostgresRemoteWorkerHandler(t, f.s)
			f.people()
			if got := f.confirm(p, 200); got != first {
				t.Fatal("receipt changed")
			}
			ticket, err = f.s.GetThread(f.thread)
			f.check(err)
			if (ticket.Thread.KeptJobID == f.a.JobID) != (mode == "lost") {
				t.Fatalf("unexpected ticket completion %q", ticket.Thread.KeptJobID)
			}
		})
	}
}

func TestPostgresDecideAssets(t *testing.T) {
	f := workingFixture(t)
	notes := map[string]restjobs.Note{}
	ids := map[string]string{}
	asset := func(name string) string { return f.h.pageAssetID("widget", name+".md") }
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "ordinary"} {
		notes[name] = f.note(name, name)
		ids[name] = asset(name)
		number, _ := assetNumber(ids[name])
		f.check(f.s.LinkThreadAsset(t.Context(), f.thread, restjobs.ThreadAsset{Number: number, Origin: restjobs.ThreadAssetRun, AddedBy: "pi", AddedByKind: "agent"}))
	}
	actor := restjobs.NoteChange{Actor: projectsfolder.ActorYou}
	_, err := f.s.RenameNote(t.Context(), notes["ordinary"].NoteRef, "pages/plain.md", actor)
	f.check(err)
	if asset("plain") != ids["ordinary"] {
		t.Error("ordinary rename lost asset")
	}
	f.call("notes", 200, nil)
	moves := map[string]string{"a": "b", "b": "a", "c": "d", "d": "e", "e": "c", "f": "g"}
	changes := []restjobs.ProposedNote{{ID: notes["g"].ID, Operation: "remove"}}
	for from, to := range moves {
		changes = append(changes, restjobs.ProposedNote{ID: notes[from].ID, Operation: "rename", Path: notes[to].Path})
	}
	f.changes(changes...)
	p := f.picks()
	f.confirm(p, 200)
	f.confirm(p, 200)
	for from, to := range moves {
		if asset(to) != ids[from] {
			t.Errorf("%s -> %s lost asset", from, to)
		}
	}
	links, err := f.s.ThreadAssets(t.Context(), f.thread)
	f.check(err)
	if len(links) != len(ids) {
		t.Fatalf("%d links, want %d", len(links), len(ids))
	}
	removed, _ := assetNumber(ids["g"])
	if _, err := f.s.AssetByNumber(t.Context(), removed); !errors.Is(err, restjobs.ErrNotFound) {
		t.Error("removed note is still addressable")
	}
	rows, err := f.s.AssetsByNumber(t.Context(), []int64{removed})
	f.check(err)
	if len(rows) > 0 {
		t.Error("removed note visible in links")
	}
	f.note("f", "replacement")
	if got := asset("f"); got == ids["g"] || got == ids["f"] {
		t.Error("replacement inherited links")
	}
}

func TestPostgresDecideAssetsVacant(t *testing.T) {
	f := workingFixture(t)
	n := f.note("old", "note")
	id := f.h.pageAssetID("widget", "old.md")
	// A previous server could leave a number behind at a vacant name.
	abandoned := f.h.pageAssetID("widget", "new.md")
	f.call("notes", 200, nil)
	f.changes(restjobs.ProposedNote{Operation: "rename", ID: n.ID, Path: "pages/new.md"})
	f.confirm(f.picks(), 200)
	if got := f.h.pageAssetID("widget", "new.md"); got != id || got == abandoned {
		t.Fatal(got)
	}
}

func TestPostgresDecideLegacy(t *testing.T) {
	f := workingFixture(t)
	n := f.note("old", "old")
	_, err := f.db.Exec("UPDATE factory_notes SET path='pages/con.md' WHERE id=$1", n.ID)
	f.check(err)
	f.call("notes", 200, nil)
	f.changes(restjobs.ProposedNote{ID: n.ID, Operation: "edit", Text: []byte("new")})
	f.confirm(f.picks(), 200)
	f.readSaved("con", "new")
}

type disconnectDecision struct {
	*restjobs.PostgresStore
	cancel  context.CancelFunc
	bounded bool
}

func (s *disconnectDecision) DecideProposal(ctx context.Context, name, who string, change restjobs.NoteChange, picks []restjobs.NoteDecision) (restjobs.NoteReceipt, []string, error) {
	_, s.bounded = ctx.Deadline()
	answer, stale, err := s.PostgresStore.DecideProposal(ctx, name, who, change, picks)
	s.cancel()
	return answer, stale, err
}
func TestPostgresDecideContext(t *testing.T) {
	f := workingFixture(t)
	n := f.note("a", "old")
	f.call("notes", 200, nil)
	f.changes(restjobs.ProposedNote{ID: n.ID, Operation: "edit", Text: []byte("updated")})
	p := f.picks()
	live, _, err := f.h.live.open(t.Context(), f.h.pages, "widget", liveNotePrefix+n.ID, livepage.User{ID: "alice", Kind: livepage.KindPerson}, true)
	f.check(err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &disconnectDecision{PostgresStore: f.s, cancel: cancel}
	f.h.notes = store
	if w := f.decideContext(ctx, "alice", f.a.JobID, p); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if !store.bounded {
		t.Error("decision has no deadline")
	}
	if got := live.session.State().Text; got != "updated" {
		t.Errorf("live after disconnect: %q", got)
	}
}

func TestPostgresDecidePictureScan(t *testing.T) {
	f := workingFixture(t)
	f.h.config.FileStore = filestore.NewFolder(t.TempDir())
	const body = "![a](a.png) ![b](b.png) ![c](c.png)"
	prior := f.note("prior", body)
	f.call("notes", 200, nil)
	for _, name := range []string{"a.png", "b.png", "c.png"} {
		f.piece(200, proposedPicture(name, testPicture(512, 'x')))
	}
	f.call("note-result", 200, map[string]any{"change": restjobs.ProposedNote{Operation: "create", Path: "pages/photo.md", Text: []byte(body)}})
	f.call("note-result", 200, map[string]any{"changes": 1, "files": 3})
	f.succeed()
	// Count reads of version bodies between the first and last picture becoming ready.
	_, err := f.db.Exec(`CREATE TABLE reads(n bigint);
 CREATE FUNCTION count_reads() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
   INSERT INTO reads SELECT seq_tup_read+idx_tup_fetch FROM pg_stat_xact_user_tables WHERE relid='factory_note_versions'::regclass;
   RETURN NEW;
 END $$;
 CREATE TRIGGER seen AFTER UPDATE OF state ON factory_note_files FOR EACH ROW EXECUTE FUNCTION count_reads()`)
	f.check(err)
	f.confirm(f.picks(), 200)
	var delta, count int
	f.check(f.db.QueryRow("SELECT max(n)-min(n) FROM reads").Scan(&delta))
	f.check(f.db.QueryRow("SELECT count(*) FROM factory_note_version_files WHERE note_id=$1", prior.ID).Scan(&count))
	if delta != 0 || count != 3 {
		t.Fatalf("read %d extra version rows, linked %d pictures", delta, count)
	}
}
