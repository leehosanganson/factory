package runtime

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	"github.com/leehosanganson/factory/internal/jobs"
)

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
