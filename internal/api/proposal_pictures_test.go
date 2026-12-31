package restapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func proposalFixture(t *testing.T) *workFixture {
	f := workingFixture(t)
	f.h.config.FileStore = filestore.NewFolder(t.TempDir())
	f.call("notes", 200, nil)
	return f
}

func proposedPicture(name string, b []byte) map[string]any {
	return map[string]any{"upload": filestore.NewKey(), "file": name, "size": len(b), "sha256": fmt.Sprintf("%x", sha256.Sum256(b)), "data": b, "offset": 0, "done": true}
}
func (f *workFixture) piece(status int, p map[string]any) []byte {
	f.t.Helper()
	return f.call("note-result", status, map[string]any{"picture": p})
}
func (f *workFixture) finishPictures(status, count int) {
	f.t.Helper()
	f.call("note-result", status, map[string]any{"changes": 0, "files": count})
}

func TestPostgresProposalAccess(t *testing.T) {
	f := proposalFixture(t)
	p := proposedPicture("one.png", testPicture(512, 'x'))
	denied := f.call("notes", 404, map[string]any{"generation": 99})
	for field, value := range map[string]any{"generation": 99, "worker_id": "other", "boot_id": "other", "owner_token": strings.Repeat("a", 64)} {
		if !bytes.Equal(f.call("note-result", 404, map[string]any{"picture": p, field: value}), denied) {
			t.Fatal(field)
		}
	}
	_, err := f.db.Exec("UPDATE factory_notebook_homes SET home='worker',state='copying'")
	f.check(err)
	if !bytes.Equal(f.piece(404, p), denied) {
		t.Fatal("home")
	}
	_, err = f.db.Exec("UPDATE factory_notebook_homes SET home='database',state='ready'")
	f.check(err)
	_, err = f.s.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"bob"}, KnownAliases: []string{"widget"}, ChangedBy: "admin"})
	f.check(err)
	if !bytes.Equal(f.piece(404, p), denied) {
		t.Fatal("revoked access")
	}
}

func TestPostgresProposalPieces(t *testing.T) {
	f := proposalFixture(t)
	b := testPicture(512, 'a')
	p := proposedPicture("one.png", b)
	p["data"], p["done"] = b[:128], false
	f.piece(200, p)
	if len(f.h.noteUploads.active) != 0 || len(f.h.proposalUploads.active) != 1 {
		t.Fatal("an agent's upload uses the room of people")
	}
	f.finishPictures(409, 0)
	f.finishPictures(409, 1)
	p["offset"], p["data"] = 256, b[256:384]
	f.piece(409, p)
	p["offset"], p["data"] = 0, b[:128]
	f.piece(200, p)
	store := f.h.config.FileStore
	f.h = newPostgresRemoteWorkerHandler(t, f.s)
	f.people()
	f.h.config.FileStore = store
	p["offset"], p["data"] = 128, b[128:256]
	f.piece(409, p)
	p["offset"], p["data"] = 0, b[:128]
	f.piece(200, p)
	p["offset"], p["data"] = 128, b[128:256]
	f.piece(200, p)
	f.piece(200, p)
	p["offset"], p["data"], p["done"] = 256, b[256:], true
	f.piece(200, p)
	f.piece(200, p)
	for field, value := range map[string]any{"sha256": strings.Repeat("0", 64), "size": 511, "file": "two.jpg"} {
		bad := proposedPicture("two.png", b)
		bad[field] = value
		f.piece(409, bad)
	}
	tooBig := proposedPicture("two.png", b)
	tooBig["size"] = projectsfolder.MaxPictureBytes + 1
	f.piece(413, tooBig)
	f.piece(400, proposedPicture("two.png", testPicture(projectsfolder.MaxPictureChunkBytes+1, 'a')))
	f.piece(400, proposedPicture(strings.Repeat("a", 300)+".png", b))
	f.piece(409, proposedPicture("empty.png", nil))
	f.call("note-result", 409, map[string]any{"picture": p, "changes": 0, "files": 1})
	f.finishPictures(200, 1)
}

func TestPostgresProposalPictures(t *testing.T) {
	f := workingFixture(t)
	ctx := t.Context()
	f.h.config.FileStore = filestore.NewFolder(t.TempDir())
	b := testPicture(512, 'b')
	key := filestore.NewKey()
	sum := fmt.Sprintf("%x", sha256.Sum256(b))
	f.check(f.s.BeginNoteFile(ctx, restjobs.NoteFile{Key: key, Notebook: "widget", Kind: restjobs.NotePicture, Name: "old.png", Size: int64(len(b)), SHA256: sum}))
	f.check(f.h.config.FileStore.Put(ctx, key, bytes.NewReader(b), int64(len(b)), sum))
	f.check(f.s.PublishNoteFile(ctx, key))
	copyBefore := f.call("notes", 200, nil)
	for _, name := range []string{"old.png", "OLD.png"} {
		f.piece(409, proposedPicture(name, testPicture(512, 'c')))
	}
	for _, op := range []string{"edit", "remove"} {
		f.call("note-result", 409, map[string]any{"change": restjobs.ProposedNote{ID: "old.png", Operation: op}})
	}
	f.piece(200, proposedPicture("a.png", b))
	f.piece(409, proposedPicture("A.png", b))
	f.piece(200, proposedPicture("b.png", b))
	f.finishPictures(409, 1)
	if _, files, err := f.s.NoteProposal(ctx, f.a.JobID, f.a.Generation); !errors.Is(err, sql.ErrNoRows) || len(files) != 0 {
		t.Fatal("incomplete review", err)
	}
	swept := make(chan error, 1)
	go func() {
		keys, err := f.s.ExpiredNoteFiles(ctx, time.Now().Add(2*restjobs.NoteFileKeep))
		if len(keys) != 0 {
			err = errors.New("swept a proposal")
		}
		swept <- err
	}()
	f.finishPictures(200, 2)
	f.check(<-swept)
	f.finishPictures(200, 2)
	f.piece(409, proposedPicture("c.png", b))
	if !bytes.Equal(f.call("notes", 200, nil), copyBefore) {
		t.Fatal("changed working copy")
	}
	ready, err := f.s.ReadyNoteFiles(ctx, "widget")
	f.check(err)
	if len(ready) != 1 || ready[0].Key != key {
		t.Fatal("published proposal")
	}
	f.call("note-file", 404, map[string]any{"file": "a.png", "offset": 0})
	if _, err := f.h.readNoteFile(ctx, "widget", restjobs.NotePicture, "a.png"); err == nil {
		t.Fatal("read by name")
	}
	f.expire()
	keys, err := f.s.ExpiredNoteFiles(ctx, time.Now().Add(2*restjobs.NoteFileKeep))
	f.check(err)
	if len(keys) != 0 {
		t.Fatal("lost complete proposal")
	}
	_, files, err := f.s.NoteProposal(ctx, f.a.JobID, f.a.Generation)
	f.check(err)
	if len(files) != 2 || files[0].Name != "a.png" || files[1].Name != "b.png" || files[0].Key == files[1].Key {
		t.Fatal("review pictures")
	}
	for _, file := range files {
		data, err := readStoredFile(ctx, f.h.config.FileStore, file.Key, file.Size, file.SHA256)
		f.check(err)
		if !bytes.Equal(b, data) || file.MediaType != "image/png" {
			t.Fatal("wrong picture")
		}
	}
}

func TestPostgresProposalLimit(t *testing.T) {
	f := workingFixture(t)
	f.h.config.FileStore = filestore.NewFolder(t.TempDir())
	_, err := f.db.Exec("INSERT INTO factory_note_files SELECT i::text,'widget','picture',i||'.png','image/png',512,repeat('a',64),'ready',1,1 FROM generate_series(1,$1::int) i", projectsfolder.MaxNotebookPictures-1)
	f.check(err)
	f.call("notes", 200, nil)
	f.piece(200, proposedPicture("last.png", testPicture(512, 'a')))
	f.piece(409, proposedPicture("extra.png", testPicture(512, 'b')))
	f.finishPictures(200, 1)
}

func (f *workFixture) expire() {
	_, err := f.db.Exec("UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp() WHERE job_id=$1", f.a.JobID)
	f.check(err)
}
func (f *workFixture) sweep(count int) {
	ctx := f.t.Context()
	later := time.Now().Add(2 * restjobs.NoteFileKeep)
	keys, err := f.s.ExpiredNoteFiles(ctx, later)
	f.check(err)
	if len(keys) != count {
		f.t.Fatalf("got %d keys, want %d", len(keys), count)
	}
	for _, key := range keys {
		f.check(f.h.config.FileStore.Delete(ctx, key))
		f.check(f.s.ForgetNoteFile(ctx, key))
		if _, err := f.h.config.FileStore.Get(ctx, key); !errors.Is(err, filestore.ErrNotFound) {
			f.t.Fatal("file remains", err)
		}
	}
	var left int
	f.check(f.db.QueryRow("SELECT count(*) FROM factory_note_proposal_pictures").Scan(&left))
	if left != 0 {
		f.t.Fatal("unclaimed rows", left)
	}
}
func TestPostgresProposalAbandoned(t *testing.T) {
	f := proposalFixture(t)
	b := testPicture(512, 'a')
	f.piece(200, proposedPicture("one.png", b))
	p := proposedPicture("two.png", b)
	p["data"], p["done"] = b[:256], false
	f.piece(200, p)
	f.expire()
	p["data"], p["done"], p["offset"] = b[256:], true, 256
	if !bytes.Equal(f.piece(404, p), f.call("notes", 404, nil)) {
		t.Fatal("lease")
	}
	f.sweep(2)
}
func TestPostgresProposalDeletion(t *testing.T) {
	for _, kind := range []string{"ticket", "notebook", "project"} {
		t.Run(kind, func(t *testing.T) {
			f := proposalFixture(t)
			f.piece(200, proposedPicture("one.png", testPicture(512, 'a')))
			f.finishPictures(200, 1)
			var err error
			switch kind {
			case "ticket":
				_, err = f.db.Exec("DELETE FROM factory_threads WHERE id=$1", f.thread)
			case "notebook":
				_, err = f.db.Exec("DELETE FROM factory_notebook_homes WHERE notebook='widget'")
			case "project":
				err = f.s.RemoveProjectAccess(t.Context(), "widget", "admin")
			}
			f.check(err)
			f.sweep(1)
		})
	}
}

type proposalWriteStore struct {
	filestore.Store
	writing chan struct{}
	release chan struct{}
	fail    bool
}

func (s proposalWriteStore) Put(ctx context.Context, key string, r io.Reader, size int64, sum string) error {
	if err := s.Store.Put(ctx, key, r, size, sum); err != nil {
		return err
	}
	close(s.writing)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.release:
		if s.fail {
			return errors.New("lost PUT response")
		}
		return nil
	}
}
func TestPostgresProposalLostLeaseDuringWrite(t *testing.T) {
	f := proposalFixture(t)
	store := proposalWriteStore{f.h.config.FileStore, make(chan struct{}), make(chan struct{}), false}
	f.h.config.FileStore = store
	p := proposedPicture("one.png", testPicture(512, 'a'))
	result := make(chan int, 1)
	go func() { result <- f.request("note-result", map[string]any{"picture": p}).Code }()
	select {
	case <-store.writing:
	case code := <-result:
		t.Fatal("did not write", code)
	}
	f.expire()
	close(store.release)
	if code := <-result; code != 404 {
		t.Fatal("lost lease", code)
	}
	f.sweep(1)
}
func TestPostgresProposalWrite(t *testing.T) {
	f := proposalFixture(t)
	store := proposalWriteStore{f.h.config.FileStore, make(chan struct{}), make(chan struct{}), true}
	f.h.config.FileStore = store
	p := proposedPicture("one.png", testPicture(512, 'a'))
	result := make(chan int, 1)
	go func() { result <- f.request("note-result", map[string]any{"picture": p}).Code }()
	select {
	case <-store.writing:
	case code := <-result:
		t.Fatal("did not write", code)
	}
	f.finishPictures(409, 1)
	f.finishPictures(409, 0)
	close(store.release)
	if code := <-result; code != 404 {
		t.Fatal("failed store", code)
	}
	f.finishPictures(409, 1)
	f.h.config.FileStore = store.Store
	f.piece(200, p)
	f.finishPictures(200, 1)
	var n int
	f.check(f.db.QueryRow("SELECT count(*) FROM factory_note_proposal_pictures WHERE stored").Scan(&n))
	if n != 1 {
		t.Fatal("lost reservation", n)
	}
}
