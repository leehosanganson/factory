package restapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// handInLinks is a store that cannot put an asset on a ticket for as many times as lost says.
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
