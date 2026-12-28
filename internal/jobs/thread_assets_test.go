package restjobs

import (
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

func TestMemoryThreadAssets(t *testing.T) {
	runThreadAssets(t, func(t *testing.T) ThreadStore {
		manager, err := NewManager(testConfig())
		if err != nil {
			t.Fatal(err)
		}
		return manager
	})
}

func TestSQLiteThreadAssets(t *testing.T) {
	runThreadAssets(t, func(t *testing.T) ThreadStore {
		return openBoardSQLite(t, filepath.Join(privateSQLiteDir(t), "assets.db"))
	})
}

func TestPostgresThreadAssets(t *testing.T) {
	runThreadAssets(t, func(t *testing.T) ThreadStore {
		store := postgresTicketStore(t)
		store.db.SetMaxOpenConns(8) // So that several links are in the database at the same time.
		return store
	})
}

func runThreadAssets(t *testing.T, open func(*testing.T) ThreadStore) {
	byRun := func(number int64, job string) ThreadAsset {
		return ThreadAsset{Number: number, Origin: ThreadAssetRun, AddedBy: "pi", AddedByKind: "agent", AddedByName: "Pi", JobID: job}
	}
	link := func(t *testing.T, store ThreadStore, id string, asset ThreadAsset) {
		t.Helper()
		if err := store.LinkThreadAsset(t.Context(), id, asset); err != nil {
			t.Fatal(err)
		}
	}
	add := func(t *testing.T, store ThreadStore, id, person string, number int64) ThreadAsset {
		t.Helper()
		asset, err := store.AddThreadAssetAs(id, person, false, ThreadAsset{Number: number, AddedByKind: "person"})
		if err != nil {
			t.Fatal(err)
		}
		return asset
	}
	remove := func(t *testing.T, store ThreadStore, id string, number int64) {
		t.Helper()
		if err := store.RemoveThreadAssetAs(id, "alice", false, number); err != nil {
			t.Fatal(err)
		}
	}
	assets := func(t *testing.T, store ThreadStore, id string, want ...int64) []ThreadAsset {
		t.Helper()
		got, err := store.ThreadAssets(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		numbers := make([]int64, len(got))
		for i, asset := range got {
			numbers[i] = asset.Number
		}
		if !slices.Equal(numbers, want) {
			t.Fatalf("assets = %v, want %v", numbers, want)
		}
		return got
	}

	t.Run("newest first, each ticket its own", func(t *testing.T) {
		store := open(t)
		id, other := boardTicket(t, store, "one"), boardTicket(t, store, "other")
		assets(t, store, id)
		assets(t, store, "missing")
		link(t, store, id, byRun(5, "job-1"))
		added := add(t, store, id, "alice", 3)
		add(t, store, other, "alice", 4)
		got := assets(t, store, id, 3, 5)
		if want := (ThreadAsset{Number: 3, Origin: ThreadAssetPerson, AddedBy: "alice", AddedByKind: "person", AddedAt: added.AddedAt}); got[0] != want || added != want || want.AddedAt.IsZero() {
			t.Errorf("added = %+v, listed %+v, want %+v", added, got[0], want)
		}
		if want := byRun(5, "job-1"); got[1].AddedAt.IsZero() || got[1].JobID != want.JobID || got[1].AddedByName != "Pi" || got[1].Origin != ThreadAssetRun {
			t.Errorf("linked = %+v, want %+v", got[1], want)
		}
	})

	t.Run("the newest run replaces a manual link and earlier runs", func(t *testing.T) {
		store := open(t)
		id := boardTicket(t, store, "one")
		add(t, store, id, "alice", 5)
		for _, job := range []string{"job-1", "job-2", "job-3"} {
			link(t, store, id, byRun(5, job))
			if got := assets(t, store, id, 5)[0]; got.Origin != ThreadAssetRun || got.JobID != job {
				t.Fatalf("run %s: %+v", job, got)
			}
		}
		if again := add(t, store, id, "alice", 5); again.JobID != "job-3" || again.AddedBy != "pi" {
			t.Errorf("a person added it again: %+v", again)
		}
		if got := assets(t, store, id, 5); got[0].JobID != "job-3" {
			t.Errorf("link = %+v, want the one of job-3", got[0])
		}
	})

	t.Run("taken off stays off for a run, not for a person", func(t *testing.T) {
		store := open(t)
		id := boardTicket(t, store, "one")
		remove(t, store, id, 5) // It was never there.
		link(t, store, id, byRun(5, "job-1"))
		remove(t, store, id, 5)
		remove(t, store, id, 5)
		link(t, store, id, byRun(5, "job-2"))
		tool := byRun(5, "")
		tool.Origin = ThreadAssetTool
		link(t, store, id, tool)
		assets(t, store, id)
		if back := add(t, store, id, "alice", 5); back.AddedBy != "pi" || back.Origin != ThreadAssetRun || back.JobID != "job-1" {
			t.Errorf("put back what a run changed = %+v", back)
		}
		assets(t, store, id, 5)

		add(t, store, id, "alice", 6)
		remove(t, store, id, 6)
		assets(t, store, id, 5)
		if back := add(t, store, id, "alice", 6); back.AddedBy != "alice" || back.Origin != ThreadAssetPerson {
			t.Errorf("added again = %+v", back)
		}
		assets(t, store, id, 6, 5)
	})

	t.Run("who may change them", func(t *testing.T) {
		store := open(t)
		id := boardTicket(t, store, "one")
		add(t, store, id, "alice", 5)
		for _, refused := range []struct {
			id, person string
			operator   bool
		}{{id, "bob", false}, {"missing", "alice", false}, {"missing", "admin", true}} {
			if _, err := store.AddThreadAssetAs(refused.id, refused.person, refused.operator, ThreadAsset{Number: 6, AddedByKind: "person"}); !errors.Is(err, ErrNotFound) {
				t.Errorf("%+v adds: %v", refused, err)
			}
			if err := store.RemoveThreadAssetAs(refused.id, refused.person, refused.operator, 5); !errors.Is(err, ErrNotFound) {
				t.Errorf("%+v takes off: %v", refused, err)
			}
		}
		if err := store.LinkThreadAsset(t.Context(), "missing", byRun(5, "job-1")); !errors.Is(err, ErrNotFound) {
			t.Errorf("a run links to a missing ticket: %v", err)
		}
		person := byRun(6, "")
		person.Origin = ThreadAssetPerson
		if err := store.LinkThreadAsset(t.Context(), id, person); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("a link past the rights of a person: %v", err)
		}
		for _, bad := range []ThreadAsset{byRun(0, ""), {Number: 6, Origin: ThreadAssetRun}} {
			if err := store.LinkThreadAsset(t.Context(), id, bad); !errors.Is(err, ErrInvalidInput) {
				t.Errorf("%+v is linked: %v", bad, err)
			}
		}
		if _, err := store.AssignThreadOwnerAs(id, "alice", false, "bob"); err != nil {
			t.Fatal(err)
		}
		add(t, store, id, "bob", 6)
		if err := store.RemoveThreadAssetAs(id, "admin", true, 5); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CompleteThreadAs(id, "alice", false); err != nil {
			t.Fatal(err)
		}
		add(t, store, id, "alice", 7) // As the other fields, also on a done ticket.
		assets(t, store, id, 7, 6)
	})

	t.Run("many at once", func(t *testing.T) {
		store := open(t)
		id := boardTicket(t, store, "one")
		var work sync.WaitGroup
		for i := range 24 {
			work.Go(func() {
				number := int64(1 + i%3)
				var err error
				if i%2 == 0 {
					err = store.LinkThreadAsset(t.Context(), id, byRun(number, "job"))
				} else {
					_, err = store.AddThreadAssetAs(id, "alice", false, ThreadAsset{Number: number, AddedByKind: "person"})
				}
				if err != nil {
					t.Error(err)
				}
			})
		}
		work.Wait()
		got, err := store.ThreadAssets(t.Context(), id)
		if err != nil || len(got) != 3 {
			t.Fatalf("assets = %+v, %v, want three", got, err)
		}
	})

	t.Run("they go with the ticket", func(t *testing.T) {
		store := open(t)
		id := boardTicket(t, store, "one")
		link(t, store, id, byRun(5, "job-1"))
		var err error
		switch store := store.(type) {
		case *SQLiteStore:
			_, err = store.db.Exec(`DELETE FROM factory_threads WHERE id=?`, id)
		case *PostgresStore:
			_, err = store.db.Exec(`DELETE FROM factory_threads WHERE id=$1`, id)
		default:
			t.Skip("memory keeps them in the ticket itself")
		}
		if err != nil {
			t.Fatal(err)
		}
		assets(t, store, id)
	})
}
