package restapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

type presenceEvent struct {
	ID     string          `json:"id"`
	People []presentPerson `json:"people"`
}

// sayPresence sends one word about a ticket and returns the status and who else is there.
func sayPresence(t *testing.T, server *httptest.Server, user, thread, client, state string) (int, []presentPerson) {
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
	data, _ := io.ReadAll(response.Body)
	var answer struct{ People []presentPerson }
	if response.StatusCode == http.StatusOK && (json.Unmarshal(data, &answer) != nil || answer.People == nil) {
		t.Fatalf("answer = %s, want a list of people", data)
	}
	return response.StatusCode, answer.People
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

func TestPresenceShowsWhoElseHasATicketOpen(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	id := boardThread(t, manager, "alice", "one")
	_, server := boardEventServer(t, manager)
	if status, people := sayPresence(t, server, "alice", id, "a", "open"); status != http.StatusOK || len(people) != 0 {
		t.Fatalf("alone = %d %v", status, people)
	}
	alice := openReadyBoardStream(t, server, "X-Test-User", "alice")
	alice.silent(500 * time.Millisecond)

	status, people := sayPresence(t, server, "bob", id, "b", "open")
	if want := []presentPerson{{ID: "alice", Name: "Alice"}}; status != http.StatusOK || !reflect.DeepEqual(people, want) {
		t.Fatalf("bob sees %d %v, want %v", status, people, want)
	}
	for _, step := range []struct {
		state string
		want  []presentPerson
	}{
		{"", []presentPerson{{ID: "bob", Name: "Bob"}}},
		{"typing", []presentPerson{{ID: "bob", Name: "Bob", Typing: true}}},
		{"open", []presentPerson{{ID: "bob", Name: "Bob"}}},
		{"closed", []presentPerson{}},
	} {
		if step.state != "" {
			sayPresence(t, server, "bob", id, "b", step.state)
		}
		if event := alice.presence(); event.ID != id || !reflect.DeepEqual(event.People, step.want) {
			t.Fatalf("after %q alice hears %+v, want %v on %s", step.state, event, step.want, id)
		}
	}
	// The same word again changes nothing.
	sayPresence(t, server, "alice", id, "a", "open")
	alice.silent(500 * time.Millisecond)
}

// Someone who does not have the ticket open hears nothing, also when they may read it.
func TestPresenceGoesOnlyToThoseOnTheTicket(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	one, two := boardThread(t, manager, "alice", "one"), boardThread(t, manager, "alice", "two")
	_, server := boardEventServer(t, manager)
	bob := openReadyBoardStream(t, server, "X-Test-User", "bob")
	sayPresence(t, server, "alice", one, "a", "typing")
	bob.silent(500 * time.Millisecond)
	sayPresence(t, server, "bob", two, "b", "open")
	bob.silent(500 * time.Millisecond)
	sayPresence(t, server, "bob", one, "b", "open")
	if event := bob.presence(); event.ID != one || len(event.People) != 1 || !event.People[0].Typing {
		t.Fatalf("event = %+v, want alice typing on %s", event, one)
	}
}

func TestPresenceIsRefusedWithoutTheTicket(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	id := boardThread(t, manager, "alice", "one")
	handler, server := boardEventServer(t, manager)
	if status, _ := sayPresence(t, server, "alice", "00000000-0000-4000-8000-000000000000", "a", "open"); status != http.StatusNotFound {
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
	if w.Code == http.StatusOK || len(handler.threadPresence.people) != 0 {
		t.Fatalf("a token = %d %v, want a refusal", w.Code, handler.threadPresence.people)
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
	for _, member := range []string{"bob", "alice"} {
		if status, _ := sayPresence(t, server, member, id, member, "open"); status != http.StatusOK {
			t.Fatalf("%s opens the ticket = %d", member, status)
		}
	}
	if event := bob.presence(); event.ID != id || len(event.People) != 1 || event.People[0].ID != "alice" {
		t.Fatalf("a member hears %+v, want alice", event)
	}
	w.limit("alice")
	sayPresence(t, server, "alice", id, "alice", "typing")
	bob.silent(500 * time.Millisecond)
	for _, state := range []string{"open", "typing", "closed"} {
		if status, people := sayPresence(t, server, "bob", id, "bob", state); status != http.StatusNotFound || people != nil {
			t.Fatalf("%s without the project = %d %v, want 404", state, status, people)
		}
	}
	if _, people := sayPresence(t, server, "alice", id, "alice", "open"); len(people) != 0 {
		t.Fatalf("alice sees %v, want nobody after bob left", people)
	}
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
	if got := presence.threads("ana"); !reflect.DeepEqual(got, []string{"y"}) {
		t.Fatalf("tickets = %v, want y", got)
	}
	for i := range 3 * presenceTabs {
		presence.set("ana", fmt.Sprint("tab-", i), fmt.Sprint(i), false)
	}
	if got := len(presence.people["ana"]); got != presenceTabs {
		t.Fatalf("%d tabs kept, want %d", got, presenceTabs)
	}
}
