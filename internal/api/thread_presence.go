package restapi

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	// threadPresencePath is where a browser says that a person has a ticket open.
	threadPresencePath = "/v1/threads/{id}/presence"
	// presenceLifetime is how long a tab counts after its last word. A browser repeats itself every few seconds.
	presenceLifetime = 15 * time.Second
	// presenceTabs is how many tabs are remembered for one person. The oldest goes first.
	presenceTabs = 8
	// presenceRead is how long a stream waits for the store before it tries again at its next look.
	presenceRead = 2 * time.Second
)

var presenceClient = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// presentPerson is someone else who has the ticket open.
type presentPerson struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Typing bool   `json:"typing"`
}

// presentTab is one browser tab with a ticket open.
type presentTab struct {
	client, thread string
	typing         bool
	seen           time.Time
}

// threadPresence remembers who has which ticket open. It is kept in memory only, so it knows the tabs that
// speak to this API process and nothing after a restart.
type threadPresence struct {
	mu     sync.Mutex
	now    func() time.Time
	people map[string][]presentTab // by person
}

func newThreadPresence() *threadPresence {
	return &threadPresence{now: time.Now, people: map[string][]presentTab{}}
}

// set records what a tab shows. A tab has one ticket open at a time, so its earlier ticket is forgotten.
func (p *threadPresence) set(person, client, thread string, typing bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	tabs := append(p.without(person, client), presentTab{client: client, thread: thread, typing: typing, seen: p.now()})
	if len(tabs) > presenceTabs {
		tabs = tabs[len(tabs)-presenceTabs:]
	}
	p.people[person] = tabs
}

func (p *threadPresence) forget(person, client string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if tabs := p.without(person, client); len(tabs) > 0 {
		p.people[person] = tabs
	} else {
		delete(p.people, person)
	}
}

// without returns the person's tabs that still count, in the order they last spoke, leaving client out.
// The caller holds the lock.
func (p *threadPresence) without(person, client string) []presentTab {
	oldest := p.now().Add(-presenceLifetime)
	return slices.DeleteFunc(slices.Clone(p.people[person]), func(tab presentTab) bool {
		return tab.client == client || !tab.seen.After(oldest)
	})
}

// threads returns the tickets the person has open, each with the tabs that show it.
func (p *threadPresence) threads(person string) map[string][]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	open := map[string][]string{}
	for _, tab := range p.without(person, "") {
		open[tab.thread] = append(open[tab.thread], tab.client)
	}
	return open
}

// others returns who else has the ticket open, by ID and without names. People whose tabs all fell silent are dropped.
func (p *threadPresence) others(thread, person string) []presentPerson {
	p.mu.Lock()
	defer p.mu.Unlock()
	others := []presentPerson{}
	for id := range p.people {
		tabs := p.without(id, "")
		if len(tabs) == 0 {
			delete(p.people, id)
			continue
		}
		here, typing := false, false
		for _, tab := range tabs {
			if tab.thread == thread {
				here, typing = true, typing || tab.typing
			}
		}
		if here && id != person {
			others = append(others, presentPerson{ID: id, Typing: typing})
		}
	}
	slices.SortFunc(others, func(a, b presentPerson) int { return strings.Compare(a.ID, b.ID) })
	return others
}

// presentPeople names who else has the ticket open. The caller must already know that this person may read it.
func (h *Handler) presentPeople(thread, person string) []presentPerson {
	people := h.threadPresence.others(thread, person)
	for i := range people {
		people[i].Name = h.PersonName(people[i].ID)
	}
	return people
}

// setThreadPresence serves POST /v1/threads/{id}/presence: this tab has the ticket open, someone types in it, or it
// closed the ticket. Only someone who can read the ticket is recorded. The answer says nothing about the others: they
// come on the event stream alone, so no late answer can put someone back who has left.
func (h *Handler) setThreadPresence(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal) {
	var input struct {
		ClientID string `json:"client_id"`
		State    string `json:"state"`
	}
	if !decodeStrictJSON(w, r, 1024, []string{"client_id", "state"}, &input) {
		return
	}
	if !presenceClient.MatchString(input.ClientID) || !slices.Contains([]string{"open", "typing", "closed"}, input.State) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if input.State == "closed" {
		// Before the check: someone who lost the ticket leaves it too.
		h.threadPresence.forget(caller.ID, input.ClientID)
	}
	thread, _, err := h.viewer(r, caller).Thread(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if input.State != "closed" {
		h.threadPresence.set(caller.ID, input.ClientID, thread.Thread.ID, input.State == "typing")
	}
	w.WriteHeader(http.StatusNoContent)
}

// presenceFeed is what one board event stream last sent about who has a ticket open, by ticket.
type presenceFeed map[string]presenceSent

type presenceSent struct {
	// tabs are the person's own tabs on the ticket at the time.
	tabs []string
	data string
}

// changes returns the data of a presence event for each ticket the person has open where the others changed, or that
// the person opened in a tab, which knows nothing yet: also when nobody else is there. It reads from the store only
// then, and leaves out a ticket the person can no longer read.
func (sent presenceFeed) changes(r *http.Request, h *Handler, store restjobs.ThreadChangeStore, caller restserver.Principal) []string {
	open := h.threadPresence.threads(caller.ID)
	for id := range sent {
		if _, still := open[id]; !still {
			delete(sent, id)
		}
	}
	changed := map[string]presenceSent{}
	var ids []string
	for id, tabs := range open {
		data, err := json.Marshal(struct {
			ID     string          `json:"id"`
			People []presentPerson `json:"people"`
		}{id, h.presentPeople(id, caller.ID)})
		before := sent[id]
		opened := slices.ContainsFunc(tabs, func(tab string) bool { return !slices.Contains(before.tabs, tab) })
		if err != nil || string(data) == before.data && !opened {
			continue
		}
		changed[id] = presenceSent{tabs, string(data)}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), presenceRead)
	defer cancel()
	readers, err := store.ThreadReaders(ctx, ids)
	if err != nil {
		return nil // Tried again at the next look.
	}
	person := h.viewer(r, caller).fresh()
	if _, err := person.openProjects(); err != nil {
		return nil
	}
	sees := person.SeesThreads()
	var events []string
	for _, id := range ids {
		if thread, ok := readers[id]; ok && sees(thread) {
			sent[id] = changed[id]
			events = append(events, changed[id].data)
		}
	}
	return events
}
