package restjobs

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func liveStep(rev int) json.RawMessage { return json.RawMessage(fmt.Sprintf(`{"rev":%d}`, rev)) }

func liveStepRevs(t *testing.T, page LivePage) []int {
	t.Helper()
	revs := make([]int, 0, len(page.Steps))
	for _, data := range page.Steps {
		var step struct{ Rev int }
		if err := json.Unmarshal(data, &step); err != nil {
			t.Fatal(err)
		}
		revs = append(revs, step.Rev)
	}
	return revs
}

// runLivePageContract holds every store backend to the same live page rules.
func runLivePageContract(t *testing.T, store LivePageStore) {
	t.Helper()
	if _, found, err := store.LoadLivePage("plan", "pages/a.md"); err != nil || found {
		t.Fatalf("empty load found=%v err=%v", found, err)
	}
	// A step needs a kept state to belong to.
	if err := store.AppendLivePageStep("plan", "pages/a.md", 1, liveStep(1)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("orphan step error = %v", err)
	}
	if err := store.SaveLivePageState("", "pages/a.md", 0, json.RawMessage(`{}`)); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty notebook error = %v", err)
	}
	if err := store.SaveLivePageState("plan", "pages/a.md", 0, json.RawMessage(`{"text":"a"}`)); err != nil {
		t.Fatal(err)
	}
	for rev := 1; rev <= 3; rev++ {
		if err := store.AppendLivePageStep("plan", "pages/a.md", rev, liveStep(rev)); err != nil {
			t.Fatal(err)
		}
	}
	// A step written again at its revision replaces the first.
	if err := store.AppendLivePageStep("plan", "pages/a.md", 3, json.RawMessage(`{"rev":3,"again":true}`)); err != nil {
		t.Fatal(err)
	}
	page, found, err := store.LoadLivePage("plan", "pages/a.md")
	if err != nil || !found || page.Rev != 0 || string(page.State) != `{"text":"a"}` || fmt.Sprint(liveStepRevs(t, page)) != "[1 2 3]" {
		t.Fatalf("load %+v found=%v err=%v", page, found, err)
	}
	var third struct{ Again bool }
	if err := json.Unmarshal(page.Steps[2], &third); err != nil || !third.Again {
		t.Fatalf("third step %s", page.Steps[2])
	}
	// Another page is its own.
	if _, found, _ := store.LoadLivePage("plan", "pages/b.md"); found {
		t.Fatal("another page found")
	}

	// A new state keeps the steps the log may still need, up to its revision.
	if err := store.SaveLivePageState("plan", "pages/a.md", 2, json.RawMessage(`{"text":"b"}`)); err != nil {
		t.Fatal(err)
	}
	page, _, _ = store.LoadLivePage("plan", "pages/a.md")
	if page.Rev != 2 || string(page.State) != `{"text":"b"}` || fmt.Sprint(liveStepRevs(t, page)) != "[1 2]" {
		t.Fatalf("after state %+v %v", page, liveStepRevs(t, page))
	}
	for rev := 3; rev <= LivePageKeptSteps+5; rev++ {
		if err := store.AppendLivePageStep("plan", "pages/a.md", rev, liveStep(rev)); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveLivePageState("plan", "pages/a.md", LivePageKeptSteps+5, json.RawMessage(`{"text":"c"}`)); err != nil {
		t.Fatal(err)
	}
	page, _, _ = store.LoadLivePage("plan", "pages/a.md")
	if revs := liveStepRevs(t, page); len(revs) != LivePageKeptSteps || revs[0] != 6 || revs[len(revs)-1] != LivePageKeptSteps+5 {
		t.Fatalf("bounded steps %d from %d", len(revs), revs[0])
	}

	if err := store.DeleteLivePage("plan", "pages/a.md"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.LoadLivePage("plan", "pages/a.md"); err != nil || found {
		t.Fatalf("deleted page found=%v err=%v", found, err)
	}
	if err := store.AppendLivePageStep("plan", "pages/a.md", 1, liveStep(1)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("step after delete error = %v", err)
	}

	delegation := LiveDelegation{ID: "d-1", Notebook: "plan", Page: "pages/a.md", JobID: "job-1", Status: "queued", Delegation: json.RawMessage(`{"id":"d-1","status":"queued"}`)}
	if err := store.SaveLiveDelegation(delegation); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveLiveDelegation(LiveDelegation{ID: "d-0", Notebook: "plan", Page: "pages/b.md", JobID: "job-0", Status: "done", Delegation: json.RawMessage(`{"id":"d-0"}`)}); err != nil {
		t.Fatal(err)
	}
	delegation.Status, delegation.Delegation = "working", json.RawMessage(`{"id":"d-1","status":"working"}`)
	if err := store.SaveLiveDelegation(delegation); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveLiveDelegation(LiveDelegation{ID: "d-2"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("incomplete delegation error = %v", err)
	}
	listed, err := store.ListLiveDelegations()
	if err != nil || len(listed) != 2 || listed[0].ID != "d-0" || listed[1].Status != "working" || listed[1].JobID != "job-1" || listed[1].Page != "pages/a.md" {
		t.Fatalf("listed %+v err=%v", listed, err)
	}
	var kept struct{ Status string }
	if err := json.Unmarshal(listed[1].Delegation, &kept); err != nil || kept.Status != "working" {
		t.Fatalf("kept delegation %s", listed[1].Delegation)
	}
	if err := store.DeleteLiveDelegation("d-0"); err != nil {
		t.Fatal(err)
	}
	if listed, _ := store.ListLiveDelegations(); len(listed) != 1 || listed[0].ID != "d-1" {
		t.Fatalf("after delete %+v", listed)
	}
}

// runLivePageCommentContract holds every store backend to the same page comment rules. It leaves one
// comment on pages/c.md.
func runLivePageCommentContract(t *testing.T, store LivePageStore) {
	t.Helper()
	list := func(page string) string {
		t.Helper()
		comments, err := store.ListLivePageComments("plan", page)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%s", comments)
	}
	if got := list("pages/a.md"); got != "[]" {
		t.Fatalf("empty list %s", got)
	}
	for _, bad := range []error{
		store.SaveLivePageComment("", "pages/a.md", "pc-1", json.RawMessage(`{}`)),
		store.SaveLivePageComment("plan", "pages/a.md", "", json.RawMessage(`{}`)),
		store.SaveLivePageComment("plan", "pages/a.md", "pc-1", json.RawMessage(`{`)),
	} {
		if !errors.Is(bad, ErrInvalidInput) {
			t.Fatalf("bad comment error = %v", bad)
		}
	}
	for _, row := range []struct{ page, id, comment string }{
		{"pages/a.md", "pc-2", `{"n":2}`}, {"pages/a.md", "pc-1", `{"n":1}`}, {"pages/b.md", "pc-1", `{"n":3}`}, {"pages/a.md", "pc-1", `{"n":"é😀"}`}, {"pages/c.md", "pc-1", `{"n":4}`},
	} {
		if err := store.SaveLivePageComment("plan", row.page, row.id, json.RawMessage(row.comment)); err != nil {
			t.Fatal(err)
		}
	}
	if got := list("pages/a.md"); got != `[{"n":"é😀"} {"n":2}]` {
		t.Fatalf("listed %s", got)
	}
	// The comments need no kept page state, and outlive one that is deleted.
	if err := store.SaveLivePageState("plan", "pages/a.md", 0, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteLivePage("plan", "pages/a.md"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.DeleteLivePageComment("plan", "pages/a.md", "pc-1"); err != nil {
			t.Fatal(err)
		}
	}
	if a, b := list("pages/a.md"), list("pages/b.md"); a != `[{"n":2}]` || b != `[{"n":3}]` {
		t.Fatalf("after deletes %s %s", a, b)
	}
}

func TestLivePageStoreMemory(t *testing.T) {
	store := testManager(t, testConfig())
	runLivePageContract(t, store)
	runLivePageCommentContract(t, store)
}

func TestLivePageStoreSQLiteSurvivesReopening(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "live.db")
	store, err := OpenSQLiteServerStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	runLivePageContract(t, store)
	runLivePageCommentContract(t, store)
	if err := store.SaveLivePageState("plan", "pages/c.md", 4, json.RawMessage(`{"text":"kept"}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendLivePageStep("plan", "pages/c.md", 5, liveStep(5)); err != nil {
		t.Fatal(err)
	}
	store.CloseStore()
	if err := store.SaveLivePageState("plan", "pages/c.md", 5, json.RawMessage(`{}`)); !errors.Is(err, ErrManagerClosed) {
		t.Fatalf("closed store error = %v", err)
	}
	if err := store.SaveLivePageComment("plan", "pages/c.md", "pc-1", json.RawMessage(`{}`)); !errors.Is(err, ErrManagerClosed) {
		t.Fatalf("closed store comment error = %v", err)
	}

	reopened, err := OpenSQLiteServerStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.CloseStore()
	page, found, err := reopened.LoadLivePage("plan", "pages/c.md")
	if err != nil || !found || page.Rev != 4 || string(page.State) != `{"text":"kept"}` || fmt.Sprint(liveStepRevs(t, page)) != "[5]" {
		t.Fatalf("reopened %+v found=%v err=%v", page, found, err)
	}
	if comments, err := reopened.ListLivePageComments("plan", "pages/c.md"); err != nil || len(comments) != 1 || string(comments[0]) != `{"n":4}` {
		t.Fatalf("reopened comments %s err=%v", comments, err)
	}
	if listed, err := reopened.ListLiveDelegations(); err != nil || len(listed) != 1 || listed[0].ID != "d-1" {
		t.Fatalf("reopened delegations %+v err=%v", listed, err)
	}
}

func TestLivePageStorePostgres(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL live page coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	store, err := NewPostgresStore(scopedPostgresDB(t, admin, dsn), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runLivePageContract(t, store)
	runLivePageCommentContract(t, store)
}
