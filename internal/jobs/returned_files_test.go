package restjobs

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSQLiteReturnedCommentHistory(t *testing.T) {
	s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "history.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.db.Exec(`WITH RECURSIVE runs(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM runs WHERE i < 1002) INSERT INTO factory_returned_files (` + returnedColumns + `) SELECT 'site','ticket',i,'file.fig',1,'sum','','application/octet-stream','',i FROM runs`)
	if err != nil {
		t.Fatal(err)
	}
	files, err := s.ReturnedFiles(t.Context(), "site", "ticket", "", "")
	if err != nil || len(files) != 1002 {
		t.Fatalf("got %d versions: %v", len(files), err)
	}
}

func TestSQLiteReturnedVersions(t *testing.T) {
	db := filepath.Join(privateSQLiteDir(t), "returns.db")
	open := func() *SQLiteStore {
		store, err := OpenSQLiteStore(db, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	s := open()
	ctx := t.Context()
	save := func(f ReturnedFile, index int, key string) ReturnedFile {
		t.Helper()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		saved, err := recordPiece(ctx, tx, f, index, key)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return saved
	}
	f := ReturnedFile{Project: "site", Thread: "ticket", Name: "mock up.png", Size: 123, Sum: "first", Job: "first"}
	ids, err := s.AssetNumbers(ctx, []AssetRef{f.Ref()})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second"} {
		f.Job = id
		f.Sum = id
		f.Media = ""
		save(f, 0, id)
		if retry := save(f, 0, "lost"); len(retry.Parts) != 1 || retry.Parts[0] != id {
			t.Fatal("retry created another part")
		}
		f.Media = "image/png"
		save(f, 0, "")
	}
	if err := s.CloseStore(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer s.CloseStore()
	next, err := s.AssetNumbers(ctx, []AssetRef{f.Ref()})
	if err != nil || next[f.Ref()] != ids[f.Ref()] {
		t.Fatal("file ID changed")
	}
	if files, err := s.ReturnedFiles(ctx, "site", "", "", ""); err != nil || len(files) != 1 || files[0].Job != "second" {
		t.Fatalf("current %+v %v", files, err)
	}
	if files, err := s.ReturnedFiles(ctx, "site", "ticket", "", ""); err != nil || len(files) != 2 {
		t.Fatalf("versions %+v %v", files, err)
	}
	if err := s.RemoveProjectAccess(ctx, "site", "alice"); err != nil {
		t.Fatal(err)
	}
	if files, err := s.ReturnedFiles(ctx, "site", "ticket", "", ""); err != nil || len(files) != 0 {
		t.Fatalf("deleted project %+v %v", files, err)
	}
	keys, err := s.ExpiredFiles(ctx, time.Now())
	if err != nil || len(keys) != 2 {
		t.Fatalf("retired %+v %v", keys, err)
	}
	for _, key := range keys {
		if err := s.ForgetFile(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	if keys, err = s.ExpiredFiles(ctx, time.Now()); err != nil || len(keys) != 0 {
		t.Fatalf("leftovers %v %v", keys, err)
	}
}
