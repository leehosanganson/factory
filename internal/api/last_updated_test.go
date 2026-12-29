package restapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// A ticket names who changed it last to the people it belongs to. Everyone else gets the time alone, and a person who
// was removed is not named by their ID.
func TestOnlyHoldersLearnWhoChangedATicket(t *testing.T) {
	w := newLeakWorld(t)
	ticket, _, err := w.store.CreateTicketAs(w.key(), "alice", restjobs.Ticket{Repository: "widget", Task: "Paint the shed", Owner: "bob"})
	w.check(err)
	id := ticket.Thread.ID
	bob := leakCaller{"bob", true}
	type row struct {
		ID        string    `json:"id"`
		UpdatedAt time.Time `json:"updated_at"`
		UpdatedBy string    `json:"updated_by"`
	}
	listed := func(caller leakCaller) row {
		t.Helper()
		for _, path := range []string{"/v1/threads", "/v1/threads?scope=project"} {
			var page struct {
				Threads []row `json:"threads"`
			}
			w.check(json.Unmarshal(w.must(caller, "GET", path, "").Body.Bytes(), &page))
			for _, item := range page.Threads {
				if item.ID == id {
					return item
				}
			}
		}
		t.Fatalf("%s has no such ticket", caller)
		return row{}
	}
	wants := func(names map[leakCaller]string) {
		t.Helper()
		var at time.Time
		for caller, name := range names {
			got := listed(caller)
			if got.UpdatedBy != name || got.UpdatedAt.IsZero() || !at.IsZero() && !got.UpdatedAt.Equal(at) {
				t.Errorf("%s sees it changed %s by %q, want by %q", caller, got.UpdatedAt, got.UpdatedBy, name)
			}
			at = got.UpdatedAt
			if name != "" {
				continue
			}
			if body := w.must(caller, "GET", "/v1/threads/"+id, "").Body.String(); strings.Contains(body, "updated_by") {
				t.Errorf("%s reads who changed it: %s", caller, body)
			}
		}
	}
	wants(map[leakCaller]string{aliceHere: "you", bob: "Alice", danaHere: ""})
	w.must(bob, "POST", "/v1/threads/"+id+"/comments", `{"body":"Green?"}`)
	wants(map[leakCaller]string{aliceHere: "Bob", bob: "you", danaHere: ""})

	people := w.handler.config.People
	w.handler.config.People = []Person{people[0], people[1], people[3]}
	if got := listed(aliceHere); got.UpdatedBy != "" {
		t.Errorf("a removed person is named %q", got.UpdatedBy)
	}
}

func TestAScheduleNamesWhoChangedIt(t *testing.T) {
	w := newLeakWorld(t)
	alice := leakCaller{"alice", false} // On the web, only an admin has schedules.
	id := w.created(alice, "/v1/schedules", `{"cron":"0 9 * * *","repository":"widget","task":"Sweep"}`)
	for caller, want := range map[leakCaller]string{alice: "you", {"admin", true}: "Alice"} {
		var schedule struct {
			UpdatedBy string `json:"updated_by"`
		}
		w.check(json.Unmarshal(w.must(caller, "GET", "/v1/schedules/"+id, "").Body.Bytes(), &schedule))
		if schedule.UpdatedBy != want {
			t.Errorf("%s sees it changed by %q, want %q", caller, schedule.UpdatedBy, want)
		}
	}
}

// Who may open a notebook hears that something in it changed, and which notebook, but not which note. Reading tells
// nobody anything, and somebody else hears nothing.
func TestNotesEventsReachWhoMayOpenThem(t *testing.T) {
	w := newLeakWorld(t)
	w.limit("alice", "dana")
	defer serveNotebookWorker(w.handler, func(notebookOpDeliver) (any, bool) {
		return map[string]any{"pages": []any{}, "page": map[string]string{"file": leakMarker + ".md"}}, true
	})()
	server := w.streamServer()
	streams := map[string]*boardStream{}
	for _, person := range []string{"alice", "dana", "admin"} {
		streams[person] = openReadyBoardStream(t, server, "X-Test-User", person)
	}
	quiet := func(what string) {
		t.Helper()
		time.Sleep(200 * time.Millisecond) // Four times the gap, so a wrong event had its time.
		for who, stream := range streams {
			select {
			case block := <-stream.blocks:
				t.Fatalf("after %s, %s hears %q", what, who, block)
			default:
			}
		}
	}
	// Remove access after the connection is established, without reconnecting.
	w.limit("alice")
	w.must(aliceHere, "GET", "/v1/folder/notebooks/"+limitedNotebook+"/pages", "")
	quiet("a read")
	for _, notebook := range []string{limitedNotebook, openNotebook} {
		if answer := w.ask(aliceHere, "PUT", "/v1/folder/notebooks/"+notebook+"/pages/"+leakMarker+".md", `{"content":"New","base_hash":""}`); answer.Code != http.StatusOK {
			t.Fatalf("save = %d %s", answer.Code, answer.Body)
		}
		for who, stream := range streams {
			if notebook == limitedNotebook && who == "dana" {
				continue
			}
			if got, want := stream.next(), "event: notes\ndata: {\"projects\":[\""+notebook+"\"]}"; got != want {
				t.Fatalf("after a change in %s, %s hears %q, want %q", notebook, who, got, want)
			}
		}
		quiet("a change in " + notebook)
	}
}
