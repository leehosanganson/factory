package restapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// lostLinks is a store that cannot put an asset on a ticket for as many times as lost says.
type lostLinks struct {
	approvalStore
	restjobs.AssetIDStore
	lost int
}

func (s *lostLinks) LinkThreadAsset(ctx context.Context, id string, asset restjobs.ThreadAsset) error {
	if s.lost > 0 {
		s.lost--
		return errors.New("store unavailable")
	}
	return s.approvalStore.LinkThreadAsset(ctx, id, asset)
}

func TestKeptPagesOnTheTicketMemory(t *testing.T) {
	testKeptPagesOnTheTicket(t, func(t *testing.T) approvalStore { return newTestManager(t, managerConfig(4, 64, 8)) })
}

func TestKeptPagesOnTheTicketSQLite(t *testing.T) {
	testKeptPagesOnTheTicket(t, func(t *testing.T) approvalStore {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "kept.db"), managerConfig(4, 64, 8))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.CloseStore() })
		return store
	})
}

func TestPostgresKeptPagesOnTheTicket(t *testing.T) {
	testKeptPagesOnTheTicket(t, func(t *testing.T) approvalStore {
		store, _ := newPostgresRemoteWorkerHTTPFixture(t)
		return store
	})
}

func testKeptPagesOnTheTicket(t *testing.T, open func(*testing.T) approvalStore) {
	const added = `{"done":true,"changed":["Trip.md"],"added":["Trip.md","../x.md","map.png"],"renamed":[{"from":"old.md","to":"New name.md"}]}`
	start := func(t *testing.T) (*keepBench, *lostLinks) {
		store := open(t)
		b := newKeepBench(t, store)
		links := &lostLinks{approvalStore: store, AssetIDStore: store.(restjobs.AssetIDStore)}
		b.h.manager, b.renamed = links, added
		b.listed = `{"pages":[{"file":"Trip.md","title":"Trip"}]}`
		b.changes = []restjobs.ChangedFile{{Path: "pages/New name.md"}, {Path: "pages/Trip.md", Added: 1}, {Path: "pages/map.png", Binary: true}, {Path: "pages/plan.md", Added: 1}}
		return b, links
	}
	// expect checks that the ticket has the page or, for no job, nothing.
	expect := func(t *testing.T, b *keepBench, job string) {
		t.Helper()
		got, err := b.store.ThreadAssets(t.Context(), b.ticket)
		if err != nil {
			t.Fatal(err)
		}
		if job == "" {
			if len(got) != 0 {
				t.Fatalf("assets = %+v, want none", got)
			}
			return
		}
		if len(got) != 1 || assetID(got[0].Number) != b.h.pageAssetID("plan", "Trip.md") || got[0].Origin != restjobs.ThreadAssetRun || got[0].AddedByKind != "agent" || got[0].JobID != job {
			t.Fatalf("assets = %+v, want the new page by run %s", got, job)
		}
	}
	for name, press := range map[string][2]string{
		"all": {"keep", ""}, "rest": {"keep", `{"skip_pages_with_problems":true}`},
		"factory": {"choose", `{"choice":"factory"}`}, "both": {"choose", `{"choice":"both"}`},
	} {
		t.Run(name+", a lost link and a taken off page", func(t *testing.T) {
			b, links := start(t)
			job := b.result("alice", "Plan")
			links.lost = 1
			b.must(alice, job, press[0], press[1], http.StatusOK)
			b.expect(restjobs.ThreadStateDone, "alice")
			expect(t, b, "")
			// Pressing again repairs it, also on the ticket that is done now.
			b.press(alice, job, press[0], press[1])
			expect(t, b, job)
			number, _ := assetNumber(b.h.pageAssetID("plan", "Trip.md"))
			if err := b.store.RemoveThreadAssetAs(b.ticket, "alice", false, number); err != nil {
				t.Fatal(err)
			}
			b.press(alice, job, press[0], press[1])
			expect(t, b, "")
		})
	}
	t.Run("a teammate cannot see a mention of a hidden ticket", func(t *testing.T) {
		b, _ := start(t)
		target, _, err := b.store.CreateTicketAs("hidden", "alice", restjobs.Ticket{Repository: "hidden", Task: "secret"})
		if err != nil {
			t.Fatal(err)
		}
		id := b.h.ticketAssetID(target.Thread.ID)
		b.result("alice", "Plan")
		_, err = b.store.AddComment(t.Context(), restjobs.Comment{ThreadID: b.ticket, Key: "link", Author: "alice", Body: "[page](#asset/" + id + ")", RecordOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := b.store.GetThread(b.ticket)
		if err != nil {
			t.Fatal(err)
		}
		for who, want := range map[string]int{"alice": 1, "bob": 0} {
			reader := b.h.viewerOf(restserver.Principal{ID: who, Role: "submitter"})
			reader.teammate = true
			lines, err := b.h.threadAssets(t.Context(), reader, snapshot, nil)
			if err != nil || len(lines) != want {
				t.Errorf("%s: got %+v, %v", who, lines, err)
			}
		}
	})
	t.Run("nothing new", func(t *testing.T) {
		b, _ := start(t)
		b.must(alice, b.result("alice", "One"), "discard", "", http.StatusOK)
		b.must(alice, b.result("alice", "Two"), "choose", `{"choice":"mine"}`, http.StatusOK)
		expect(t, b, "")
		b.renamed = "" // A Worker built before this.
		job := b.result("alice", "Three")
		b.must(alice, job, "keep", "", http.StatusOK)
		expect(t, b, job)
	})
	t.Run("only the edited and renamed pages actually kept", func(t *testing.T) {
		b, _ := start(t)
		b.renamed = `{"changed":["New name.md","plan.md","Trip.md","Other.md"],"renamed":[{"from":"old.md","to":"New name.md"}]}`
		b.listed = `{"pages":[{"file":"New name.md"},{"file":"plan.md"},{"file":"Other.md"}]}`
		before := b.h.pageAssetID("plan", "old.md")
		job := b.result("alice", "Edit")
		b.must(alice, job, "keep", "", http.StatusOK)
		got, err := b.store.ThreadAssets(t.Context(), b.ticket)
		if err != nil || len(got) != 2 || assetID(got[1].Number) != before || assetID(got[0].Number) != b.h.pageAssetID("plan", "plan.md") {
			t.Fatalf("kept %+v: %v", got, err)
		}
	})
	t.Run("a page past the end of a long list", func(t *testing.T) {
		b, _ := start(t)
		b.listed = `{"pages":[{"file":"plan.md"}],"truncated":true}`
		b.renamed = `{"changed":["Trip.md"]}`
		job := b.result("alice", "Plan")
		b.must(alice, job, "keep", "", http.StatusOK)
		expect(t, b, job)
	})
	t.Run("names the run did not change", func(t *testing.T) {
		b, links := start(t)
		// The notebook has these pages, or could have them, but only one is in the changes of the run.
		var names []string
		for i := range 5000 {
			names = append(names, fmt.Sprintf(`"Other %d.md"`, i))
		}
		b.renamed = `{"added":["Private.md","Trip.md","Trip.md",` + strings.Join(names, ",") + `]}`
		job := b.result("alice", "Plan")
		b.must(alice, job, "keep", "", http.StatusOK)
		expect(t, b, job)
		// The next new number says how many the Keep gave out: only one.
		number, _ := assetNumber(b.h.pageAssetID("plan", "Trip.md"))
		private := restjobs.AssetRef{Kind: restjobs.AssetPage, Ref: "plan/Private.md"}
		if numbers, err := links.AssetNumbers(t.Context(), []restjobs.AssetRef{private}); err != nil || numbers[private] != number+1 {
			t.Fatalf("the next number is %d after %d: %v", numbers[private], number, err)
		}
	})
	t.Run("a hand choice with a new key", func(t *testing.T) {
		b, links := start(t)
		job := b.result("alice", "Plan")
		links.lost = 1
		b.must(alice, job, "choose", `{"choice":"both"}`, http.StatusOK)
		// Another choice has another key. The Worker refuses it and names no pages.
		b.must(alice, job, "choose", `{"choice":"factory"}`, http.StatusConflict)
		expect(t, b, "")
		b.must(alice, job, "keep", "", http.StatusConflict)
		expect(t, b, job)
	})
	t.Run("a hand choice sent again after the pages went back", func(t *testing.T) {
		b, _ := start(t)
		shown := func() int {
			t.Helper()
			thread, err := b.store.GetThread(b.ticket)
			if err != nil {
				t.Fatal(err)
			}
			lines, err := b.h.threadAssets(t.Context(), b.h.viewerOf(alice), thread, nil)
			if err != nil {
				t.Fatal(err)
			}
			return len(lines)
		}
		job := b.result("alice", "Plan")
		b.listed = `{"pages":[{"file":"Trip.md","title":"Trip"}]}`
		b.must(alice, job, "choose", `{"choice":"both"}`, http.StatusOK)
		if shown() != 1 {
			t.Fatal("the kept page is not on the ticket")
		}
		b.must(alice, job, "restore-before", "", http.StatusOK)
		b.listed = `{"pages":[]}`
		b.must(alice, job, "choose", `{"choice":"both"}`, http.StatusOK)
		if shown() != 0 {
			t.Fatal("the ticket shows a page that is gone")
		}
	})
	t.Run("only the ticket of the run", func(t *testing.T) {
		b, _ := start(t)
		b.result("alice", "Other")
		other := b.ticket
		b.ticket = ""
		first, _, err := b.store.AdmitThreadAs("second", "alice", restjobs.Request{Repository: "plan", Task: "Mine"})
		if err != nil {
			t.Fatal(err)
		}
		b.ticket = first.Thread.ID
		b.finish(restjobs.StatusSucceeded)
		b.must(keepAdmin, first.Jobs[0].ID, "keep", "", http.StatusOK)
		expect(t, b, first.Jobs[0].ID)
		b.ticket = other
		expect(t, b, "")
	})
	t.Run("a combine", func(t *testing.T) {
		b, _ := start(t)
		original := b.result("alice", "Plan")
		job, _, err := b.store.AdmitAs("combine", "alice", restjobs.Request{Repository: "plan", Task: notebookCombineTask, Combine: &restjobs.Combine{Result: original, Original: original, Request: "Plan"}})
		if err != nil {
			t.Fatal(err)
		}
		b.finish(restjobs.StatusSucceeded)
		b.must(alice, job.ID, "keep", "", http.StatusOK)
		expect(t, b, job.ID)
	})
	t.Run("a run without a ticket", func(t *testing.T) {
		b, _ := start(t)
		job, _, err := b.store.AdmitAs("alone", "alice", restjobs.Request{Repository: "plan", Task: "Plan"})
		if err != nil {
			t.Fatal(err)
		}
		b.finish(restjobs.StatusSucceeded)
		b.must(alice, job.ID, "keep", "", http.StatusOK)
	})
	t.Run("a ticket that is gone", func(t *testing.T) {
		b, _ := start(t)
		if err := b.h.linkMade(t.Context(), unknownID, restjobs.ThreadAsset{}, restjobs.AssetRef{Kind: restjobs.AssetPage, Ref: "plan/Trip.md"}); err != nil {
			t.Fatal(err)
		}
	})
}

// handInLinks is lostLinks for the store that takes a hand-in.
type handInLinks struct {
	*restjobs.PostgresStore
	lost int
}

func (s *handInLinks) LinkThreadAsset(ctx context.Context, id string, asset restjobs.ThreadAsset) error {
	if s.lost > 0 {
		s.lost--
		return errors.New("store unavailable")
	}
	return s.PostgresStore.LinkThreadAsset(ctx, id, asset)
}

// wantLinks checks which assets the run put on the ticket, by kind and in the order they were made.
func (test *handInTest) wantLinks(claim postgresHTTPWorkerClaim, thread string, kinds ...string) []restjobs.ThreadAsset {
	test.Helper()
	assets, err := test.store.ThreadAssets(test.Context(), thread)
	if err != nil {
		test.Fatal(err)
	}
	slices.Reverse(assets)
	got := []string{}
	for _, asset := range assets {
		ref, err := test.store.AssetByNumber(test.Context(), asset.Number)
		if err != nil {
			test.Fatal(err)
		}
		got = append(got, ref.Kind)
		if asset.Origin != restjobs.ThreadAssetRun || asset.AddedBy != "pi" || asset.AddedByKind != "agent" || asset.AddedByName != "Product" || asset.JobID != claim.Job.ID {
			test.Errorf("asset = %+v", asset)
		}
	}
	if !slices.Equal(got, kinds) {
		test.Fatalf("assets = %q, want %q", got, kinds)
	}
	return assets
}

func TestPostgresHandInIsOnTheTicket(t *testing.T) {
	test := newHandInTest(t)
	other, _, err := test.store.CreateTicketAs("other", "alice", restjobs.Ticket{Repository: "widget", Task: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	claim, thread := test.run()
	test.finished(claim, handedIn()...)
	made := test.wantLinks(claim, thread, restjobs.AssetPage, restjobs.AssetTicket)
	test.wantLinks(claim, other.Thread.ID)
	// The same finish again does not put back what a person took off.
	if err := test.store.RemoveThreadAssetAs(thread, "alice", false, made[0].Number); err != nil {
		t.Fatal(err)
	}
	test.restart()
	test.finished(claim, handedIn()...)
	test.wantLinks(claim, thread, restjobs.AssetTicket)
}

func TestPostgresHandInOfAMentionIsOnTheTicket(t *testing.T) {
	test := newHandInTest(t)
	claim, thread, _ := test.mention("admin")
	test.finished(claim, handedIn()...)
	test.wantLinks(claim, thread, restjobs.AssetPage, restjobs.AssetTicket)
}

// Bob may comment on the ticket and not change it. The ticket still records what his mention made, for those who may open
// it.
func TestPostgresHandInOfACommenterIsOnTheTicket(t *testing.T) {
	test := newHandInTest(t)
	other, _, err := test.store.CreateTicketAs("other", "bob", restjobs.Ticket{Repository: "widget", Task: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := test.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "plan", Limited: true, Members: []string{"bob"}, KnownAliases: []string{"widget", "plan"}, ChangedBy: "admin"}); err != nil {
		t.Fatal(err)
	}
	claim, thread, _ := test.mention("bob")
	bob := test.h.viewerOf(restserver.Principal{ID: "bob", Role: "submitter"})
	if _, err := bob.OwnThread(thread); !errors.Is(err, restjobs.ErrNotFound) {
		t.Fatalf("bob may change the ticket: %v", err)
	}
	test.finished(claim, handedIn()[0])
	test.wantLinks(claim, thread, restjobs.AssetPage)
	test.wantLinks(claim, other.Thread.ID)

	test.notes.listed = `{"pages":[{"file":"Build the [smallest] version.md","title":"Build"}]}`
	snapshot, err := test.store.GetThread(thread)
	if err != nil {
		t.Fatal(err)
	}
	for person, want := range map[string]int{"bob": 1, "alice": 0} {
		reader := test.h.viewerOf(restserver.Principal{ID: person, Role: "submitter"})
		if lines, err := test.h.threadAssets(t.Context(), reader, snapshot, nil); err != nil || len(lines) != want {
			t.Errorf("%s sees %+v, want %d: %v", person, lines, want, err)
		}
	}
}

// The store fails between making an asset and putting it on the ticket. The Worker sends the finish again.
func TestPostgresHandInRepairsALostLink(t *testing.T) {
	for _, files := range [][]restjobs.HandInFile{handedIn(), {handedIn()[1], handedIn()[0]}} {
		test := newHandInTest(t)
		claim, thread := test.run()
		test.h.manager = &handInLinks{PostgresStore: test.store, lost: 1}
		if code, _ := test.finish(claim, "succeeded", files...); code != http.StatusServiceUnavailable {
			t.Fatalf("finish = %d", code)
		}
		if job, _ := test.store.Get(claim.Job.ID); job.Status != restjobs.StatusRunning {
			t.Fatalf("the run is %s before its hand-in is decided", job.Status)
		}
		test.wantLinks(claim, thread)
		test.restart()
		test.finished(claim, files...)
		if made := test.tickets(thread); len(made) != 1 || len(test.notes.pages) != 1 {
			t.Fatalf("made %d tickets and %d notes", len(made), len(test.notes.pages))
		}
		kinds := []string{restjobs.AssetPage, restjobs.AssetTicket}
		if files[0].Kind == restjobs.HandInTicket {
			slices.Reverse(kinds)
		}
		test.wantLinks(claim, thread, kinds...)
	}
}

func TestPostgresHandInEndsWithoutALink(t *testing.T) {
	test := newHandInTest(t)
	claim, thread := test.run()
	test.h.manager = &handInLinks{PostgresStore: test.store, lost: 3}
	if code, _ := test.finish(claim, "succeeded", handedIn()...); code != http.StatusServiceUnavailable {
		t.Fatalf("finish = %d", code)
	}
	patience := handInPatience
	handInPatience = time.Nanosecond
	t.Cleanup(func() { handInPatience = patience })
	answer := test.finished(claim, handedIn()...)
	if strings.Contains(answer, "Not made") {
		t.Fatalf("answer: %s", answer)
	}
	test.checkMade(answer, thread, "alice")
	test.wantLinks(claim, thread)
}

func TestAgentTicketNeedsTheRightToChangeIt(t *testing.T) {
	w := newListWorld(t)
	agent := ActingAgent{ID: "key-1", Name: "Claude"}
	page := w.assetID(restjobs.AssetPage, openNotebook+"/plan.md")
	mine, hidden := w.todo("bob", "widget", "Plant the beds"), w.todo("bob", limitedProject, leakMarker)
	ticket := func(id string) string { return w.assetID(restjobs.AssetTicket, id) }
	link, err := w.handler.AgentTicket(t.Context(), restserver.Principal{ID: "bob", Role: "submitter"}, agent, strings.ToLower(ticket(mine)))
	w.check(err)
	late, err := w.handler.AgentTicket(t.Context(), restserver.Principal{ID: "bob", Role: "submitter"}, agent, ticket(hidden))
	w.check(err)
	w.limit("alice")
	for name, ask := range map[string][2]string{
		"another person's": {"dana", ticket(mine)}, "hidden": {"bob", ticket(hidden)}, "unknown": {"bob", "A-999999"},
		"malformed": {"bob", mine}, "a page": {"bob", page},
	} {
		if link, err := w.handler.AgentTicket(t.Context(), restserver.Principal{ID: ask[0], Role: "submitter"}, agent, ask[1]); link != nil || !errors.Is(err, restjobs.ErrNotFound) {
			t.Errorf("%s ticket: %v, want not found", name, err)
		}
	}
	if err := late(t.Context(), page); !errors.Is(err, restjobs.ErrNotFound) {
		t.Errorf("link after the project closed: %v", err)
	}
	w.wantLines(adminHere, hidden)
	if err := link(t.Context(), ""); err == nil {
		t.Error("an asset without an ID was linked")
	}
	w.check(link(t.Context(), page))
	lines := w.wantLines(bobHere, mine, "page: Plan the beds by Claude")
	if *lines[0].By != (assetAdder{Name: "Claude", Kind: "agent"}) {
		t.Errorf("by = %+v", lines[0].By)
	}
}
