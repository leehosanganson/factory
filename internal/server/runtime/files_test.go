package runtime

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	"github.com/leehosanganson/factory/internal/jobs"
)

type oneStuckFile struct {
	filestore.Store
	key string
}

func (s oneStuckFile) Delete(ctx context.Context, key string) error {
	if key == s.key {
		return errors.New("stuck")
	}
	return s.Store.Delete(ctx, key)
}

func TestPostgresNoteFilesCleanup(t *testing.T) {
	ctx := t.Context()
	store := runtimePostgresStore(t)
	objects := filestore.NewFolder(t.TempDir())
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(store.CreateNotebook(ctx, "plan", "Plan"))
	add := func(name string) string {
		key := filestore.NewKey()
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte("x")))
		check(store.BeginNoteFile(ctx, restjobs.NoteFile{Key: key, Notebook: "plan", Kind: restjobs.NotePicture, Name: name, Size: 1, SHA256: sum}))
		check(objects.Put(ctx, key, strings.NewReader("x"), 1, sum))
		return key
	}
	pending, deleted, ready := add("a.png"), add("b.png"), add("c.png")
	check(store.PublishNoteFile(ctx, deleted))
	check(store.DeleteNoteFile(ctx, "plan", deleted))
	check(store.PublishNoteFile(ctx, ready))
	now := time.Now()
	later := now.Add(8 * 24 * time.Hour)
	check(removeExpiredFiles(ctx, store, objects, now.Add(6*24*time.Hour)))
	for _, key := range []string{pending, deleted, ready} {
		r, err := objects.Get(ctx, key)
		check(err)
		check(r.Close())
	}
	if err := removeExpiredFiles(ctx, store, oneStuckFile{objects, pending}, later); err == nil {
		t.Fatal("failed delete was ignored")
	}
	if err := store.PublishNoteFile(ctx, pending); err == nil {
		t.Fatal("published after cleanup claimed the row")
	}
	keys, err := store.ExpiredNoteFiles(ctx, later)
	check(err)
	if len(keys) != 1 || keys[0] != pending {
		t.Fatal("only failed deletion should remain")
	}
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- removeExpiredFiles(ctx, store, objects, later) }()
	}
	check(<-done)
	check(<-done)
	keys, err = store.ExpiredNoteFiles(ctx, later)
	check(err)
	if len(keys) != 0 {
		t.Fatal("rows remain")
	}
	for _, key := range []string{pending, deleted, ready} {
		r, err := objects.Get(ctx, key)
		if err == nil {
			check(r.Close())
		}
		if (err == nil) != (key == ready) {
			t.Fatal("wrong bytes removed")
		}
	}
}

func TestFileCleanupRetriesWithoutRemovingReadyObjects(t *testing.T) {
	ctx := t.Context()
	files := &restjobs.LocalManager{}
	objects := filestore.NewFolder(t.TempDir())
	now := time.Now()
	pending, ready, deleted := filestore.NewKey(), filestore.NewKey(), filestore.NewKey()
	for _, key := range []string{deleted, ready, pending} {
		if err := files.BeginFile(ctx, restjobs.JobFile{Key: key, JobID: "job"}); err != nil {
			t.Fatal(err)
		}
		if err := objects.Put(ctx, key, strings.NewReader(""), 0, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"); err != nil {
			t.Fatal(err)
		}
		if key != pending {
			if err := files.PublishFile(ctx, key); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := removeExpiredFiles(ctx, files, objects, now.Add(6*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	later := now.Add(8 * 24 * time.Hour)
	if err := removeExpiredFiles(ctx, files, filestore.NewFolder("/dev/null"), later); err == nil {
		t.Fatal("expected failure")
	}
	if keys, err := files.ExpiredFiles(ctx, later); err != nil || len(keys) != 2 {
		t.Fatal("lost retry", err)
	}
	first := oneStuckFile{objects, deleted}
	if err := removeExpiredFiles(ctx, files, first, later); err == nil {
		t.Fatal("expected failure")
	}
	if keys, err := files.ExpiredFiles(ctx, later); err != nil || len(keys) != 1 || keys[0] != deleted {
		t.Fatal("one stuck file kept the others", keys, err)
	}
	if err := removeExpiredFiles(ctx, files, objects, later); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{deleted, pending} {
		if _, err := objects.Get(ctx, key); !errors.Is(err, filestore.ErrNotFound) {
			t.Fatal("stale file retained")
		}
	}
	if keys, err := files.ExpiredFiles(ctx, later); err != nil || len(keys) != 0 {
		t.Fatal("stale rows retained", err)
	}
	b, err := objects.Get(ctx, ready)
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
}

// endedCopies counts the cleanups, which all fail.
type endedCopies struct {
	restjobs.Store
	runs chan struct{}
}

func (s endedCopies) DropEndedNotes(context.Context) error {
	s.runs <- struct{}{}
	return errors.New("no database")
}

func TestEndedNotesAreDroppedAtTheStartAndAgain(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	store, done := endedCopies{runs: make(chan struct{})}, make(chan struct{})
	go dropEndedNotes(ctx, done, store, log.New(io.Discard, "", 0), time.Millisecond)
	for range 3 {
		<-store.runs
	}
	stop()
	for {
		select {
		case <-store.runs:
		case <-done:
			return
		}
	}
}
