package restapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func (f *workFixture) review(who, job, suffix string, status int) []byte {
	f.t.Helper()
	r := httptest.NewRequest("GET", "/v1/folder/notebooks/widget/results/"+job+suffix, nil)
	w := httptest.NewRecorder()
	f.h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: who, Role: "submitter"})
	if w.Code != status {
		f.t.Fatalf("review %s: got %d %.200s, want %d", suffix, w.Code, w.Body, status)
	}
	return w.Body.Bytes()
}

func (f *workFixture) succeed() {
	f.check(f.s.FinishRemoteAttempt(f.a, restjobs.StatusSucceeded, restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{}}))
}

func TestPostgresReviewPicture(t *testing.T) {
	f := workingFixture(t)
	ctx := t.Context()
	n, err := f.s.CreateNote(ctx, "widget", "pages/photo.md", "![photo](old.png)", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	f.check(err)
	files := filestore.NewFolder(t.TempDir())
	f.h.config.FileStore = files
	old := testPicture(512, 'x')
	key := filestore.NewKey()
	sum := fmt.Sprintf("%x", sha256.Sum256(old))
	f.check(f.s.BeginNoteFile(ctx, restjobs.NoteFile{Key: key, Notebook: "widget", Name: "old.png", Kind: restjobs.NotePicture, Size: 512, SHA256: sum}))
	f.check(files.Put(ctx, key, bytes.NewReader(old), 512, sum))
	f.check(f.s.PublishNoteFile(ctx, key))
	f.call("notes", 200, nil)
	b := testPicture(512, 'a')
	f.piece(200, proposedPicture("new.png", b))
	f.call("note-result", 200, map[string]any{"change": restjobs.ProposedNote{ID: n.ID, Operation: "edit", Text: []byte("![photo](new.png)")}})
	f.call("note-result", 200, map[string]any{"changes": 1, "files": 1})
	f.succeed()
	f.h = newPostgresRemoteWorkerHandler(t, f.s)
	f.people()
	f.h.config.FileStore = files
	id := f.a.JobID
	const after = "/pictures/after/new.png"
	want := f.review("alice", unknownID, "", 404)
	checkHidden := func(who string) {
		t.Helper()
		for _, suffix := range []string{"", after} {
			if !bytes.Equal(f.review(who, id, suffix, 404), want) {
				t.Fatal("different denial")
			}
		}
	}
	checkHidden("bob")
	review := f.review("alice", id, "", 200)
	t.Logf("GET result: %s", review)
	if !bytes.Contains(review, []byte(`"pictures":[{"file":"new.png","size":512}]`)) || !bytes.Contains(review, []byte(`"combined":"![photo](new.png)"`)) || bytes.Contains(review, []byte(`"key"`)) {
		t.Fatal("picture list or link")
	}
	if !bytes.Equal(f.review("alice", id, after, 200), b) {
		t.Fatal("wrong bytes")
	}
	for _, side := range []string{"before", "after"} {
		if !bytes.Equal(f.review("alice", id, "/pictures/"+side+"/old.png", 200), old) {
			t.Fatal(side)
		}
	}
	f.review("alice", id, "/pictures/before/new.png", 404)
	f.review("alice", id, "/pictures/after/other.png", 404)
	f.h.config.FileStore = filestore.NewFolder(t.TempDir())
	f.review("alice", id, after, 503)
	f.h.config.FileStore = files
	_, err = f.db.Exec("UPDATE factory_notebook_homes SET home='worker',state='copying'")
	f.check(err)
	f.review("alice", id, "", 409)
	f.review("alice", id, after, 409)
	_, err = f.db.Exec("UPDATE factory_notebook_homes SET home='database',state='ready'")
	f.check(err)
	_, err = f.s.SetProjectAccess(ctx, restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"bob"}, KnownAliases: []string{"widget"}, ChangedBy: "admin"})
	f.check(err)
	checkHidden("alice")
	f.check(f.s.RemoveProjectAccess(ctx, "widget", "admin"))
	checkHidden("alice")
}

func TestPostgresReviewEmpty(t *testing.T) {
	for _, complete := range []bool{true, false} {
		f := workingFixture(t)
		if complete {
			f.call("notes", 200, nil)
			f.finishPictures(200, 0)
		}
		f.review("alice", f.a.JobID, "", 404)
		f.succeed()
		if !complete {
			f.review("alice", f.a.JobID, "", 404)
			continue
		}
		b := f.review("alice", f.a.JobID, "", 200)
		if !bytes.Contains(b, []byte(`"pages":[]`)) || !bytes.Contains(b, []byte(`"pictures":[]`)) {
			t.Fatalf("empty: %s", b)
		}
	}
}

func TestPostgresReviewChanges(t *testing.T) {
	f := workingFixture(t)
	ctx := t.Context()
	actor := restjobs.NoteChange{Actor: projectsfolder.ActorYou}
	const base = "a\nb\nc\n"
	const mine = "A\nb\nc\n"
	const theirs = "a\nb\nC\n"
	cases := []struct {
		name, op, human, proposed, target, status, combined string
		choice                                              bool
	}{
		{"apart", "edit", mine, theirs, "apart", "changed", "A\nb\nC\n", false},
		{"same", "edit", "a\nb\nD\n", theirs, "same", "changed", "", true},
		{"gone", "edit", "remove", theirs, "gone", "changed", "", true},
		{"moved", "edit", "rename", theirs, "moved", "changed", "", true},
		{"delete", "remove", mine, "", "delete", "removed", "", true},
		{"blocked", "rename", "", "", "occupied", "renamed", "", true},
		{"left", "rename", "", "", "right", "renamed", base, false},
		{"right", "rename", "", "", "left", "renamed", base, false},
		{"taken", "create", mine, "new", "taken", "added", "", true},
		{"empty", "create", "", "", "empty", "added", "", false},
		{"long", "edit", "", strings.Repeat("w", projectsfolder.MaxPageBytes), "long", "changed", strings.Repeat("w", projectsfolder.MaxPageBytes), false},
	}
	path := func(name string) string { return "pages/" + name + ".md" }
	notes := map[string]restjobs.Note{}
	for _, c := range cases {
		if c.op != "create" {
			n, err := f.s.CreateNote(ctx, "widget", path(c.name), base, actor)
			f.check(err)
			notes[c.name] = n
		}
	}
	f.call("notes", 200, nil)
	_, err := f.s.CreateNote(ctx, "widget", path("occupied"), mine, actor)
	f.check(err)
	for _, c := range cases {
		n := notes[c.name]
		var err error
		switch c.human {
		case "remove":
			err = f.s.RemoveNote(ctx, n.NoteRef, n.Hash, actor)
		case "rename":
			_, err = f.s.RenameNote(ctx, n.NoteRef, path("elsewhere"), actor)
		case "":
		default:
			if c.op == "create" {
				_, err = f.s.CreateNote(ctx, "widget", path(c.name), c.human, actor)
			} else {
				_, err = f.s.SaveNote(ctx, n.NoteRef, c.human, n.Hash, actor)
			}
		}
		f.check(err)
		change := restjobs.ProposedNote{ID: n.ID, Operation: c.op}
		if c.op == "create" || c.op == "rename" {
			change.Path = path(c.target)
		}
		if c.op == "edit" || c.op == "create" {
			change.Text = []byte(c.proposed)
		}
		f.call("note-result", 200, map[string]any{"change": change})
	}
	f.call("note-result", 200, map[string]any{"changes": len(cases), "files": 0})
	f.succeed()
	var review struct {
		Pages []struct {
			Path, Status                string
			Original, Current, Occupied *restjobs.NoteContent
			Proposed, Combined          *string
			Choice                      bool
		}
	}
	f.check(json.Unmarshal(f.review("alice", f.a.JobID, "", 200), &review))
	if len(review.Pages) != len(cases) {
		t.Fatal(len(review.Pages))
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, p := range review.Pages {
				if p.Path != path(c.target) {
					continue
				}
				if c.name == "blocked" && (p.Occupied == nil || p.Occupied.Text != mine) {
					t.Fatal("missing occupant")
				}
				if p.Status != c.status || p.Choice != c.choice || c.choice != (p.Combined == nil) || !c.choice && *p.Combined != c.combined {
					t.Fatalf("status %s choice %v", p.Status, p.Choice)
				}
				if c.op == "create" {
					if p.Original != nil {
						t.Fatal("creation has original")
					}
				} else if p.Original == nil || p.Original.Path != path(c.name) || p.Original.Text != base || p.Original.ID != notes[c.name].ID || p.Original.Version != 1 {
					t.Fatal("wrong original")
				}
				if c.op == "remove" {
					if p.Proposed != nil {
						t.Fatal("removal has text")
					}
				} else if p.Proposed == nil || c.op != "rename" && *p.Proposed != c.proposed {
					t.Fatal("wrong proposal")
				}
				switch c.human {
				case "remove":
					if p.Current != nil {
						t.Fatal("removed")
					}
				case "rename":
					if p.Current == nil || p.Current.Path != path("elsewhere") {
						t.Fatal("renamed")
					}
				case "":
				default:
					if p.Current == nil || p.Current.Text != c.human || c.op != "create" && p.Current.Version != 2 {
						t.Fatal("wrong current")
					}
				}
				return
			}
			t.Fatal("missing page")
		})
	}
}
