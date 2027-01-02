package restapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type measuredBlockers struct {
	*restjobs.LocalManager
	reads    int
	failList bool
}

func (m *measuredBlockers) GetThreadForPrincipal(id, person string) (restjobs.ThreadSnapshot, error) {
	m.reads++
	return m.LocalManager.GetThreadForPrincipal(id, person)
}
func (m *measuredBlockers) ReadyStarts(ctx context.Context) ([]restjobs.PendingStart, error) {
	if m.failList {
		return nil, errors.New("private storage failure")
	}
	return m.LocalManager.ReadyStarts(ctx)
}
func (m *measuredBlockers) ReleaseStart(restjobs.PendingStart, string) error {
	return errors.New("private release failure")
}

func TestTicketBlockerReads(t *testing.T) {
	h, m := ticketHandler(t)
	defer m.Close()
	create := func(key string) string {
		return createTicket(t, h, key, `{"task":"Check","repository":"widget","start":false}`).Thread.ID
	}
	a, b, c := create("first"), create("second"), create("third")
	for _, id := range []string{a, b} {
		if err := m.SetBlockerAs(id, c, "alice", false, true); err != nil {
			t.Fatal(err)
		}
	}
	store := &measuredBlockers{LocalManager: m}
	h.manager = store
	for _, user := range []string{"alice", "bob"} {
		store.reads = 0
		fields, err := h.viewerOf(restserver.Principal{ID: user, Role: "submitter"}).blockerFields(t.Context(), []string{a, b})
		if err != nil || store.reads != 1 || fields[a].BlockedByTitle != fields[b].BlockedByTitle || (fields[a].BlockedByTitle != "") != (user == "alice") {
			t.Errorf("%s: %v; %d reads; %v", user, fields, store.reads, err)
		}
	}
	assignAgent(t, h, a, "codex", namedPrincipalToken("alice"), "pending", 200)
	if _, err := m.CompleteThreadAs(c, "alice", false); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	for _, list := range []bool{true, false} {
		store.failList = list
		for range 4 {
			h.drainStarts(t.Context())
		}
	}
	if strings.Count(buf.String(), "\n") != 2 || strings.Contains(buf.String(), "private") || strings.Contains(buf.String(), a) || !strings.Contains(buf.String(), "read") || !strings.Contains(buf.String(), "release") {
		t.Fatalf("log %q", buf.String())
	}
}

type unreadBlockers struct{ *restjobs.LocalManager }

func (unreadBlockers) Blockers(context.Context, []string) (map[string]restjobs.BlockerLinks, error) {
	return nil, errors.New("unavailable")
}

func TestTicketBlockersFailClosed(t *testing.T) {
	h, m := ticketHandler(t)
	defer m.Close()
	a := createTicket(t, h, "test", `{"task":"Check","repository":"widget","start":false}`).Thread.ID
	h.manager = unreadBlockers{m}
	for _, path := range []string{"/v1/threads", "/v1/threads/" + a, "/v1/threads/" + a + "/blockers"} {
		r := keyedRequest(h, "GET", path, "", namedPrincipalToken("alice"), "")
		if r.Code < 500 || strings.Contains(r.Body.String(), "blocked_count") {
			t.Fatalf("%s: %d %s", path, r.Code, r.Body.String())
		}
	}
}

func TestTicketBlockersRecheck(t *testing.T) {
	for _, reason := range []string{restjobs.NeedsAssignment, restjobs.CannotStart} {
		t.Run(reason, func(t *testing.T) {
			h, m := ticketHandler(t)
			defer m.Close()
			a := createTicket(t, h, "a", `{"task":"Publish","repository":"widget","start":false}`).Thread.ID
			b := createTicket(t, h, "b", `{"task":"Check","repository":"widget","start":false}`).Thread.ID
			if err := m.SetBlockerAs(a, b, "alice", false, true); err != nil {
				t.Fatal(err)
			}
			assignAgent(t, h, a, "codex", namedPrincipalToken("alice"), "pending", 200)
			if reason == restjobs.NeedsAssignment {
				delete(h.harness.agents, "codex")
				h.harness.removed = map[string]removedAgent{"codex": {label: "Codex"}}
			} else {
				h.config.LivePeople = func() []Person { return nil }
			}
			if _, err := m.CompleteThreadAs(b, "alice", false); err != nil {
				t.Fatal(err)
			}
			h.drainStarts(t.Context())
			links, err := m.Blockers(t.Context(), []string{a})
			if err != nil || links[a].Reason != reason || links[a].Pending {
				t.Fatalf("%+v %v", links, err)
			}
			if n, _ := jobCount(m); n != 0 {
				t.Fatal("invalid start ran")
			}
		})
	}
}

func TestTicketBlockers(t *testing.T) {
	h, m := ticketHandler(t)
	defer m.Close()
	alice, bob := namedPrincipalToken("alice"), namedPrincipalToken("bob")
	call := func(method, path, body, token string, status int) string {
		t.Helper()
		r := keyedRequest(h, method, path, body, token, "")
		if r.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, r.Code, r.Body.String())
		}
		return r.Body.String()
	}
	a := createTicket(t, h, "publish", `{"task":"Publish","owner":"bob","repository":"widget","start":false}`).Thread.ID
	long := "SecretTitle" + strings.Repeat("word", 26)
	b := createTicket(t, h, "test", `{"task":"`+long+`","repository":"widget","start":false}`).Thread.ID
	c := createTicket(t, h, "review", `{"task":"Review","repository":"widget","start":false}`).Thread.ID
	path := "/v1/threads/" + a
	links := path + "/blockers"
	if body := call("GET", links, "", alice, 200); !strings.Contains(body, `"blockers":[]`) {
		t.Fatal(body)
	}
	call("PUT", links+"/bad", "", alice, 400)
	call("PUT", links+"/"+a, "", alice, 409)
	call("PUT", links+"/"+b, "", bob, 404)
	call("PUT", links+"/"+b, "", alice, 200)
	call("PUT", links+"/"+b, "", alice, 200)
	call("PUT", "/v1/threads/"+b+"/blockers/"+a, "", alice, 409)
	if body := call("GET", "/v1/threads/"+b+"/blockers", "", alice, 200); !strings.Contains(body, a) {
		t.Fatal(body)
	}
	for _, p := range []string{path, "/v1/threads"} {
		if body := call("GET", p, "", alice, 200); !strings.Contains(body, `"blocked_by_title":"SecretTitle`) {
			t.Fatal(body)
		}
	}
	for _, p := range []string{path, "/v1/threads", links, path + "/entries"} {
		if body := call("GET", p, "", bob, 200); strings.Contains(body, b) || strings.Contains(body, "SecretTitle") {
			t.Fatalf("leak through %s", p)
		}
	}
	var hidden blockerResponse
	if err := json.Unmarshal([]byte(call("GET", links, "", bob, 200)), &hidden); err != nil || len(hidden.Blockers) != 1 || hidden.Blockers[0].RelationID == "" {
		t.Fatalf("hidden: %+v %v", hidden, err)
	}
	history := func(token, what string) (n int) {
		var timeline struct{ Entries []restjobs.ThreadEntry }
		if err := json.Unmarshal([]byte(call("GET", path+"/entries", "", token, 200)), &timeline); err != nil {
			t.Fatal(err)
		}
		for _, entry := range timeline.Entries {
			if entry.Kind == "status" && entry.Body == what {
				n++
			}
		}
		return n
	}
	seenByBob := func() (all string) {
		for _, p := range []string{path, "/v1/threads", links} {
			all += call("GET", p, "", bob, 200)
		}
		return all
	}
	one := seenByBob()
	call("PUT", links+"/"+c, "", alice, 200)
	// Bob may open neither. One hidden blocker and two look the same to him.
	if two := seenByBob(); two != one || !strings.Contains(two, `"blocked_count":1`) || history(bob, "Added a blocker.") != 1 || history(alice, "Added a blocker.") != 2 {
		t.Fatalf("the number of hidden blockers shows:\n%s\n%s", one, two)
	}
	goal := createGoalForTest(t, h, alice, `{"project":"widget","name":"Ship"}`)
	call("PUT", path+"/goal", `{"goal_id":"`+goal.ID+`"}`, alice, 200)
	call("PUT", "/v1/threads/"+b+"/goal", `{"goal_id":"`+goal.ID+`"}`, alice, 200)
	if list := call("GET", "/v1/goals?project=widget", "", alice, 200); !strings.Contains(list, goal.ID) || strings.Contains(list, "blocked_count") {
		t.Errorf("unexpected goal list %s", list)
	}
	body := call("GET", "/v1/goals/"+goal.ID, "", bob, 200)
	if strings.Contains(body, b) || strings.Contains(body, "SecretTitle") {
		t.Fatal("goal exposed a private blocker")
	}
	var detail goalDetailResponse
	if err := json.Unmarshal([]byte(body), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Progress != (goalProgress{Total: 1, Todo: 1}) || detail.Goal.BlockedCount == nil || *detail.Goal.BlockedCount != 1 ||
		len(detail.Requests) != 1 || detail.Requests[0].ID != a || detail.Requests[0].BlockedCount != 1 {
		t.Fatalf("expected one visible ticket waiting on private blockers: %s", body)
	}
	body = call("GET", "/v1/goals/"+goal.ID, "", alice, 200)
	if !strings.Contains(body, `"blocked_count":1`) || !strings.Contains(body, `"blocked_count":2`) {
		t.Fatal(body)
	}
	body = call("PUT", path+"/agent", `{"agent":"codex"}`, bob, 200)
	if !strings.Contains(body, `"job":null`) || !strings.Contains(body, `"start_pending":true`) {
		t.Fatal(body)
	}
	if body = call("POST", path+"/complete", "", alice, 409); !strings.Contains(body, "thread_blocked") {
		t.Fatal(body)
	}
	// The one entry removes every hidden link, and is safe to repeat.
	for range 2 {
		if body := call("DELETE", links+"/"+hidden.Blockers[0].RelationID, "", bob, 200); !strings.Contains(body, `"blockers":[]`) {
			t.Fatal(body)
		}
	}
	if history(bob, "Removed a blocker.") != 1 || history(alice, "Removed a blocker.") != 2 || history(bob, "All blockers cleared.") != 1 {
		t.Fatal("wrong history after the removal")
	}
	if n, _ := jobCount(m); n != 0 || len(h.startWake) != 1 {
		t.Fatal("the request did the start itself", n, len(h.startWake))
	}
	h.drainStarts(t.Context())
	snap, err := m.GetThread(a)
	if err != nil || len(snap.Jobs) != 1 || snap.Jobs[0].Submitter != "bob" {
		t.Fatalf("release: %+v %v", snap, err)
	}
}

// One entry stands for the hidden blockers, but a person still sees and removes each one they may open.
func TestTicketBlockersMixed(t *testing.T) {
	h, m := ticketHandler(t)
	defer m.Close()
	alice, bob := namedPrincipalToken("alice"), namedPrincipalToken("bob")
	create := func(key, owner string) string {
		return createTicket(t, h, key, `{"task":"`+key+`","owner":"`+owner+`","repository":"widget","start":false}`).Thread.ID
	}
	a, open := create("Publish", "bob"), create("Open", "bob")
	for _, id := range []string{open, create("one", ""), create("two", ""), create("three", "")} {
		if err := m.SetBlockerAs(a, id, "alice", false, true); err != nil {
			t.Fatal(err)
		}
	}
	read := func(method, path, token string) (got blockerResponse) {
		t.Helper()
		r := keyedRequest(h, method, "/v1/threads/"+a+"/blockers"+path, "", token, "")
		if err := json.Unmarshal(r.Body.Bytes(), &got); err != nil || r.Code != 200 {
			t.Fatalf("%d %s", r.Code, r.Body.String())
		}
		return got
	}
	got := read("GET", "", bob).Blockers
	if len(got) != 2 || got[0].ID != open || got[0].Title != "Open" || got[1] != (linkedTicket{RelationID: "relation-" + a}) {
		t.Fatalf("%+v", got)
	}
	if fields, err := h.viewerOf(restserver.Principal{ID: "bob", Role: "submitter"}).blockerFields(t.Context(), []string{a}); err != nil || fields[a].BlockedCount != 2 || fields[a].BlockedByTitle != "" {
		t.Fatalf("%+v %v", fields, err)
	}
	// Alice opens all of them, so for her the same address removes nothing.
	if got = read("DELETE", "/relation-"+a, alice).Blockers; len(got) != 4 {
		t.Fatalf("%+v", got)
	}
	if got = read("DELETE", "/relation-"+a, bob).Blockers; len(got) != 1 || got[0].ID != open {
		t.Fatalf("%+v", got)
	}
}

func TestTicketBlockerLimit(t *testing.T) {
	h, m := ticketHandler(t)
	defer m.Close()
	h.manager = limitedBlockers{m}
	a := createTicket(t, h, "a", `{"task":"Publish","repository":"widget","start":false}`).Thread.ID
	r := keyedRequest(h, "PUT", "/v1/threads/"+a+"/blockers/"+a, "", namedPrincipalToken("alice"), "")
	if r.Code != 409 || !strings.Contains(r.Body.String(), `"blocker_limit"`) || !strings.Contains(r.Body.String(), "at most 20 tickets") {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
}

type limitedBlockers struct{ *restjobs.LocalManager }

func (limitedBlockers) SetBlockerAs(string, string, string, bool, bool) error {
	return restjobs.ErrBlockerLimit
}

// A completion only wakes the loop, which then starts the work.
func TestTicketBlockersWake(t *testing.T) {
	h, m := ticketHandler(t)
	defer m.Close()
	a := createTicket(t, h, "a", `{"task":"Publish","repository":"widget","start":false}`).Thread.ID
	b := createTicket(t, h, "b", `{"task":"Check","repository":"widget","start":false}`).Thread.ID
	if err := m.SetBlockerAs(a, b, "alice", false, true); err != nil {
		t.Fatal(err)
	}
	assignAgent(t, h, a, "codex", namedPrincipalToken("alice"), "pending", 200)
	if r := keyedRequest(h, "POST", "/v1/threads/"+b+"/complete", "", namedPrincipalToken("alice"), ""); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	if n, _ := jobCount(m); n != 0 || len(h.startWake) != 1 {
		t.Fatal("the completion did the start itself", n, len(h.startWake))
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go h.RunPendingStarts(ctx, done)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if n, _ := jobCount(m); n == 1 {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("the loop did not start the work")
		}
	}
	cancel()
	<-done
}

// After a restart the Controller knows no folder and not every agent until the computers report. A waiting start keeps
// waiting for them, and does not hold back the starts that can go on.
func TestTicketBlockersRestart(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	open := func() (*Handler, *restjobs.SQLiteStore) {
		store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "jobs.db"), managerConfig(8, 300, 8))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		return ownerControlHandler(t, store), store
	}
	site := folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}}
	h, store := open()
	testChoosableAgents(h, "codex")
	h.folders.sync(site)
	create := func(project, key string) string {
		ticket, _, err := store.CreateTicketAs(key, "alice", restjobs.Ticket{Task: key, Repository: project})
		if err != nil {
			t.Fatal(err)
		}
		return ticket.Thread.ID
	}
	blockers := map[string]string{}
	waits := func(project, key string) string {
		id := create(project, key)
		if blockers[project] == "" {
			blockers[project] = create(project, "blocker of "+key)
		}
		if err := store.SetBlockerAs(id, blockers[project], "alice", false, true); err != nil {
			t.Fatal(err)
		}
		if _, err := store.AssignThreadAgentAs(id, "", "alice", false, "codex", true); err != nil {
			t.Fatal(err)
		}
		return id
	}
	for i := range 101 {
		waits("offline", fmt.Sprint("offline ", i))
	}
	id, gone := waits("site", "publish"), waits("site", "publish later")
	for _, blocker := range blockers {
		if _, err := store.CompleteThreadAs(blocker, "alice", false); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}

	h, store = open()
	state := func(id string) (restjobs.BlockerLinks, int) {
		t.Helper()
		links, err := store.Blockers(t.Context(), []string{id})
		if err != nil {
			t.Fatal(err)
		}
		snap, err := store.GetThread(id)
		if err != nil {
			t.Fatal(err)
		}
		return links[id], len(snap.Jobs)
	}
	check := func(when, id string, pending bool, reason string, runs int) {
		t.Helper()
		h.drainStarts(t.Context())
		if links, n := state(id); links.Pending != pending || links.Reason != reason || n != runs {
			t.Fatalf("%s: %+v, %d runs", when, links, n)
		}
	}
	check("nothing reported", id, true, "", 0)
	testChoosableAgents(h, "codex")
	check("only the agent reported", id, true, "", 0)
	h.harness.agents = nil
	h.folders.sync(site)
	check("only the folder reported", id, true, "", 0)
	testChoosableAgents(h, "codex")
	h.folders.sync(site)
	check("both reported", id, false, "", 1)
	check("both reported, again", id, false, "", 1)
	check("both reported, second ticket", gone, false, "", 1)

	// The same computer reports without the project, so now it is certain.
	blockers = map[string]string{}
	later := waits("site", "after")
	if _, err := store.CompleteThreadAs(blockers["site"], "alice", false); err != nil {
		t.Fatal(err)
	}
	site.Projects = nil
	h.folders.sync(site)
	check("the folder is gone", later, false, restjobs.CannotStart, 0)
}

// failSecondRemoval refuses the second removal of a request, as a database that goes away does.
type failSecondRemoval struct {
	*restjobs.LocalManager
	removed *int
}

func (f failSecondRemoval) SetBlockerAs(id, target, actor string, operator, add bool) error {
	if !add {
		if *f.removed++; *f.removed > 1 {
			return errors.New("unavailable")
		}
	}
	return f.LocalManager.SetBlockerAs(id, target, actor, operator, add)
}

type blockerRaceStore interface {
	restjobs.ThreadStore
	restjobs.BlockerStore
	restjobs.ProjectAccessStore
}

type editDuringVisibility struct {
	blockerRaceStore
	afterRead func(string)
}

func (s editDuringVisibility) GetThreadForPrincipal(id, person string) (restjobs.ThreadSnapshot, error) {
	row, err := s.blockerRaceStore.GetThreadForPrincipal(id, person)
	s.afterRead(id)
	return row, err
}

func TestPostgresTicketBlockersHiddenRemovalRace(t *testing.T) {
	cfg := managerConfig(4, 16, 32)
	t.Run("memory", func(t *testing.T) {
		m := newTestManager(t, cfg)
		defer m.Close()
		checkHiddenRemovalRace(t, m)
	})
	t.Run("SQLite", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		s, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "jobs.db"), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer s.CloseStore()
		checkHiddenRemovalRace(t, s)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		checkHiddenRemovalRace(t, newPostgresAPIStore(t, 4, cfg))
	})
}

func checkHiddenRemovalRace(t *testing.T, s blockerRaceStore) {
	h := ownerControlHandler(t, s)
	id := createTicket(t, h, "publish", `{"task":"Publish","owner":"bob","repository":"widget","start":false}`).Thread.ID
	a := createTicket(t, h, "a", `{"task":"First","repository":"widget","start":false}`).Thread.ID
	b := createTicket(t, h, "b", `{"task":"Second","repository":"widget","start":false}`).Thread.ID
	set := func(target string, add bool) {
		if err := s.SetBlockerAs(id, target, "alice", false, add); err != nil {
			t.Fatal(err)
		}
	}
	for _, repeat := range []bool{false, true} {
		set(a, true)
		reads := 0
		h.manager = editDuringVisibility{s, func(target string) {
			if target != a {
				return
			}
			reads++
			if !repeat && reads > 1 {
				return
			}
			if !repeat {
				set(b, true)
			}
			set(a, false)
			set(a, true)
		}}
		r := keyedRequest(h, "DELETE", "/v1/threads/"+id+"/blockers/relation-"+id, "", namedPrincipalToken("bob"), "")
		links, err := s.Blockers(t.Context(), []string{id})
		left := links[id].WaitingFor
		if err != nil {
			t.Fatal(err)
		}
		if !repeat {
			if r.Code != 200 || len(left) != 0 || reads < 2 {
				t.Fatalf("added B and replaced A: status %d, %d reads, %d left", r.Code, reads, len(left))
			}
		} else if r.Code != 409 || !strings.Contains(r.Body.String(), "thread_changed") || len(left) != 1 || left[0].ID != a || reads != 3 {
			t.Fatalf("replaced only A each time: status %d, %d reads, %d left", r.Code, reads, len(left))
		}
	}
}

func TestTicketBlockersRemovedTogether(t *testing.T) {
	h, m := ticketHandler(t)
	defer m.Close()
	h.manager = failSecondRemoval{m, new(int)}
	a := createTicket(t, h, "a", `{"task":"Publish","owner":"bob","repository":"widget","start":false}`).Thread.ID
	for _, key := range []string{"one", "two", "three"} {
		b := createTicket(t, h, key, `{"task":"`+key+`","repository":"widget","start":false}`).Thread.ID
		if err := m.SetBlockerAs(a, b, "alice", false, true); err != nil {
			t.Fatal(err)
		}
	}
	r := keyedRequest(h, "DELETE", "/v1/threads/"+a+"/blockers/relation-"+a, "", namedPrincipalToken("bob"), "")
	links, err := m.Blockers(t.Context(), []string{a})
	if err != nil || r.Code != 200 || len(links[a].WaitingFor) != 0 {
		t.Fatalf("%d, %d of 3 links left, %v", r.Code, len(links[a].WaitingFor), err)
	}
}

// Hidden blockers that finished or were opened again still count right for the entries after that.
func TestTicketBlockersHistory(t *testing.T) {
	m := newTestManager(t, managerConfig(8, 50, 50))
	h := ownerControlHandler(t, m)
	testChoosableAgents(h, "codex")
	defer m.Close()
	create := func(key, owner string) string {
		return createTicket(t, h, key, `{"task":"`+key+`","owner":"`+owner+`","repository":"widget","start":false}`).Thread.ID
	}
	a, open, one, two := create("Publish", "bob"), create("Open", "bob"), create("one", ""), create("two", "")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	set := func(b string, add bool) { t.Helper(); must(m.SetBlockerAs(a, b, "alice", false, add)) }
	entries := func(want ...string) {
		t.Helper()
		events, err := m.BlockerEvents(t.Context(), a)
		must(err)
		got, err := h.viewerOf(restserver.Principal{ID: "bob", Role: "submitter"}).blockerEntries(events)
		must(err)
		var bodies []string
		for _, entry := range got {
			bodies = append(bodies, strings.TrimSuffix(entry.Body, " a blocker."))
		}
		if !slices.Equal(bodies, want) {
			t.Fatalf("got %q, want %q", bodies, want)
		}
	}
	set(open, true)
	set(one, true)
	_, err := m.FinishKeptThreadAs(one, "alice", false, restjobs.NoRun, "kept")
	must(err)
	entries("Added", "Added")
	set(two, true)
	set(two, false)
	entries("Added", "Added", "Added", "Removed")
	_, err = m.ReopenKeptThreadAs(one, "alice", false, "kept")
	must(err)
	set(two, true)
	set(one, false)
	entries("Added", "Added", "Added", "Removed")
	set(two, false)
	entries("Added", "Added", "Added", "Removed", "Removed")
}

// The first report of a computer can arrive while the loop looks for a project. It never makes the project look gone.
func TestAssignmentProjectDuringReport(t *testing.T) {
	h, m := ticketHandler(t)
	defer m.Close()
	site := folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "site", State: "ready"}}}
	for i := range 3000 {
		h.folders = newFolderRegistry(time.Now)
		h.folders.sync(folderSyncRequest{WorkerID: "worker-two", BootID: "boot-two"})
		var gone atomic.Bool
		var wg sync.WaitGroup
		// Many readers wait for the same lock, so the report often gets it between two reads.
		for range 8 {
			wg.Go(func() {
				for allowed := false; !allowed && !gone.Load(); {
					certain := false
					if allowed, certain = h.assignmentProject("site"); !allowed && certain {
						gone.Store(true)
					}
				}
			})
		}
		wg.Go(func() { h.folders.sync(site) })
		wg.Wait()
		if gone.Load() {
			t.Fatalf("gone in round %d", i)
		}
	}
}

// Every way to finish a ticket goes through threadChanges, which wakes the loop.
func TestCompletionWakesStarts(t *testing.T) {
	h, m := ticketHandler(t)
	defer m.Close()
	store := threadChanges{person: h.viewerOf(restserver.Principal{ID: "alice", Role: "submitter"}), store: m}
	for name, finish := range map[string]func(string) error{
		"complete": func(id string) error { _, err := store.CompleteThreadAs(id, "alice", false); return err },
		"latest": func(id string) error {
			_, err := store.CompleteLatestThreadAs(id, "alice", false, restjobs.NoRun)
			return err
		},
		"kept": func(id string) error {
			_, err := store.FinishKeptThreadAs(id, "alice", false, restjobs.NoRun, "kept")
			return err
		},
	} {
		id := createTicket(t, h, name, `{"task":"Check","repository":"widget","start":false}`).Thread.ID
		if err := finish("00000000-0000-4000-8000-000000000000"); err == nil || len(h.startWake) != 0 {
			t.Fatal(name, "a refused completion woke the loop", err)
		}
		if err := finish(id); err != nil || len(h.startWake) != 1 {
			t.Fatal(name, len(h.startWake), err)
		}
		<-h.startWake
	}
}

type slowStarts struct {
	*restjobs.LocalManager
	begin, end *[]time.Time
}

func (s slowStarts) ReadyStarts(context.Context) ([]restjobs.PendingStart, error) {
	*s.begin = append(*s.begin, time.Now())
	time.Sleep(3 * time.Second)
	*s.end = append(*s.end, time.Now())
	return nil, errors.New("slow")
}

func TestPendingStartsWaitAfterSlowPass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var begin, end []time.Time
		h := &Handler{manager: slowStarts{nil, &begin, &end}, startWake: make(chan struct{}, 1)}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go h.RunPendingStarts(ctx, done)
		time.Sleep(14 * time.Second)
		cancel()
		<-done
		for i := range end[:len(end)-1] {
			if wait := begin[i+1].Sub(end[i]); wait != 2*time.Second {
				t.Fatalf("pass %d began %s after the one before it", i+1, wait)
			}
		}
	})
}
