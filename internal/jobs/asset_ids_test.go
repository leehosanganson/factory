package restjobs

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

func TestMemoryAssetIDs(t *testing.T) {
	runAssetIDs(t, func(t *testing.T) AssetIDStore {
		manager, err := NewManager(testConfig())
		if err != nil {
			t.Fatal(err)
		}
		return manager
	})
}

func TestSQLiteAssetIDs(t *testing.T) {
	runAssetIDs(t, func(t *testing.T) AssetIDStore {
		store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "assets.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		return store
	})
}

func TestPostgresAssetIDs(t *testing.T) {
	runAssetIDs(t, func(t *testing.T) AssetIDStore {
		store := postgresTicketStore(t)
		store.sqlAssetIDs.db.SetMaxOpenConns(8) // So that several batches are in the database at the same time.
		return store
	})
}

func runAssetIDs(t *testing.T, open func(*testing.T) AssetIDStore) {
	number := func(t *testing.T, store AssetIDStore, refs ...AssetRef) []int64 {
		t.Helper()
		numbers, err := store.AssetNumbers(t.Context(), refs)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]int64, len(refs))
		for i, ref := range refs {
			got[i] = numbers[ref]
		}
		return got
	}
	ticket, page := AssetRef{AssetTicket, "one"}, AssetRef{AssetPage, "one"}
	schedule := AssetRef{AssetSchedule, "s1"}

	t.Run("one sequence that keeps its numbers", func(t *testing.T) {
		store := open(t)
		if got := number(t, store); len(got) != 0 {
			t.Fatalf("no refs got %v", got)
		}
		if got := number(t, store, ticket, page, ticket); !slices.Equal(got, []int64{1, 2, 1}) {
			t.Fatalf("first numbers = %v", got)
		}
		// Asking again, also many times, wastes none.
		for range 3 {
			if got := number(t, store, page, ticket); !slices.Equal(got, []int64{2, 1}) {
				t.Fatalf("repeated numbers = %v", got)
			}
		}
		if got := number(t, store, page, schedule); !slices.Equal(got, []int64{2, 3}) {
			t.Fatalf("known and new = %v", got)
		}
		for i, want := range []AssetRef{ticket, page, schedule} {
			if got, err := store.AssetByNumber(t.Context(), int64(i+1)); err != nil || got != want {
				t.Fatalf("number %d = %+v, %v, want %+v", i+1, got, err, want)
			}
		}
		for _, unknown := range []int64{-1, 0, 4, 1 << 40} {
			if _, err := store.AssetByNumber(t.Context(), unknown); !errors.Is(err, ErrNotFound) {
				t.Fatalf("number %d: err = %v, want not found", unknown, err)
			}
		}
	})

	t.Run("a batch longer than one statement", func(t *testing.T) {
		store := open(t)
		refs := make([]AssetRef, 2*assetBatch+5)
		want := make([]int64, len(refs))
		for i := range refs {
			refs[i], want[i] = AssetRef{AssetPage, fmt.Sprintf("notes/%d.md", i)}, int64(i+1)
		}
		for range 2 {
			if got := number(t, store, refs...); !slices.Equal(got, want) {
				t.Fatalf("numbers = %v", got)
			}
		}
	})

	t.Run("a number goes with a renamed asset", func(t *testing.T) {
		store := open(t)
		a, b, c := AssetRef{AssetPage, "notes/a.md"}, AssetRef{AssetPage, "notes/b.md"}, AssetRef{AssetPage, "notes/c.md"}
		picture := AssetRef{AssetPicture, "notes/a.md"} // Another kind with the same ref stays.
		move := func(moves ...AssetMove) {
			t.Helper()
			if err := store.MoveAssets(t.Context(), moves); err != nil {
				t.Fatal(err)
			}
		}
		holds := func(refs ...AssetRef) {
			t.Helper()
			for i, want := range refs {
				if got, err := store.AssetByNumber(t.Context(), int64(i+1)); err != nil || got != want {
					t.Fatalf("number %d = %+v, %v, want %+v", i+1, got, err, want)
				}
			}
		}
		number(t, store, a, picture)
		move()
		move(AssetMove{From: c, To: b}, AssetMove{From: a, To: a})
		holds(a, picture)
		move(AssetMove{From: a, To: b})
		holds(b, picture)
		// A new page with the old name is a new asset.
		if got := number(t, store, a, b); !slices.Equal(got, []int64{3, 1}) {
			t.Fatalf("after the move = %v", got)
		}
		// The new name still has the number of an earlier page. Both keep theirs, and the way back is exact.
		move(AssetMove{From: b, To: a})
		holds(a, picture, b)
		move(AssetMove{From: a, To: b})
		holds(b, picture, a)
		move(AssetMove{From: b, To: c}, AssetMove{From: a, To: b})
		holds(c, picture, b)
		if got := number(t, store, a); !slices.Equal(got, []int64{4}) {
			t.Fatalf("a new asset = %v", got)
		}
	})

	t.Run("requests at the same time", func(t *testing.T) {
		store := open(t)
		const askers, each = 8, 12
		answers := make([]map[AssetRef]int64, askers)
		errs := make([]error, askers)
		var wait sync.WaitGroup
		for i := range askers {
			wait.Go(func() {
				var refs []AssetRef
				for j := range each { // Half of them are the same for everyone, in another order.
					refs = append(refs, AssetRef{AssetPage, fmt.Sprint("shared", (i+j)%each)}, AssetRef{AssetTicket, fmt.Sprint(i, "-", j)})
				}
				answers[i], errs[i] = store.AssetNumbers(context.Background(), refs)
			})
		}
		wait.Wait()
		given := make(map[AssetRef]int64)
		holder := make(map[int64]AssetRef)
		for i, answer := range answers {
			if errs[i] != nil {
				t.Fatal(errs[i])
			}
			for ref, n := range answer {
				if given[ref] != 0 && given[ref] != n || holder[n] != (AssetRef{}) && holder[n] != ref {
					t.Fatalf("%+v got %d, and had %d; %d is held by %+v", ref, n, given[ref], n, holder[n])
				}
				given[ref], holder[n] = n, ref
			}
		}
		if want := each + askers*each; len(given) != want {
			t.Fatalf("%d refs numbered, want %d", len(given), want)
		}
		for n := range int64(len(given)) {
			if holder[n+1] == (AssetRef{}) {
				t.Fatalf("number %d was wasted", n+1)
			}
		}
	})
}
