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
	"github.com/leehosanganson/factory/internal/hostsandbox"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	"github.com/leehosanganson/factory/internal/sandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func (c *remoteWorkerClient) withWorkingNotes(ctx context.Context, a remoteWorkerAttempt, parent string, run func(string, *sandbox.NoteReport) error) (*workingResult, error) {
	return c.runInNotes(ctx, remoteWorkerClaim{Attempt: a}, parent, false, run)
}

// Exercise the transfer protocol even when the Worker also reports the name.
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
		result, err := c.withWorkingNotes(ctx, a, t.TempDir(), func(dir string, _ *sandbox.NoteReport) error {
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
		if _, _, _, e := s.ReviewProposal(ctx, a.JobID, "widget", "admin"); e == nil {
			t.Fatal("review before finish")
		}
		check(c.finish(ctx, a, &remoteWorkerFinish{remoteWorkerAttemptRequest: liveAttemptRequest(a), Status: restjobs.StatusSucceeded, Evidence: remoteWorkerEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{restjobs.LimitationNotebookChecksSkipped}, Changes: files}}))
		notes, pics, _, err := s.ReviewProposal(ctx, a.JobID, "widget", "admin")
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
	result, err := c.withWorkingNotes(ctx, a, t.TempDir(), func(dir string, _ *sandbox.NoteReport) error {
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
	_, _, receipt, err := s.ReviewProposal(ctx, a.JobID, "widget", "admin")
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

func TestWorkingHostRename(t *testing.T) {
	base := resolvedTempDir(t)
	host := requireHostSandbox(t, hostsandbox.Config{Home: t.TempDir(), Protected: []string{base}})
	dir := filepath.Join(base, "work")
	state := filepath.Join(base, "state")
	for _, d := range []string{dir, state} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	old := filepath.Join(dir, "old.md")
	if err := os.WriteFile(old, nil, 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(old)
	if err != nil {
		t.Fatal(err)
	}
	cmd := host.Command(t.Context(), hostsandbox.Job{WorkDir: dir, StateDir: state}, "sh", "-ec", "mv old.md new.md; touch ../outside || :")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	if _, err = os.Stat(filepath.Join(base, "outside")); !os.IsNotExist(err) {
		t.Fatal("escaped work directory")
	}
	after, err := os.Stat(filepath.Join(dir, "new.md"))
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("lost file identity")
	}
}

func TestWorkingNotesSweep(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	base, err := ServerResultsBase()
	if err != nil {
		t.Fatal(err)
	}
	lock, err := lockNativeWorker()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, workingNotesRoot, "leftover")
	if err = os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if another, e := lockNativeWorker(); e == nil {
		another.Close()
		t.Fatal("second Worker acquired the lock")
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal("lost live notes")
	}
	// As Go's module cache does.
	locked := filepath.Join(path, "locked")
	if err = os.MkdirAll(filepath.Join(locked, "inside"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(locked, 0500); err != nil {
		t.Fatal(err)
	}
	lock.Close()
	next, err := lockNativeWorker()
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("leftover not removed")
	}
}

// A renamed note goes before a new one when there is room for one only.
func TestWorkingNotesFullRename(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "pages"), 0700); err != nil {
		t.Fatal(err)
	}
	before := map[string]workingPage{}
	var report sandbox.NoteReport
	add := func(path, original string) {
		if err := os.WriteFile(filepath.Join(dir, path), []byte("text"), 0600); err != nil {
			t.Fatal(err)
		}
		report.Entries = append(report.Entries, sandbox.NoteEntry{Path: path, Original: original, Source: path})
	}
	add("pages/a-new.md", "")
	for i := range projectsfolder.MaxNotebookPages {
		path := fmt.Sprintf("pages/n%d.md", i)
		before[path] = workingPage{id: fmt.Sprint(i), text: "text"}
		if i > 0 {
			add(path, path)
		}
	}
	add("pages/z.md", "pages/n0.md")
	result, err := scanWorkingNotes(t.Context(), dir, before, nil, report)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.changes) != 1 || result.changes[0].Operation != "rename" || result.changes[0].ID != "0" || !slices.Equal(result.omitted, []string{"a-new.md"}) {
		t.Fatalf("got %+v, left out %q", result.changes, result.omitted)
	}
}

func TestPostgresWorkingRun(t *testing.T) {
	ctx := t.Context()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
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
	check(s.CreateNotebook(ctx, "journal", "Widget"))
	note, err := s.CreateNote(ctx, "journal", "pages/start.md", "first", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	check(err)
	thread, _, err := s.AdmitSessionThreadAs("first", "admin", restjobs.Request{Repository: "journal", Task: "edit", InitialCriteria: []string{"Rename the page"}})
	check(err)
	c := notesClient(t, h)
	var prior string
	for i, script := range []string{`mv pages/start.md pages/end.md; echo revised > pages/end.md; touch ignored.txt`, `test "$(cat pages/start.md)" = first; test ! -e .factory-followup; test "$(cat "$REF/after/pages/end.md")" = revised; mv pages/start.md pages/end.md; echo approved > pages/end.md`, `test "$(cat pages/end.md)" = approved; echo final > pages/end.md`} {
		key := fmt.Sprintf("run%d", i)
		if i == 1 {
			c = notesClient(t, h)
			c.workerID = "second"
			c.bootID = "other-boot"
			_, _, _, err = s.AdmitThreadJobAs(thread.Thread.ID, key, "admin", restjobs.Request{Repository: "journal", Task: "revise"})
			check(err)
		}
		if i == 2 {
			c = notesClient(t, h)
			_, err = s.FinishKeptThreadAs(thread.Thread.ID, "admin", true, prior, prior)
			check(err)
			_, err = s.ReopenKeptThreadAs(thread.Thread.ID, "admin", true, prior)
			check(err)
			_, _, _, err = s.AdmitThreadJobAs(thread.Thread.ID, key, "admin", restjobs.Request{Repository: "journal", Task: "last"})
			check(err)
		}
		claim, err := c.claim(ctx, key)
		check(err)
		if claim == nil {
			t.Fatal("missing claim")
		}
		if !claim.WorkingNotes || claim.FolderProject != nil || i == 1 && (claim.NotebookFollowup == nil || claim.NotebookFollowup.Previous != prior) {
			t.Fatal("wrong dispatch or previous proposal")
		}
		program := filepath.Join(t.TempDir(), "agent")
		check(os.WriteFile(program, []byte(`#!/bin/sh
set -eu
prompt=$(cat)
echo "$prompt" | grep -q colleague
REF=$(printf '%s' "$prompt" | awk '/Compare .*before\// {sub("/before/.*","" );sub(".*Compare ","");print;exit}')
`+script+`
id=$(printf '%s' "$prompt" | awk '/^open / {print $2;exit}')
marker=$(printf '%s' "$prompt" | awk '/^FACTORY-CRITERIA-/ {print;exit}')
printf '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done\\n%s: done\\n%s"}]}}\n' "$id" "$marker"
`), 0700))
		config := restserver.RemoteWorkerConfig{HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"pi": {Adapter: "pi", Executable: program}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "30s", HarnessOutputBytes: 8192}}
		check(runRemoteWorkerAttempt(ctx, config, c, *claim))
		parent, err := ServerResultsBase()
		check(err)
		entries, err := os.ReadDir(filepath.Join(parent, workingNotesRoot))
		check(err)
		if len(entries) != 0 {
			t.Fatal("copy left behind")
		}
		prior = claim.Job.ID
		job, err := s.Get(prior)
		check(err)
		if job.Status != restjobs.StatusSucceeded || job.Verification == nil || !strings.Contains(job.Verification.Reply, "done") {
			t.Fatalf("bad outcome %v %+v", job.Status, job.Verification)
		}
		lines, err := s.ThreadCriteria(ctx, thread.Thread.ID)
		check(err)
		if len(lines) != 1 || !lines[0].Checked || strings.Contains(job.Verification.Reply, "FACTORY-CRITERIA-") {
			t.Fatal("missing criteria or leaked report", job.Verification.Reply)
		}
		changes, _, _, err := s.ReviewProposal(ctx, prior, "journal", "admin")
		check(err)
		if len(changes) != 1 || changes[0].ID != note.ID {
			t.Fatal("wrong proposal")
		}
		n := changes[0]
		if i == 0 {
			if !strings.Contains(job.Verification.Reply, "Not included: ignored.txt") {
				t.Fatal(job.Verification.Reply)
			}
			continue
		}
		_, _, err = s.DecideProposal(ctx, "journal", "admin", restjobs.NoteChange{Actor: projectsfolder.ActorFactory, RunID: prior}, []restjobs.NoteDecision{{ID: n.DecisionID(), Seen: n.Seen(), Pick: "keep"}})
		check(err)
	}
	_, body, err := s.ReadNote(ctx, "journal", "pages/end.md")
	check(err)
	if body != "final\n" {
		t.Fatal("lost result")
	}

}

// Work on selected text has no ticket. A Worker does it in its own copy like any other work on these notes.
func TestPostgresWorkingRunWithoutTicket(t *testing.T) {
	ctx := t.Context()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s, db := runtimePostgresStoreWithDB(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	h, err := restapi.New(s, restserver.APIKey{}, restapi.Config{MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, Ready: func() bool { return true }, ReadyError: func(context.Context) error { return nil }, RemoteWorkerAPI: &restapi.RemoteWorkerAPIConfig{Secret: []byte(folderTestSecret), Store: s}, FileStore: filestore.NewFolder(t.TempDir())})
	check(err)
	s.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(id string) bool { return id == "admin" }, IsEnabled: func(string) bool { return true }})
	check(s.CreateNotebook(ctx, "journal", "Journal"))
	note, err := s.CreateNote(ctx, "journal", "pages/start.md", "first", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	check(err)
	job, _, err := s.AdmitAs("selected", "admin", restjobs.Request{Repository: "journal", Task: "edit"})
	check(err)
	c := notesClient(t, h)
	claim, err := c.claim(ctx, "selected")
	check(err)
	if claim == nil || !claim.WorkingNotes || claim.Job.ID != job.ID {
		t.Fatalf("wrong claim %+v", claim)
	}
	if claim.HandInReport {
		t.Error("asked for a report that no ticket shows")
	}
	claim.HandInReport = true
	program := filepath.Join(t.TempDir(), "agent")
	check(os.WriteFile(program, []byte(`#!/bin/sh
set -eu
report=$(grep -o '/[^ ]*/report.json' | head -n 1)
echo '`+finishedReport+`' > "$report"
echo revised > pages/start.md
echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}'
`), 0700))
	config := restserver.RemoteWorkerConfig{HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"pi": {Adapter: "pi", Executable: program}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "30s", HarnessOutputBytes: 8192}}
	check(runRemoteWorkerAttempt(ctx, config, c, *claim))
	job, err = s.Get(job.ID)
	check(err)
	if job.Status != restjobs.StatusSucceeded {
		t.Fatalf("status %s %+v", job.Status, job.Verification)
	}
	if job.Verification == nil || job.Verification.Reply != "" || job.Verification.Report != nil {
		t.Fatalf("words that no ticket shows were kept: %+v", job.Verification)
	}
	var kept bool
	check(db.QueryRow(`SELECT evidence_json LIKE '%The links work.%' FROM factory_rest_remote_results WHERE job_id=$1`, job.ID).Scan(&kept))
	if kept {
		t.Error("the words of a report that no ticket shows were kept for a retry")
	}
	changes, _, _, err := s.ReviewProposal(ctx, job.ID, "journal", "admin")
	check(err)
	if len(changes) != 1 || changes[0].ID != note.ID || changes[0].Proposed == nil || *changes[0].Proposed != "revised\n" {
		t.Fatalf("wrong changes %+v", changes)
	}
}

// A second agent checks the proposal, not today's notes, and never without it.
func TestPostgresWorkingCheck(t *testing.T) {
	ctx := t.Context()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s, db := runtimePostgresStoreWithDB(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	h, err := restapi.New(s, restserver.APIKey{}, restapi.Config{MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, Ready: func() bool { return true }, ReadyError: func(context.Context) error { return nil }, RemoteWorkerAPI: &restapi.RemoteWorkerAPIConfig{Secret: []byte(folderTestSecret), Store: s}, FileStore: filestore.NewFolder(t.TempDir())})
	check(err)
	s.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(string) bool { return true }, IsEnabled: func(string) bool { return true }})
	check(s.CreateNotebook(ctx, "journal", "Journal"))
	_, err = s.CreateNote(ctx, "journal", "pages/start.md", "first", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	check(err)
	thread, _, err := s.AdmitSessionThreadAs("build", "admin", restjobs.Request{Repository: "journal", Task: "edit"})
	check(err)
	run := func(key, script string, change func(*remoteWorkerClaim)) restjobs.Snapshot {
		t.Helper()
		c := notesClient(t, h)
		claim, err := c.claim(ctx, key)
		check(err)
		if claim == nil {
			t.Fatal("missing claim")
		}
		change(claim)
		program := filepath.Join(t.TempDir(), "agent")
		check(os.WriteFile(program, []byte("#!/bin/sh\nset -eu\nprompt=$(cat)\n"+script), 0700))
		config := restserver.RemoteWorkerConfig{HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"pi": {Adapter: "pi", Executable: program}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "30s", HarnessOutputBytes: 64 << 10}}
		check(runRemoteWorkerAttempt(ctx, config, c, *claim))
		job, err := s.Get(claim.Job.ID)
		check(err)
		return job
	}
	say := `printf '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"%s"}]}}\n' `
	built := run("build", "echo revised > pages/start.md; echo new > pages/more.md; "+say+"built", func(*remoteWorkerClaim) {})
	if built.Status != restjobs.StatusSucceeded {
		t.Fatal(built.Status)
	}
	for _, found := range []bool{true, false} {
		key := fmt.Sprint("check", found)
		_, _, _, err = s.AdmitThreadJobAs(thread.Thread.ID, key, "admin", restjobs.Request{Repository: "journal", Task: "look"})
		check(err)
		job := run(key, `REF=$(printf '%s' "$prompt" | sed -n 's|.*Check the change in \(.*\)/: before/.*|\1|p')
test "$(cat "$REF/before/pages/start.md")" = first
test "$(cat "$REF/after/pages/start.md")" = revised
test "$(cat "$REF/after/pages/more.md")" = new
printf '%s' "$prompt" | grep -q 'fit in 8192 bytes'
echo changed > pages/start.md
`+say+"checked", func(claim *remoteWorkerClaim) {
			claim.Review = &restjobs.StepReview{Files: true}
			_, err := db.Exec(`UPDATE factory_rest_remote_claims SET harness_json=(harness_json::jsonb||'{"review":{"files":true}}')::text WHERE job_id=$1`, claim.Job.ID)
			check(err)
			if !found {
				claim.NotebookFollowup = nil
			}
		})
		if found && (job.Status != restjobs.StatusSucceeded || job.Verification.Reply != "checked") || !found && job.Verification.Failure != restjobs.FailureStart {
			t.Fatal(found, job.Status, job.Verification)
		}
		if waiting, err := s.WaitingNotes(ctx, "journal"); err != nil || len(waiting) != 1 || waiting[0] != built.ID[:8] {
			t.Fatal("the check replaced the proposal", waiting, err)
		}
	}
}

func TestPostgresWorkingFailure(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		t.Run(fmt.Sprint(timeout), func(t *testing.T) {
			ctx := t.Context()
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			s := runtimePostgresStore(t)
			h, err := restapi.New(s, restserver.APIKey{}, restapi.Config{MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, Ready: func() bool { return true }, ReadyError: func(context.Context) error { return nil }, RemoteWorkerAPI: &restapi.RemoteWorkerAPIConfig{Secret: []byte(folderTestSecret), Store: s}, FileStore: filestore.NewFolder(t.TempDir())})
			if err != nil {
				t.Fatal(err)
			}
			s.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(string) bool { return true }, IsEnabled: func(string) bool { return true }})
			if err = s.CreateNotebook(ctx, "journal", "Journal"); err != nil {
				t.Fatal(err)
			}
			_, _, err = s.AdmitSessionThreadAs("try", "admin", restjobs.Request{Repository: "journal", Task: "write"})
			if err != nil {
				t.Fatal(err)
			}
			c := notesClient(t, h)
			claim, err := c.claim(ctx, "try")
			if err != nil || claim == nil {
				t.Fatal(err)
			}
			program := filepath.Join(t.TempDir(), "agent")
			if err = os.WriteFile(program, []byte(`#!/bin/sh
cat >/dev/null
echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"last words"}]}}'
exit 1
`), 0700); err != nil {
				t.Fatal(err)
			}
			config := restserver.RemoteWorkerConfig{HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"pi": {Adapter: "pi", Executable: program}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "30s", HarnessOutputBytes: 8192}}
			if timeout {
				config.Limits.JobTimeout = "1ns"
			}
			if err = runRemoteWorkerAttempt(ctx, config, c, *claim); err != nil {
				t.Fatal(err)
			}
			job, err := s.Get(claim.Job.ID)
			if err != nil || job.Status != restjobs.StatusFailed || job.Verification == nil {
				t.Fatal(job.Status, err)
			}
			want := restjobs.FailureUnknown
			if timeout {
				want = restjobs.FailureTimeout
			}
			if job.Verification.Failure != want {
				t.Fatal(job.Verification.Failure, job.Verification.Reply)
			}
		})
	}
}

func TestWorkingNotesOffer(t *testing.T) {
	c := &remoteWorkerClient{}
	if c.offersWorkingNotes() {
		t.Fatal("non-native Worker")
	}
	c.threadSessions = true
	if !c.offersWorkingNotes() {
		t.Fatal("native Worker")
	}
	c.sandbox = &sandboxExecutor{}
	if c.offersWorkingNotes() {
		t.Fatal("old image")
	}
	c.sandbox.workingNotes = true
	if !c.offersWorkingNotes() {
		t.Fatal("new image")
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
			_, err = c.withWorkingNotes(ctx, a, parent, func(dir string, _ *sandbox.NoteReport) error {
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
	for _, name := range []string{"binary", "folder", "leftovers", "unchanged", "swap", "case", "empty", "large", "replace", "taken", "link", "git", "remove picture", "hard link", "unsupported", "uncertain", "saved over", "over another", "limits", "broken copy", "stop", "restart", "bad version", "bad cursor"} {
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
			result, err := client.withWorkingNotes(ctx, remoteWorkerAttempt{JobID: "test"}, parent, func(dir string, _ *sandbox.NoteReport) error {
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
				case "saved over":
					check(os.WriteFile(p("temp"), []byte("edit"), 0600))
					check(os.Rename(p("temp"), a))
				case "over another":
					check(os.Rename(b, a))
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
			case "over another":
				want = []string{"remove:0:", "rename:1:pages/000.md"}
			case "empty", "git", "saved over":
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
