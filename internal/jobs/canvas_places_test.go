package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSQLiteCanvasPlaces(t *testing.T) {
	runCanvasPlaces(t, func(t *testing.T) (projectGroupTestStore, *sql.DB) {
		store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "canvas.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		return store, store.db
	})
}

func TestPostgresCanvasPlaces(t *testing.T) {
	runCanvasPlaces(t, func(t *testing.T) (projectGroupTestStore, *sql.DB) {
		store := postgresTicketStore(t)
		store.db.SetMaxOpenConns(4) // So that two changes are in the database at the same time.
		return store, store.db
	})
}

func canvasCard(folder, item string, x, y int) CanvasPlace {
	return CanvasPlace{Folder: folder, Item: item, X: x, Y: y}
}

func cards(places ...CanvasPlace) []CanvasPlace { return places }

func readPlaces(t *testing.T, store ProjectGroupStore, home CanvasHome) []CanvasPlace {
	t.Helper()
	_, _, canvas, err := store.StoredCanvas(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	return canvas.Places
}

func wantPlaces(t *testing.T, store ProjectGroupStore, home CanvasHome, want ...CanvasPlace) {
	t.Helper()
	if got := readPlaces(t, store, home); !slices.Equal(got, want) {
		t.Fatalf("%s: places=%+v, want %+v", home, got, want)
	}
}

func placeCards(t *testing.T, store ProjectGroupStore, home CanvasHome, moved, rest []CanvasPlace) (placed []CanvasPlace) {
	t.Helper()
	changeGroups(t, store, "alice", func(ctx context.Context, tx *ProjectGroupTx) (err error) {
		placed, err = tx.PlaceCards(ctx, home, moved, rest)
		return err
	})
	return placed
}

func runCanvasPlaces(t *testing.T, open func(t *testing.T) (projectGroupTestStore, *sql.DB)) {
	t.Run("a card stays where it was put, sorted by folder and item", func(t *testing.T) {
		store, db := open(t)
		home := ProjectCanvas("plan")
		wantPlaces(t, store, home)
		// Go sorts Z before a and a before é, which a database may not.
		a, b, c, d := canvasCard("a", "", -MaxCanvasCoordinate, 0), canvasCard("a", "page:Z.md", 0, MaxCanvasCoordinate), canvasCard("a", "page:a.md", 3, -4), canvasCard("a", "picture:é.png", 5, 6)
		placeCards(t, store, home, cards(d, canvasCard("Z", "request:one", 7, 8), c, a, b), nil)
		wantPlaces(t, store, home, canvasCard("Z", "request:one", 7, 8), a, b, c, d)
		wantPlaces(t, store, ProjectCanvas("other"))
		wantPlaces(t, store, FolderCanvas("plan"))
		c.X = 30
		placeCards(t, store, home, cards(c), nil)
		wantPlaces(t, store, home, canvasCard("Z", "request:one", 7, 8), a, b, c, d)
		var by string
		if err := db.QueryRow(`SELECT moved_by FROM factory_canvas_places WHERE item='page:a.md'`).Scan(&by); err != nil || by != "alice" {
			t.Fatalf("moved by %q, %v, want alice", by, err)
		}
	})

	t.Run("a card at rest gets a place only when it has none", func(t *testing.T) {
		store, _ := open(t)
		home := FolderCanvas("site")
		first, second, third := canvasCard("site", "page:1.md", 1, 1), canvasCard("site", "page:2.md", 2, 2), canvasCard("site", "page:3.md", 3, 3)
		if placed := placeCards(t, store, home, cards(first), cards(second)); !slices.Equal(placed, cards(first, second)) {
			t.Fatalf("placed=%+v, want both", placed)
		}
		if placed := placeCards(t, store, home, nil, cards(canvasCard("site", "page:1.md", 9, 9), canvasCard("site", "page:2.md", 9, 9), third)); !slices.Equal(placed, cards(third)) {
			t.Fatalf("placed=%+v, want only the third", placed)
		}
		wantPlaces(t, store, home, first, second, third)
		if placed := placeCards(t, store, home, nil, cards(first)); len(placed) != 0 {
			t.Fatalf("placed=%+v, want none", placed)
		}
		second.X = 20
		placeCards(t, store, home, cards(second), nil)
		wantPlaces(t, store, home, first, second, third)
	})

	t.Run("two people at once", func(t *testing.T) {
		store, _ := open(t)
		home := FolderCanvas("site")
		one, two := canvasCard("site", "page:1.md", 1, 1), canvasCard("site", "page:2.md", 2, 2)
		finished := make(chan error, 1)
		changeGroups(t, store, "alice", func(ctx context.Context, tx *ProjectGroupTx) error {
			go func() {
				// bob drags the second card. His browser placed the first one elsewhere.
				finished <- store.ChangeProjectGroups(context.Background(), "bob", func(ctx context.Context, tx *ProjectGroupTx) error {
					_, err := tx.PlaceCards(ctx, home, cards(two), cards(canvasCard("site", "page:1.md", 50, 50)))
					return err
				})
			}()
			select {
			case err := <-finished:
				t.Errorf("the second change was stored during the first: %v", err)
				finished <- err
			case <-time.After(300 * time.Millisecond):
			}
			_, err := tx.PlaceCards(ctx, home, cards(one), cards(canvasCard("site", "page:2.md", 60, 60)))
			return err
		})
		if err := <-finished; err != nil {
			t.Fatal(err)
		}
		wantPlaces(t, store, home, one, two)
	})

	t.Run("a refused change stores nothing", func(t *testing.T) {
		store, _ := open(t)
		refused := errors.New("no")
		if err := store.ChangeProjectGroups(t.Context(), "alice", func(ctx context.Context, tx *ProjectGroupTx) error {
			if _, err := tx.PlaceCards(ctx, FolderCanvas("site"), cards(canvasCard("site", "", 1, 1)), nil); err != nil {
				t.Error(err)
			}
			return refused
		}); !errors.Is(err, refused) {
			t.Fatalf("error=%v, want the refusal", err)
		}
		wantPlaces(t, store, FolderCanvas("site"))
	})

	t.Run("a full change is stored in time, and a folder keeps its newest places", func(t *testing.T) {
		store, db := open(t)
		home := FolderCanvas("site")
		batch := func(name string, count int) []CanvasPlace {
			places := make([]CanvasPlace, count)
			for i := range places {
				places[i] = canvasCard("site", fmt.Sprintf("page:%s %04d.md", name, i), i, -i)
			}
			return places
		}
		age := func(name string, at int) {
			t.Helper()
			if _, err := db.Exec(`UPDATE factory_canvas_places SET moved_at_us=$1 WHERE item LIKE $2`, at, "page:"+name+"%"); err != nil {
				t.Fatal(err)
			}
		}
		oldest, old := batch("oldest", 1000), batch("old", MaxCanvasChange)
		placeCards(t, store, home, oldest, nil)
		placeCards(t, store, home, old, nil)
		placeCards(t, store, home, nil, batch("new", MaxCanvasChange))
		age("oldest", 2)
		age("old ", 3)
		// Another folder on the canvas and another canvas have their own limit.
		other := canvasCard("app", "", 1, 1)
		placeCards(t, store, home, cards(other), nil)
		placeCards(t, store, ProjectCanvas("plan"), cards(canvasCard("site", "", 1, 1)), nil)
		if got := readPlaces(t, store, home); len(got) != maxCanvasFolderPlaces+1 {
			t.Fatalf("%d places, want the limit and the other folder", len(got))
		}
		// The oldest card is named again and keeps its place, although it did not move.
		placeCards(t, store, home, batch("more", 3), oldest[:1])
		got := readPlaces(t, store, home)
		if len(got) != maxCanvasFolderPlaces+1 || !slices.Contains(got, oldest[0]) || slices.Contains(got, oldest[1]) || slices.Contains(got, oldest[3]) || !slices.Contains(got, oldest[4]) || !slices.Contains(got, old[0]) || !slices.Contains(got, other) {
			t.Fatalf("%d places, want the three oldest that were not named gone", len(got))
		}
		start := time.Now()
		placeCards(t, store, home, batch("last", MaxCanvasChange), nil)
		if took := time.Since(start); took > projectAccessTimeout/2 {
			t.Errorf("a full change took %s of the %s it has", took, projectAccessTimeout)
		}
		if got := readPlaces(t, store, home); len(got) != maxCanvasFolderPlaces+1 || slices.Contains(got, oldest[4]) || !slices.Contains(got, batch("last", 1)[0]) {
			t.Fatalf("%d places, want the last ones in and the oldest out", len(got))
		}
	})

	t.Run("cards are cleared one by one", func(t *testing.T) {
		store, _ := open(t)
		home := ProjectCanvas("plan")
		quote := canvasCard("site", `page:a "b" <c>.md`, 1, 1)
		stays, other := canvasCard("site", "page:stays.md", 2, 2), canvasCard("app", quote.Item, 3, 3)
		placeCards(t, store, home, cards(quote, stays, other), nil)
		placeCards(t, store, FolderCanvas("site"), cards(quote), nil)
		changeGroups(t, store, "alice", func(ctx context.Context, tx *ProjectGroupTx) error {
			err := tx.ClearCards(ctx, home, cards(quote))
			if canvas, err := tx.Canvas(ctx, home); err != nil || !slices.Equal(canvas.Places, cards(other, stays)) {
				t.Errorf("canvas=(%+v,%v), want the change so far", canvas, err)
			}
			return errors.Join(err, tx.ClearCards(ctx, home, nil))
		})
		wantPlaces(t, store, home, other, stays)
		wantPlaces(t, store, FolderCanvas("site"), quote)
	})

	t.Run("places go with their project and their folder", func(t *testing.T) {
		store, _ := open(t)
		plan, next := makeGroup(t, store, "alice", "Plan", "site", "app"), makeGroup(t, store, "alice", "Next", "docs")
		site, app, docs := canvasCard("site", "", 1, 1), canvasCard("app", "page:a.md", 2, 2), canvasCard("docs", "", 3, 3)
		placeCards(t, store, ProjectCanvas(plan), cards(site, app), nil)
		placeCards(t, store, ProjectCanvas(next), cards(docs), nil)
		placeCards(t, store, FolderCanvas("app"), cards(app), nil)
		move := func(alias, id string) {
			changeGroups(t, store, "alice", func(ctx context.Context, tx *ProjectGroupTx) error { return tx.PlaceFolder(ctx, alias, id, false) })
		}
		move("app", next)
		wantPlaces(t, store, ProjectCanvas(plan), site)
		move("app", plan)
		wantPlaces(t, store, ProjectCanvas(plan), site)
		wantPlaces(t, store, FolderCanvas("app"), app)
		placeCards(t, store, ProjectCanvas(plan), cards(app), nil)
		// A removed folder takes its places everywhere, so a new one of that name does not show the old pages.
		if err := store.RemoveProjectAccess(t.Context(), "app", "admin"); err != nil {
			t.Fatal(err)
		}
		wantPlaces(t, store, ProjectCanvas(plan), site)
		wantPlaces(t, store, FolderCanvas("app"))
		changeGroups(t, store, "alice", func(ctx context.Context, tx *ProjectGroupTx) error { return tx.Delete(ctx, plan) })
		wantPlaces(t, store, ProjectCanvas(plan))
		wantPlaces(t, store, ProjectCanvas(next), docs)
	})

	t.Run("a canvas tells who may read its requests", func(t *testing.T) {
		store, _ := open(t)
		created, _, err := store.(ThreadStore).CreateTicketAs("one", "alice", Ticket{Repository: "site", Task: "Paint"})
		if err != nil {
			t.Fatal(err)
		}
		id := created.Thread.ID
		placeCards(t, store, FolderCanvas("site"), cards(canvasCard("site", "request:"+id, 1, 1), canvasCard("site", "request:gone", 2, 2)), nil)
		_, _, canvas, err := store.StoredCanvas(t.Context(), FolderCanvas("site"))
		if want := map[string]ThreadReaders{id: {Submitter: "alice", Repository: "site"}}; err != nil || len(canvas.Places) != 2 || !reflect.DeepEqual(canvas.Requests, want) {
			t.Fatalf("canvas=(%+v,%v), want both places and only the readers %+v", canvas, err, want)
		}
	})

	t.Run("bad places are refused", func(t *testing.T) {
		store, _ := open(t)
		good := canvasCard("site", "page:a.md", 1, 1)
		tooMany := make([]CanvasPlace, MaxCanvasChange+1)
		for i := range tooMany {
			tooMany[i] = canvasCard("site", fmt.Sprintf("page:%d", i), 0, 0)
		}
		for name, places := range map[string][]CanvasPlace{
			"none":            nil,
			"too many":        tooMany,
			"no folder":       cards(canvasCard("", "", 0, 0)),
			"a long folder":   cards(canvasCard(strings.Repeat("a", maxAliasBytes+1), "", 0, 0)),
			"another prefix":  cards(canvasCard("site", "note:a", 0, 0)),
			"only the prefix": cards(canvasCard("site", "page:", 0, 0)),
			"a long item":     cards(canvasCard("site", "page:"+strings.Repeat("a", maxCanvasItemBytes-4), 0, 0)),
			"invalid text":    cards(canvasCard("site", "page:\xff", 0, 0)),
			"a control":       cards(canvasCard("site", "page:a\nb", 0, 0)),
			"far right":       cards(canvasCard("site", "", MaxCanvasCoordinate+1, 0)),
			"far up":          cards(canvasCard("site", "", 0, -MaxCanvasCoordinate-1)),
			"the same twice":  cards(good, canvasCard("site", "", 0, 0), canvasCard("site", "page:a.md", 2, 2)),
		} {
			err := store.ChangeProjectGroups(t.Context(), "alice", func(ctx context.Context, tx *ProjectGroupTx) error {
				_, err := tx.PlaceCards(ctx, FolderCanvas("site"), places, nil)
				return err
			})
			if !errors.Is(err, ErrInvalidInput) {
				t.Errorf("%s: error=%v, want ErrInvalidInput", name, err)
			}
		}
		if err := store.ChangeProjectGroups(t.Context(), "alice", func(ctx context.Context, tx *ProjectGroupTx) error {
			_, err := tx.PlaceCards(ctx, FolderCanvas("site"), cards(good), cards(good))
			return err
		}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("moved and at rest: error=%v, want ErrInvalidInput", err)
		}
		wantPlaces(t, store, FolderCanvas("site"))
		placeCards(t, store, FolderCanvas("site"), cards(canvasCard("site", "page:"+strings.Repeat("a", maxCanvasItemBytes-5), 0, 0)), nil)
	})

	t.Run("a canvas that cannot be read is an error", func(t *testing.T) {
		store, db := open(t)
		if _, err := db.Exec(`DROP TABLE factory_canvas_places`); err != nil {
			t.Fatal(err)
		}
		if access, groups, canvas, err := store.StoredCanvas(t.Context(), FolderCanvas("site")); err == nil || access.AllOpen || groups != nil || canvas.Places != nil {
			t.Fatalf("(%+v,%+v,%+v,%v), want an error and nothing open", access, groups, canvas, err)
		}
		if err := store.CloseStore(); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := store.StoredCanvas(t.Context(), FolderCanvas("site")); !errors.Is(err, ErrManagerClosed) {
			t.Fatalf("error=%v, want ErrManagerClosed", err)
		}
	})
}

func TestMemoryStoreKeepsNoCanvas(t *testing.T) {
	manager, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	if _, _, canvas, err := manager.StoredCanvas(t.Context(), FolderCanvas("site")); !errors.Is(err, ErrProjectGroupsUnsupported) || canvas.Places != nil {
		t.Fatalf("canvas=(%+v,%v), want ErrProjectGroupsUnsupported", canvas, err)
	}
}

func TestSQLiteCanvasSurvivesARestart(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "canvas.db")
	want := cards(canvasCard("app", "", 1, 2), canvasCard("app", "page:a.md", -3, 4))
	for _, first := range []bool{true, false} {
		store, err := OpenSQLiteStore(path, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		if first {
			placeCards(t, store, FolderCanvas("app"), want, nil)
		}
		wantPlaces(t, store, FolderCanvas("app"), want...)
		if err := store.CloseStore(); err != nil {
			t.Fatal(err)
		}
	}
}
