package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// Like the API working-copy fixtures, explicitly allow the alias as a test
// repository. This exercises the transfer protocol, not capability routing.
func TestPostgresWorkingRoundTrip(t *testing.T) {
	ctx := t.Context()
	s := runtimePostgresStore(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	h, err := restapi.New(s, restserver.APIKey{}, restapi.Config{MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, Ready: func() bool { return true }, ReadyError: func(context.Context) error { return nil }, RemoteWorkerAPI: &restapi.RemoteWorkerAPIConfig{Secret: []byte(folderTestSecret), Store: s}, FileStore: filestore.NewFolder(t.TempDir())})
	check(err)
	s.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(id string) bool { return id == "admin" }, IsEnabled: func(string) bool { return true }})
	check(s.CreateNotebook(ctx, "widget", "Widget"))
	person := restjobs.NoteChange{Actor: projectsfolder.ActorYou}
	note, err := s.CreateNote(ctx, "widget", "pages/start.md", "first", person)
	check(err)
	picture := []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("x", 513<<10))
	body := "![photo](photo.png)"
	for i, worker := range []string{"worker-one", "worker-two"} {
		_, _, err = s.AdmitSessionThreadAs(worker, "admin", restjobs.Request{Repository: "widget", Task: "edit"})
		check(err)
		c := notesClient(t, h)
		c.workerID = worker
		c.bootID = "boot-" + worker
		claim, err := c.claim(ctx, worker)
		check(err)
		if claim == nil {
			t.Fatal("missing test claim")
		}
		a := claim.Attempt
		result, err := c.withWorkingNotes(ctx, a, t.TempDir(), func(dir string) error {
			path := filepath.Join(dir, "pages", "start.md")
			photo := filepath.Join(dir, "pages", "photo.png")
			data, e := os.ReadFile(path)
			check(e)
			if i == 0 {
				if string(data) != "first" {
					t.Fatal("wrong initial text")
				}
				_, e = s.SaveNote(ctx, note.NoteRef, "person", note.Hash, person)
				check(e)
				check(os.WriteFile(photo, picture, 0600))
				return os.WriteFile(path, []byte(body), 0600)
			}
			if string(data) != body {
				t.Fatal("second Worker did not get saved text")
			}
			data, e = os.ReadFile(photo)
			check(e)
			if !bytes.Equal(data, picture) {
				t.Fatal("picture not copied")
			}
			check(os.Rename(path, filepath.Join(dir, "pages", "end.md")))
			return nil
		})
		check(err)
		files := result.files
		if len(files) != 2 {
			t.Fatalf("wrong changed files: %v", files)
		}
		if _, _, _, e := s.ReviewProposal(ctx, a.JobID, "widget"); e == nil {
			t.Fatal("review before finish")
		}
		check(c.finish(ctx, a, &remoteWorkerFinish{remoteWorkerAttemptRequest: liveAttemptRequest(a), Status: restjobs.StatusSucceeded, Evidence: remoteWorkerEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{restjobs.LimitationNotebookChecksSkipped}, Changes: files}}))
		notes, pics, _, err := s.ReviewProposal(ctx, a.JobID, "widget")
		check(err)
		if len(notes) != 1 || len(pics) != 1-i {
			t.Fatal("wrong proposal")
		}
		n := notes[0]
		pick := "keep"
		if i == 0 {
			if n.Original.Text != "first" || n.Current.Text != "person" || *n.Proposed != body {
				t.Fatal("lost concurrent edit")
			}
			pick = "agent"
		} else if n.Operation != "rename" || n.Path != "pages/end.md" {
			t.Fatal("not a rename")
		}
		receipt, _, err := s.DecideProposal(ctx, "widget", "admin", restjobs.NoteChange{Actor: projectsfolder.ActorFactory, RunID: a.JobID}, []restjobs.NoteDecision{{ID: n.DecisionID(), Seen: n.Seen(), Pick: pick}})
		check(err)
		if !receipt.Done {
			t.Fatal("incomplete decision")
		}
		saved, text, e := s.ReadNote(ctx, "widget", n.Path)
		check(e)
		if saved.ID != note.ID || text != body {
			t.Fatal("wrong saved note")
		}
	}
}

func TestPostgresWorkingChanges(t *testing.T) {
	ctx := t.Context()
	s := runtimePostgresStore(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	h, err := restapi.New(s, restserver.APIKey{}, restapi.Config{MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, Ready: func() bool { return true }, ReadyError: func(context.Context) error { return nil }, RemoteWorkerAPI: &restapi.RemoteWorkerAPIConfig{Secret: []byte(folderTestSecret), Store: s}, FileStore: filestore.NewFolder(t.TempDir())})
	check(err)
	s.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(id string) bool { return id == "admin" }, IsEnabled: func(string) bool { return true }})
	check(s.CreateNotebook(ctx, "widget", "Widget"))
	_, err = s.CreateNote(ctx, "widget", "pages/start.md", "first", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	check(err)
	thread, _, err := s.AdmitSessionThreadAs("many", "admin", restjobs.Request{Repository: "widget", Task: "edit"})
	check(err)
	c := notesClient(t, h)
	claim, err := c.claim(ctx, "many")
	check(err)
	a := claim.Attempt
	result, err := c.withWorkingNotes(ctx, a, t.TempDir(), func(dir string) error {
		for i := range 55 {
			check(os.WriteFile(filepath.Join(dir, fmt.Sprintf("pages/new%d.md", i)), []byte("new"), 0600))
		}
		check(os.WriteFile(filepath.Join(dir, "pages/new.png"), []byte("\x89PNG\r\n\x1a\n1234"), 0600))
		return os.Rename(filepath.Join(dir, "pages/start.md"), filepath.Join(dir, "pages/end.md"))
	})
	check(err)
	out := &remoteWorkerFinish{remoteWorkerAttemptRequest: liveAttemptRequest(a), Status: restjobs.StatusSucceeded, Evidence: remoteWorkerEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{restjobs.LimitationNotebookChecksSkipped}}}
	for range 2 {
		check(c.finish(ctx, a, out))
	}
	job, err := s.Get(a.JobID)
	check(err)
	if job.Verification == nil || len(job.Verification.Changes) != 58 || !slices.Equal(job.Verification.Changes, result.files) || job.Verification.ChangesTruncated {
		t.Fatal("incomplete evidence")
	}
	_, _, _, err = s.AdmitThreadJobAs(thread.Thread.ID, "again", "admin", restjobs.Request{Repository: "widget", Task: "try again"})
	check(err)
	c = notesClient(t, h)
	next, err := c.claim(ctx, "again")
	check(err)
	if next == nil {
		t.Fatal("no follow-up claim")
	}
	next.noteClient = c
	dir := t.TempDir()
	missing, err := next.previousNotes(ctx, dir, a.JobID)
	check(err)
	if missing {
		t.Fatal("missing prior proposal")
	}
	for path, want := range map[string]string{"before/pages/start.md": "first", "after/pages/end.md": "first", "after/pages/new9.md": "new", "pages/new.png": "\x89PNG\r\n\x1a\n1234"} {
		data, err := os.ReadFile(filepath.Join(dir, projectsfolder.FollowupDirName, path))
		check(err)
		if string(data) != want {
			t.Fatal(path)
		}
	}
	_, text, err := s.ReadNote(ctx, "widget", "pages/start.md")
	check(err)
	if text != "first" {
		t.Fatal("applied automatically")
	}
	_, _, receipt, err := s.ReviewProposal(ctx, a.JobID, "widget")
	check(err)
	if receipt != nil {
		t.Fatal("earlier proposal decided")
	}
	_, _, err = s.AdmitSessionThreadAs("other", "admin", restjobs.Request{Repository: "widget", Task: "other"})
	check(err)
	other, err := c.claim(ctx, "other")
	check(err)
	if other == nil {
		t.Fatal("no other claim")
	}
	other.noteClient = c
	if _, err = other.previousNotes(ctx, t.TempDir(), a.JobID); err == nil {
		t.Fatal("cross-ticket disclosure")
	}

}

func TestPostgresWorkingInterrupted(t *testing.T) {
	for _, why := range []string{"stop", "expiry", "access", "restart", "lost"} {
		t.Run(why, func(t *testing.T) {
			ctx := t.Context()
			s, expire := runtimePostgresStoreWithExpiry(t)
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			cfg := restapi.Config{MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, Ready: func() bool { return true }, ReadyError: func(context.Context) error { return nil }, RemoteWorkerAPI: &restapi.RemoteWorkerAPIConfig{Secret: []byte(folderTestSecret), Store: s}, FileStore: filestore.NewFolder(t.TempDir())}
			h, err := restapi.New(s, restserver.APIKey{}, cfg)
			check(err)
			restarted, err := restapi.New(s, restserver.APIKey{}, cfg)
			check(err)
			s.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(id string) bool { return id == "admin" }, IsEnabled: func(string) bool { return true }})
			check(s.CreateNotebook(ctx, "widget", "Widget"))
			_, err = s.CreateNote(ctx, "widget", "pages/a.md", "saved", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
			check(err)
			_, _, err = s.AdmitSessionThreadAs("work", "alice", restjobs.Request{Repository: "widget", Task: "edit"})
			check(err)
			var a remoteWorkerAttempt
			calls := 0
			var mu sync.Mutex
			c := notesClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if filepath.Base(r.URL.Path) == "note-result" {
					calls++
					if why == "lost" && (calls == 1 || calls == 5) {
						h.ServeHTTP(httptest.NewRecorder(), r)
						http.Error(w, "lost", http.StatusServiceUnavailable)
						return
					}
					if calls == 3 {
						switch why {
						case "stop":
							_, err := s.Cancel(a.JobID)
							if err != nil {
								t.Error(err)
							}
						case "expiry":
							expire(a.JobID)
						case "access":
							s.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(string) bool { return false }, IsEnabled: func(string) bool { return false }})
						case "restart":
							h = restarted
						}
					}
				}
				h.ServeHTTP(w, r)
			}))
			claim, err := c.claim(ctx, "work")
			check(err)
			if claim == nil {
				t.Fatal("missing test claim")
			}
			mu.Lock()
			a = claim.Attempt
			mu.Unlock()
			parent := t.TempDir()
			_, err = c.withWorkingNotes(ctx, a, parent, func(dir string) error {
				check(os.WriteFile(filepath.Join(dir, "pages/a.md"), []byte("![photo](photo.png)"), 0600))
				return os.WriteFile(filepath.Join(dir, "pages/photo.png"), []byte("\x89PNG\r\n\x1a\n"+strings.Repeat("x", 300<<10)), 0600)
			})
			mu.Lock()
			defer mu.Unlock()
			recovered := why == "restart" || why == "lost"
			if recovered {
				check(err)
				if calls != 6 {
					t.Fatalf("wrong retry count: %d", calls)
				}
			} else if err == nil || calls != 3 {
				t.Fatalf("expected rejection on second picture chunk, calls=%d err=%v", calls, err)
			}
			if _, _, err = s.NoteProposal(ctx, a.JobID, a.Generation); (err == nil) != recovered {
				t.Fatal("wrong proposal visibility", err)
			}
			_, text, err := s.ReadNote(ctx, "widget", "pages/a.md")
			check(err)
			if text != "saved" {
				t.Fatal("original lost")
			}
			if entries, e := os.ReadDir(parent); e != nil || len(entries) != 0 {
				t.Fatal("copy survived failure")
			}
		})
	}
}

func TestWorkingNotes(t *testing.T) {
	for _, name := range []string{"binary", "folder", "leftovers", "unchanged", "swap", "case", "empty", "large", "replace", "taken", "link", "git", "remove picture", "hard link", "unsupported", "uncertain", "limits", "broken copy", "stop", "restart", "bad version", "bad cursor"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			image := []byte("\x89PNG\r\n\x1a\n1234")
			var batch restapi.WorkerNotes
			pages, pictures := 2, 1
			if name == "limits" {
				pages, pictures = 200, 500
			}
			for i := range pages {
				batch.Pages = append(batch.Pages, restapi.WorkerPage{ID: fmt.Sprint(i), Version: 1, Path: fmt.Sprintf("pages/%03d.md", i), Text: []byte(fmt.Sprint(i))})
			}
			for i := range pictures {
				batch.Pictures = append(batch.Pictures, restapi.WorkerPicture{Picture: projectsfolder.Picture{File: fmt.Sprintf("a%d.png", i), Size: int64(len(image))}, SHA256: fmt.Sprintf("%x", sha256.Sum256(image))})
			}
			if name == "bad version" {
				batch.Pages[1].Version = 0
			}
			if name == "bad cursor" {
				batch.Next = "pages/other.md"
			}
			var changes []restjobs.ProposedNote
			if name == "case" {
				batch.Pages[0].Path = "pages/000a.md"
			}
			var mu sync.Mutex
			var final bool
			client := notesClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					restjobs.NoteResult
					Working  bool   `json:"working"`
					Notebook string `json:"notebook"`
				}
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Error(err)
					return
				}
				action := filepath.Base(r.URL.Path)
				if action != "note-result" && (!in.Working || in.Notebook != "") {
					t.Error("not a working copy")
				}
				w.Header().Set("Content-Type", "application/json")
				out := json.NewEncoder(w)
				switch action {
				case "notes":
					_ = out.Encode(batch)
				case "note-file":
					data := image
					if name == "broken copy" {
						data = image[:5]
					}
					_ = out.Encode(map[string][]byte{"data": data})
				case "note-result":
					mu.Lock()
					defer mu.Unlock()
					if in.Change != nil {
						changes = append(changes, *in.Change)
						if name == "stop" {
							cancel()
						}
						if name == "restart" {
							http.Error(w, "restart", http.StatusServiceUnavailable)
							return
						}
					} else {
						if in.Changes == nil || *in.Changes != len(changes) || in.Files == nil || *in.Files != 0 {
							t.Error("wrong counts")
						}
						final = true
					}
					_ = out.Encode(map[string]bool{"accepted": true})
				default:
					t.Error(action)
				}
			}))
			parent := t.TempDir()
			ran := false
			result, err := client.withWorkingNotes(ctx, remoteWorkerAttempt{JobID: "test"}, parent, func(dir string) error {
				ran = true
				entries, e := os.ReadDir(filepath.Join(dir, "pages"))
				if e != nil || len(entries) != pages+pictures {
					t.Fatal("partial copy")
				}
				p := func(file string) string { return filepath.Join(dir, "pages", file) }
				check := func(err error) {
					t.Helper()
					if err != nil {
						t.Fatal(err)
					}
				}
				a, b := p("000.md"), p("001.md")
				switch name {
				case "swap":
					check(os.Rename(a, p("temp")))
					check(os.Rename(b, a))
					check(os.Rename(p("temp"), b))
				case "case":
					check(os.Rename(p("000a.md"), p("000A.md")))
				case "empty":
					check(os.WriteFile(a, nil, 0600))
				case "large":
					check(os.WriteFile(a, bytes.Repeat([]byte("x"), projectsfolder.MaxPageBytes+1), 0600))
				case "replace":
					check(os.WriteFile(p("a0.png"), append(image, 'x'), 0600))
				case "taken":
					check(os.WriteFile(p("A0.png"), append(image, 'x'), 0600))
				case "remove picture":
					check(os.Remove(p("a0.png")))
				case "link", "hard link":
					outside := filepath.Join(t.TempDir(), "outside")
					check(os.WriteFile(outside, []byte("no"), 0600))
					check(os.Remove(a))
					if name == "link" {
						check(os.Symlink(outside, a))
					} else {
						check(os.Link(outside, a))
					}
				case "binary":
					check(os.WriteFile(a, []byte{0}, 0600))
				case "folder":
					check(os.Rename(p(""), filepath.Join(dir, "old")))
					check(os.Mkdir(p(""), 0700))
				case "leftovers":
					check(os.WriteFile(a, []byte("ok"), 0600))
					check(os.Symlink(a, p("extra.md")))
					check(os.Mkdir(p("folder"), 0700))
					check(os.WriteFile(filepath.Join(dir, "README.txt"), nil, 0600))
					for i := range 80 {
						check(os.WriteFile(p(fmt.Sprintf("long\nfile%03d.txt", i)), nil, 0600))
					}
				case "unsupported":
					check(os.Rename(a, p("a.txt")))
				case "git":
					check(exec.Command("git", "-C", dir, "init", "-q").Run())
					check(os.WriteFile(a, []byte("edit"), 0600))
					check(exec.Command("git", "-C", dir, "add", ".").Run())
				case "uncertain":
					check(os.Remove(a))
					check(os.WriteFile(p("new.md"), []byte("0"), 0600))
				case "restart", "stop":
					check(os.Remove(a))
					check(os.Remove(b))
				}
				return nil
			})
			mu.Lock()
			defer mu.Unlock()
			if entries, e := os.ReadDir(parent); e != nil || len(entries) != 0 {
				t.Fatal("copy left on disk")
			}
			var want []string
			switch name {
			case "broken copy", "bad version", "bad cursor":
				if ran {
					t.Fatal("ran on incomplete copy")
				}
				fallthrough
			case "large", "binary", "link", "hard link":
				if ran && (err == nil || !strings.Contains(err.Error(), "000.md")) {
					t.Fatalf("missing unsafe note: %v", err)
				}
				fallthrough
			case "folder":
				if len(changes) != 0 {
					t.Fatal("partial hand-in")
				}
				fallthrough
			case "restart", "stop":
				if err == nil || final {
					t.Fatal("expected failure before counts")
				}
				return
			case "leftovers":
				want = []string{"edit:0:"}
			case "swap":
				want = []string{"rename:0:pages/001.md", "rename:1:pages/000.md"}
			case "case":
				want = []string{"rename:0:pages/000A.md"}
			case "empty", "git":
				want = []string{"edit:0:"}
			case "uncertain":
				want = []string{"create::pages/new.md", "remove:0:"}
			}
			if err != nil || !final || !ran {
				t.Fatalf("not completed: %v", err)
			}
			files := result.files
			warning := result.warning(client, remoteWorkerClaim{})
			switch name {
			case "leftovers":
				if strings.Contains(warning, "\n") || !strings.HasSuffix(warning, "...") || !strings.Contains(warning, "README.txt, extra.md, folder") {
					t.Error(warning)
				}
			case "unsupported", "replace", "taken", "remove picture":
				if warning == "" {
					t.Error("no warning")
				}
			}
			var got []string
			for _, c := range changes {
				got = append(got, c.Operation+":"+c.ID+":"+c.Path)
				if name == "empty" && (c.Text == nil || len(c.Text) != 0) {
					t.Error("not an empty edit")
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("got %v want %v", got, want)
			}
			if name == "case" && (len(files) != 2 || files[0].Path != "pages/000A.md" || files[1].Path != "pages/000a.md") {
				t.Errorf("rename evidence %v", files)
			}
		})
	}
}
