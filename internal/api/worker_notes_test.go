package restapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// countingFiles is a file store that counts the files read from it, and fails them while fail is set.
type countingFiles struct {
	filestore.Store
	reads atomic.Int32
	fail  atomic.Bool
}

func (f *countingFiles) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	f.reads.Add(1)
	if f.fail.Load() {
		return nil, errors.New("offline")
	}
	return f.Store.Get(ctx, key)
}

func TestPostgresWorkerNotes(t *testing.T) {
	ctx := t.Context()
	s, h := newPostgresRemoteWorkerHTTPFixture(t)
	s.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(id string) bool { return id == "admin" }, IsEnabled: func(string) bool { return true }})
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"plan", "private"} {
		check(s.CreateNotebook(ctx, name, name))
	}
	aliases := []string{"widget", "plan", "private", "folder"}
	check(s.ChangeProjectGroups(ctx, "admin", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		id, err := tx.Create(ctx, "Site", "")
		if err != nil {
			return err
		}
		for _, alias := range aliases {
			if err := tx.PlaceFolder(ctx, alias, id, false); err != nil {
				return err
			}
		}
		return nil
	}))
	limit := func(alias string) {
		state, err := s.ProjectAccess(ctx)
		check(err)
		_, err = s.SetProjectAccess(ctx, restjobs.ProjectAccessChange{Alias: alias, Revision: state.Projects[alias].Revision, Limited: true, Members: []string{"alice"}, KnownAliases: aliases, ChangedBy: "admin"})
		check(err)
	}
	limit("private")
	_, _, err := s.AdmitSessionThreadAs("read", "admin", restjobs.Request{Repository: "widget", Task: "read"})
	check(err)
	const body = `{"claim_id":"read","worker_id":"worker-one","boot_id":"boot-one","repositories":["widget"],"thread_sessions":true,"execution_ready":true,"project_notes":true}`
	old := remoteRequest(h, "/v1/worker/claims", body, remoteTestSecret)
	if old.Code != 200 || strings.Contains(old.Body.String(), "database_notes") {
		t.Fatalf("old worker, status %d or unexpected field", old.Code)
	}
	req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
	req.Header.Set("Factory-Database-Notes", "1")
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	var claim remoteClaimResponse
	check(json.Unmarshal(res.Body.Bytes(), &claim))
	if !strings.Contains(res.Body.String(), `"database_notes":[{"alias":"plan","title":"plan"}]`) || strings.Contains(res.Body.String(), "private") {
		t.Fatalf("claim did not name just plan: status %d", res.Code)
	}
	a := claim.Attempt
	call := func(action string, status int, more map[string]any) []byte {
		t.Helper()
		p := map[string]any{"worker_id": a.WorkerID, "boot_id": a.BootID, "generation": a.Generation, "owner_token": a.OwnerToken, "notebook": "plan"}
		for k, v := range more {
			p[k] = v
		}
		data, err := json.Marshal(p)
		check(err)
		r := remoteRequest(h, "/v1/worker/attempts/"+a.JobID+"/"+action, string(data), remoteTestSecret)
		if r.Code != status || r.Body.Len() > 1<<20 {
			t.Fatalf("%s: %d, %d bytes", action, r.Code, r.Body.Len())
		}
		return r.Body.Bytes()
	}
	denied := call("notes", 404, map[string]any{"notebook": "unknown"})
	for _, wrong := range []map[string]any{{"notebook": "private"}, {"notebook": "folder"}, {"generation": 2}, {"worker_id": "worker-two"}, {"boot_id": "boot-two"}, {"owner_token": strings.Repeat("b", 64)}} {
		if !bytes.Equal(call("notes", 404, wrong), denied) {
			t.Error("distinguishable denial")
		}
	}
	call("notes", 200, nil)
	change := restjobs.NoteChange{Actor: projectsfolder.ActorYou}
	// Words typed in an open note count as saved on the screen, so the copy holds them.
	_, err = s.CreateNote(ctx, "plan", welcomePath, "abc", change)
	check(err)
	x := newLiveHarness(t, "")
	x.handler.keepNotebooksIn(s)
	x.handler.live.store = s
	h.live = x.handler.live
	page := x.open("alice")
	x.streamFor("alice", page)
	x.mustStep("alice", page, 0, "first", `[3,[0," typed"]]`)
	if got := call("notes", 200, nil); !bytes.Contains(got, []byte(base64.StdEncoding.EncodeToString([]byte("abc typed")))) {
		t.Errorf("the copy misses the typed words: %s", got)
	}
	note, _, err := s.ReadNote(ctx, "plan", welcomePath)
	check(err)
	check(s.RemoveNote(ctx, note.NoteRef, note.Hash, change))
	var saved []restjobs.Note
	text := strings.Repeat("<", projectsfolder.MaxPageBytes)
	for i := range 5 {
		n, err := s.CreateNote(ctx, "plan", fmt.Sprintf("pages/%d.md", i), text, change)
		check(err)
		saved = append(saved, n)
	}
	picture := testPicture(512<<10+1, 'a')
	key := filestore.NewKey()
	sum := fmt.Sprintf("%x", sha256.Sum256(picture))
	size := int64(len(picture))
	h.config.FileStore = filestore.NewFolder(t.TempDir())
	check(s.BeginNoteFile(ctx, restjobs.NoteFile{Key: key, Notebook: "plan", Name: "one.png", Kind: restjobs.NotePicture, Size: size, SHA256: sum}))
	check(h.config.FileStore.Put(ctx, key, bytes.NewReader(picture), size, sum))
	check(s.PublishNoteFile(ctx, key))
	type batch struct {
		Pages []struct {
			Path string
			Text []byte
		}
		Next     string
		Pictures []struct{ File, SHA256 string }
	}
	var first, second batch
	check(json.Unmarshal(call("notes", 200, nil), &first))
	if len(first.Pages) != 2 || first.Next != "pages/1.md" || string(first.Pages[0].Text) != text || len(first.Pictures) != 1 || first.Pictures[0].SHA256 != sum {
		t.Fatal("bad first batch")
	}
	check(s.RemoveNote(ctx, saved[0].NoteRef, saved[0].Hash, change))
	check(s.RemoveNote(ctx, saved[2].NoteRef, saved[2].Hash, change))
	_, err = s.SaveNote(ctx, saved[3].NoteRef, "new", saved[3].Hash, change)
	check(err)
	check(json.Unmarshal(call("notes", 200, map[string]any{"cursor": first.Next}), &second))
	if len(second.Pages) != 2 || second.Pages[0].Path != "pages/3.md" || string(second.Pages[0].Text) != "new" || second.Next != "" {
		t.Fatal("cursor skipped or repeated a page")
	}
	stored := &countingFiles{Store: h.config.FileStore}
	h.config.FileStore = stored
	file := map[string]any{"file": "one.png", "offset": 0}
	stored.fail.Store(true)
	call("note-file", 404, file)
	stored.fail.Store(false)
	for _, offset := range []int{0, 512 << 10} {
		file["offset"] = offset
		var piece struct{ Data []byte }
		check(json.Unmarshal(call("note-file", 200, file), &piece))
		if !bytes.Equal(piece.Data, picture[offset:min(offset+512<<10, len(picture))]) {
			t.Fatal("wrong picture piece")
		}
	}
	// One failed read, then one for all the pieces.
	if reads := stored.reads.Load(); reads != 2 {
		t.Errorf("the picture was read %d times", reads)
	}
	limit("plan")
	for action, p := range map[string]map[string]any{"notes": nil, "note-file": file} {
		if !bytes.Equal(call(action, 404, p), denied) {
			t.Error("access removal leaked existence")
		}
	}
	check(s.FinishRemoteAttempt(restjobs.AttemptHandle{JobID: a.JobID, Generation: a.Generation, WorkerID: a.WorkerID, BootID: a.BootID, OwnerToken: a.OwnerToken}, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureStart, Checks: []restjobs.VerificationCheck{}, Limitations: []string{}}))
	state, err := s.ProjectAccess(ctx)
	check(err)
	_, err = s.SetProjectAccess(ctx, restjobs.ProjectAccessChange{Alias: "plan", Revision: state.Projects["plan"].Revision, KnownAliases: aliases, ChangedBy: "admin"})
	check(err)
	call("notes", 404, nil)
}
