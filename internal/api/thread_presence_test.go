package restapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type presenceEvent struct {
	ID     string          `json:"id"`
	People []presentPerson `json:"people"`
}

// sayPresence sends one word about a ticket and returns the status. Being recorded says nothing about anyone else.
func sayPresence(t *testing.T, server *httptest.Server, user, thread, client, state string) int {
	t.Helper()
	body := fmt.Sprintf(`{"client_id":%q,"state":%q}`, client, state)
	request, err := http.NewRequest(http.MethodPost, server.URL+"/v1/threads/"+thread+"/presence", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Test-User", user)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if data, _ := io.ReadAll(response.Body); response.StatusCode == http.StatusNoContent && len(data) != 0 {
		t.Fatalf("answer = %s, want nothing", data)
	}
	return response.StatusCode
}

func (s *boardStream) presence() presenceEvent {
	s.t.Helper()
	block := s.next()
	data, ok := strings.CutPrefix(block, "event: presence\ndata: ")
	var event presenceEvent
	if !ok || json.Unmarshal([]byte(data), &event) != nil {
		s.t.Fatalf("event = %q, want a presence event", block)
	}
	return event
}

// hears fails unless the next event names exactly these people on the ticket. A name ends with "…" while they type.
func (s *boardStream) hears(thread string, names ...string) {
	s.t.Helper()
	event := s.presence()
	got := []string{}
	for _, person := range event.People {
		if name := person.Name; person.Typing {
			got = append(got, name+"…")
		} else {
			got = append(got, name)
		}
		if person.ID != strings.ToLower(person.Name) {
			s.t.Fatalf("person = %+v", person)
		}
	}
	if event.ID != thread || event.People == nil || !slices.Equal(got, names) {
		s.t.Fatalf("event = %+v, want %q on %s", event, names, thread)
	}
}

func TestPresenceShowsWhoElseHasATicketOpen(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	id := boardThread(t, manager, "alice", "one")
	_, server := boardEventServer(t, manager)
	say := func(user, client, state string) {
		t.Helper()
		if status := sayPresence(t, server, user, id, client, state); status != http.StatusNoContent {
			t.Fatalf("%s says %s = %d", user, state, status)
		}
	}
	alice := openReadyBoardStream(t, server, "X-Test-User", "alice")
	alice.silent(500 * time.Millisecond)
	say("alice", "a", "open")
	alice.hears(id)
	say("bob", "b", "open")
	alice.hears(id, "Bob")
	say("bob", "b", "typing")
	alice.hears(id, "Bob…")
	say("bob", "b", "open")
	alice.hears(id, "Bob")
	// The same word again changes nothing.
	say("alice", "a", "open")
	alice.silent(500 * time.Millisecond)
	say("bob", "b", "closed")
	alice.hears(id)
}

// A tab that opens the ticket knows nothing yet, so the stream tells it who is there also when that did not change.
func TestPresenceIsToldAgainToATabThatOpens(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	id := boardThread(t, manager, "alice", "one")
	_, server := boardEventServer(t, manager)
	alice := openReadyBoardStream(t, server, "X-Test-User", "alice")
	sayPresence(t, server, "bob", id, "b", "open")
	sayPresence(t, server, "alice", id, "a1", "open")
	alice.hears(id, "Bob")
	// Closed and opened again before the stream looks.
	sayPresence(t, server, "alice", id, "a1", "closed")
	sayPresence(t, server, "alice", id, "a2", "open")
	alice.hears(id, "Bob")
	// Closed for longer. Bob leaves before it opens again.
	sayPresence(t, server, "alice", id, "a2", "closed")
	alice.silent(500 * time.Millisecond)
	sayPresence(t, server, "bob", id, "b", "closed")
	sayPresence(t, server, "alice", id, "a2", "open")
	alice.hears(id)
	// The same tab falls silent and comes back, as when a computer sleeps.
	sayPresence(t, server, "bob", id, "b", "open")
	alice.hears(id, "Bob")
	sayPresence(t, server, "alice", id, "a2", "closed")
	alice.silent(500 * time.Millisecond)
	sayPresence(t, server, "alice", id, "a2", "open")
	alice.hears(id, "Bob")
	// A new connection starts with nothing, so it is told again.
	alice.cancel()
	openReadyBoardStream(t, server, "X-Test-User", "alice").hears(id, "Bob")
}

// stuckReaders is a store that does not answer who may read a ticket, as a lost database connection does.
type stuckReaders struct {
	*restjobs.LocalManager
	stuck atomic.Bool
	asked chan struct{}
}

func (s *stuckReaders) ThreadReaders(ctx context.Context, ids []string) (map[string]restjobs.ThreadReaders, error) {
	if !s.stuck.Load() {
		return s.LocalManager.ThreadReaders(ctx, ids)
	}
	select {
	case s.asked <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// A store that does not answer cannot hold a stream, and what changed meanwhile is sent once it answers.
func TestPresenceWaitsForTheStore(t *testing.T) {
	store := &stuckReaders{LocalManager: newTestManager(t, managerConfig(4, 8, 8)), asked: make(chan struct{}, 1)}
	id := boardThread(t, store.LocalManager, "alice", "one")
	_, server := boardEventServer(t, store)
	alice := openReadyBoardStream(t, server, "X-Test-User", "alice")
	sayPresence(t, server, "alice", id, "a", "open")
	alice.hears(id)
	store.stuck.Store(true)
	sayPresence(t, server, "bob", id, "b", "open")
	select {
	case <-store.asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the store was not asked")
	}
	alice.silent(500 * time.Millisecond)
	store.stuck.Store(false)
	alice.hears(id, "Bob")
}

// Someone who does not have the ticket open hears nothing, also when they may read it. Nor does a token, which is not
// a person at a screen.
func TestPresenceGoesOnlyToThoseOnTheTicket(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	one, two := boardThread(t, manager, "alice", "one"), boardThread(t, manager, "alice", "two")
	_, server := boardEventServer(t, manager)
	bob := openReadyBoardStream(t, server, "X-Test-User", "bob")
	token := openReadyBoardStream(t, server, "Authorization", "Bearer "+namedPrincipalToken("alice"))
	sayPresence(t, server, "alice", one, "a", "typing")
	bob.silent(500 * time.Millisecond)
	sayPresence(t, server, "bob", two, "b", "open")
	bob.hears(two)
	sayPresence(t, server, "bob", one, "b", "open")
	bob.hears(one, "Alice…")
	token.silent(500 * time.Millisecond)
}

func TestPresenceIsRefusedWithoutTheTicket(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	id := boardThread(t, manager, "alice", "one")
	handler, server := boardEventServer(t, manager)
	if status := sayPresence(t, server, "alice", "00000000-0000-4000-8000-000000000000", "a", "open"); status != http.StatusNotFound {
		t.Fatalf("missing ticket = %d, want 404", status)
	}
	for _, body := range []string{``, `{}`, `[]`, `{"client_id":"a"}`, `{"client_id":"a","state":"away"}`, `{"client_id":"","state":"open"}`,
		`{"client_id":"a b","state":"open"}`, `{"client_id":"` + strings.Repeat("a", 65) + `","state":"open"}`,
		`{"client_id":"a","state":"open","person":"bob"}`, `{"client_id":"` + strings.Repeat("a", 2000) + `","state":"open"}`} {
		request := httptest.NewRequest(http.MethodPost, "/v1/threads/"+id+"/presence", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeAsDashboardOperator(w, request)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%.60s = %d, want 400", body, w.Code)
		}
	}
	if len(handler.threadPresence.people) != 0 {
		t.Fatalf("a refused word was recorded: %v", handler.threadPresence.people)
	}
	// A token is not a person at a screen.
	request := httptest.NewRequest(http.MethodPost, "/v1/threads/"+id+"/presence", strings.NewReader(`{"client_id":"a","state":"open"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+namedPrincipalToken("admin"))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, request)
	if w.Code != http.StatusNotFound || len(handler.threadPresence.people) != 0 {
		t.Fatalf("a token = %d %v, want 404", w.Code, handler.threadPresence.people)
	}
}

// Someone who loses the project hears no more about the ticket, and cannot say they are there.
func TestPresenceEndsWithProjectAccess(t *testing.T) {
	w := newLeakWorld(t)
	w.addLimitedWork()
	id := w.targets[2].thread // the running ticket
	w.limit("alice", "bob")
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, r *http.Request) {
		w.handler.ServeAsDashboardSubmitter(response, r, restserver.Principal{ID: r.Header.Get("X-Test-User"), Role: "submitter"})
	}))
	t.Cleanup(server.Close)
	bob := openReadyBoardStream(t, server, "X-Test-User", "bob")
	for _, member := range []string{"alice", "bob"} {
		if status := sayPresence(t, server, member, id, member, "open"); status != http.StatusNoContent {
			t.Fatalf("%s opens the ticket = %d", member, status)
		}
	}
	bob.hears(id, "Alice")
	w.limit("alice")
	sayPresence(t, server, "alice", id, "alice", "typing")
	bob.silent(500 * time.Millisecond)
	for _, state := range []string{"open", "typing", "closed"} {
		if status := sayPresence(t, server, "bob", id, "bob", state); status != http.StatusNotFound {
			t.Fatalf("%s without the project = %d, want 404", state, status)
		}
	}
	openReadyBoardStream(t, server, "X-Test-User", "alice").hears(id)
}

func TestPresenceForgetsSilentTabs(t *testing.T) {
	now := time.Unix(1000, 0)
	presence := newThreadPresence()
	presence.now = func() time.Time { return now }
	presence.set("ana", "1", "x", true)
	presence.set("ana", "2", "x", false)
	if got := presence.others("x", "ben"); len(got) != 1 || !got[0].Typing {
		t.Fatalf("others = %v, want ana typing once", got)
	}
	now = now.Add(presenceLifetime - time.Second)
	presence.set("ana", "2", "x", false)
	now = now.Add(time.Second)
	if got := presence.others("x", "ben"); len(got) != 1 || got[0].Typing {
		t.Fatalf("others = %v, want ana, not typing", got)
	}
	now = now.Add(presenceLifetime)
	if got := presence.others("x", "ben"); len(got) != 0 || len(presence.people) != 0 {
		t.Fatalf("others = %v and %v, want nobody", got, presence.people)
	}
	// A tab shows one ticket at a time, and one person cannot fill the memory.
	presence.set("ana", "1", "x", false)
	presence.set("ana", "1", "y", false)
	if got := presence.threads("ana"); !reflect.DeepEqual(got, map[string][]string{"y": {"1"}}) {
		t.Fatalf("tickets = %v, want y", got)
	}
	for i := range 3 * presenceTabs {
		presence.set("ana", fmt.Sprint("tab-", i), fmt.Sprint(i), false)
	}
	if got := len(presence.people["ana"]); got != presenceTabs {
		t.Fatalf("%d tabs kept, want %d", got, presenceTabs)
	}
}
