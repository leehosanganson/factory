package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	// threadEventsPath is the board event stream. It sits under /v1/threads/, so it is routed before a Thread ID.
	threadEventsPath = "/v1/threads/events"
	// threadEventsGap is the shortest time between two threads events on one connection.
	threadEventsGap = time.Second
	// threadEventsStart is how long a new connection waits for the store to start watching.
	threadEventsStart = 10 * time.Second
)

// threadEvents is the board event stream of this API process. However many people watch, one watch of the
// store runs, and only while someone is connected. Its connections have their own cap.
type threadEvents struct {
	slots *streamSlots
	// gap, ping and lifetime time a stream; tests shorten them.
	gap, ping, lifetime time.Duration

	mu   sync.Mutex
	feed *threadFeed
	// closed closes when the server shuts down.
	closed chan struct{}
	once   sync.Once
}

// threadFeed is one watch of the store and the connections it feeds.
type threadFeed struct {
	stop context.CancelFunc
	// ready closes when the watch sees every later change. done closes when the watch ended.
	ready, done chan struct{}
	// subs is guarded by threadEvents.mu.
	subs map[*threadSubscriber]struct{}
}

// threadSubscriber collects the changed Threads, canvases, calendar entries and files one connection has not sent yet.
type threadSubscriber struct {
	signal chan struct{}

	mu      sync.Mutex
	pending map[string]restjobs.ThreadReaders
	// canvases are the cards that moved, by canvas. Only which cards, once each: their places are not sent.
	canvases map[canvasAddress]map[restjobs.CanvasPlace]struct{}
	// calendar has the projects whose events or schedules changed. An event with no project has an empty name.
	calendar map[string]struct{}
	// noteProjects has the projects in which a note or a picture changed.
	noteProjects map[string]struct{}
}

func newThreadEvents() *threadEvents {
	return &threadEvents{slots: newStreamSlots(), gap: threadEventsGap, ping: liveStreamPing, lifetime: liveStreamLifetime, closed: make(chan struct{})}
}

// EndThreadEvents ends every open board event stream. The server calls it when it shuts down, so a
// dashboard left open does not hold the shutdown until its timeout.
func (h *Handler) EndThreadEvents() {
	h.threadEvents.once.Do(func() { close(h.threadEvents.closed) })
}

// subscribe adds a connection to the feed, and starts the feed for the first one.
func (e *threadEvents) subscribe(store restjobs.ThreadChangeStore) (*threadFeed, *threadSubscriber) {
	sub := &threadSubscriber{signal: make(chan struct{}, 1), pending: map[string]restjobs.ThreadReaders{}, canvases: map[canvasAddress]map[restjobs.CanvasPlace]struct{}{}, calendar: map[string]struct{}{}, noteProjects: map[string]struct{}{}}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.feed == nil {
		ctx, cancel := context.WithCancel(context.Background())
		e.feed = &threadFeed{stop: cancel, ready: make(chan struct{}), done: make(chan struct{}), subs: map[*threadSubscriber]struct{}{}}
		go e.run(ctx, e.feed, store)
	}
	e.feed.subs[sub] = struct{}{}
	return e.feed, sub
}

// unsubscribe removes a connection, and stops the feed after the last one.
func (e *threadEvents) unsubscribe(feed *threadFeed, sub *threadSubscriber) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(feed.subs, sub)
	if len(feed.subs) == 0 {
		feed.stop()
		if e.feed == feed {
			e.feed = nil
		}
	}
}

// run watches the store until the feed stops or the watch fails. Closing done ends every connection of the
// feed; the clients reconnect and read the list again, so a failed watch never hides a change.
func (e *threadEvents) run(ctx context.Context, feed *threadFeed, store restjobs.ThreadChangeStore) {
	defer feed.stop()
	_ = store.WatchThreadChanges(ctx, func() { close(feed.ready) }, func(ids []string) error {
		readers, err := store.ThreadReaders(ctx, ids)
		if err != nil {
			return err
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		for sub := range feed.subs {
			sub.add(readers)
		}
		return nil
	})
	e.mu.Lock()
	if e.feed == feed {
		e.feed = nil
	}
	e.mu.Unlock()
	close(feed.done)
}

func (s *threadSubscriber) add(changed map[string]restjobs.ThreadReaders) {
	if len(changed) == 0 {
		return
	}
	s.mu.Lock()
	for id, readers := range changed {
		s.pending[id] = readers
	}
	s.mu.Unlock()
	select {
	case s.signal <- struct{}{}:
	default:
	}
}

// take empties the pending Threads and returns the IDs visible accepts, sorted.
func (s *threadSubscriber) take(visible func(restjobs.ThreadReaders) bool) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := []string{}
	for id, readers := range s.pending {
		if visible(readers) {
			ids = append(ids, id)
		}
	}
	clear(s.pending)
	slices.Sort(ids)
	return ids
}

// canvasChanged tells every connection of this API process that these cards moved on a canvas.
func (e *threadEvents) canvasChanged(at canvasAddress, cards []restjobs.CanvasPlace) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.feed == nil || len(cards) == 0 {
		return
	}
	for sub := range e.feed.subs {
		sub.addCanvas(at, cards)
	}
}

func (s *threadSubscriber) addCanvas(at canvasAddress, cards []restjobs.CanvasPlace) {
	s.mu.Lock()
	if s.canvases[at] == nil {
		s.canvases[at] = map[restjobs.CanvasPlace]struct{}{}
	}
	for _, card := range cards {
		s.canvases[at][restjobs.CanvasPlace{Folder: card.Folder, Item: card.Item}] = struct{}{}
	}
	s.mu.Unlock()
	select {
	case s.signal <- struct{}{}:
	default:
	}
}

// takeCanvases empties the pending canvases.
func (s *threadSubscriber) takeCanvases() map[canvasAddress][]restjobs.CanvasPlace {
	s.mu.Lock()
	defer s.mu.Unlock()
	taken := make(map[canvasAddress][]restjobs.CanvasPlace, len(s.canvases))
	for at, cards := range s.canvases {
		taken[at] = slices.Collect(maps.Keys(cards))
	}
	clear(s.canvases)
	return taken
}

// calendarChanged tells every connection of this API process that an event or a schedule of these projects changed.
func (e *threadEvents) calendarChanged(aliases ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.feed == nil {
		return
	}
	for sub := range e.feed.subs {
		sub.addCalendar(aliases)
	}
}

func (s *threadSubscriber) addCalendar(aliases []string) {
	s.mu.Lock()
	for _, alias := range aliases {
		s.calendar[alias] = struct{}{}
	}
	s.mu.Unlock()
	select {
	case s.signal <- struct{}{}:
	default:
	}
}

// takeCalendar empties the changed projects and reports whether one of them is open.
func (s *threadSubscriber) takeCalendar(open func(string) bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := slices.ContainsFunc(slices.Collect(maps.Keys(s.calendar)), open)
	clear(s.calendar)
	return changed
}

// notesChanged tells every connection of this API process that a note or a picture of this project changed.
func (e *threadEvents) notesChanged(alias string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.feed == nil {
		return
	}
	for sub := range e.feed.subs {
		sub.addNotes(alias)
	}
}

func (s *threadSubscriber) addNotes(alias string) {
	s.mu.Lock()
	s.noteProjects[alias] = struct{}{}
	s.mu.Unlock()
	select {
	case s.signal <- struct{}{}:
	default:
	}
}

// takeNotes empties the changed projects and returns the open ones, sorted.
func (s *threadSubscriber) takeNotes(open func(string) bool) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	aliases := slices.DeleteFunc(slices.Sorted(maps.Keys(s.noteProjects)), func(alias string) bool { return !open(alias) })
	clear(s.noteProjects)
	return aliases
}

type sessionCheckContextKey struct{}

// WithSessionCheck lets a long stream ask whether the browser session that opened it still may use Factory.
func WithSessionCheck(ctx context.Context, current func() bool) context.Context {
	return context.WithValue(ctx, sessionCheckContextKey{}, current)
}

func sessionStillValid(r *http.Request) bool {
	current, ok := r.Context().Value(sessionCheckContextKey{}).(func() bool)
	return !ok || current()
}

// streamThreadEvents serves GET /v1/threads/events: a ready event once later changes will be seen, then a
// threads event with the IDs of changed Threads the caller may read, at most one per gap. A presence event names who
// else has a Thread open that a person has open in the dashboard. A canvas event names a project page of the dashboard on
// which cards moved. A calendar event says, with no more detail, that an event or a schedule the caller may see changed.
// A notes event names the projects the caller may open in which a note or a picture changed, and not which one.
// It sends nothing else about a Thread, and nothing at all when only what is hidden from the caller changed.
// While the project access cannot be read it holds the changes back and tries again. There is no replay.
func (h *Handler) streamThreadEvents(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid_request", "This stream takes no query parameters.")
		return
	}
	store, ok := h.manager.(restjobs.ThreadChangeStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "thread_unavailable", "Thread operations are unavailable.")
		return
	}
	events := h.threadEvents
	release, ok := events.slots.acquire(caller.ID)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "stream_capacity", "Event stream capacity is full.")
		return
	}
	defer release()
	feed, sub := events.subscribe(store)
	defer events.unsubscribe(feed, sub)
	if err := feed.waitReady(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "thread_unavailable", "Thread operations are unavailable.")
		return
	}

	controller := http.NewResponseController(w)
	streamDeadline := time.Now().Add(events.lifetime)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if writeStreamControl(w, controller, streamDeadline, "ready", "{}") != nil {
		return
	}
	lifetime := time.NewTimer(events.lifetime)
	defer lifetime.Stop()
	ping := time.NewTicker(events.ping)
	defer ping.Stop()
	// The session is checked once per gap, so signing out ends the stream even when no Thread changes. Then the
	// stream also looks at who has the caller's open tickets open.
	session := time.NewTicker(events.gap)
	defer session.Stop()
	// next is set while a change waits for the gap after the last event.
	var next <-chan time.Time
	last := time.Now().Add(-events.gap)
	present := presenceFeed{}
	inDashboard := callerKind(r, caller)&dashboard != 0
	for {
		select {
		case <-r.Context().Done():
			return
		case <-lifetime.C:
			return
		case <-feed.done:
			return
		case <-events.closed:
			return
		case <-session.C:
			if !sessionStillValid(r) {
				return
			}
			if !inDashboard {
				continue
			}
			for _, data := range present.changes(r, h, store, caller) {
				if writeStreamControl(w, controller, streamDeadline, "presence", data) != nil {
					return
				}
			}
		case <-ping.C:
			if writeStreamHeartbeat(w, controller, streamDeadline) != nil {
				return
			}
		case <-sub.signal:
			if next == nil {
				next = time.After(time.Until(last.Add(events.gap)))
			}
		case <-next:
			next = nil
			if !sessionStillValid(r) {
				return
			}
			person := h.viewer(r, caller).fresh()
			if _, err := person.openProjects(); err != nil {
				// The changes stay pending, and only an open stream can send them later. A client that
				// reconnects could not read the list now either.
				next = time.After(events.gap)
				continue
			}
			if ids := sub.take(person.SeesThreads()); len(ids) > 0 {
				data, err := json.Marshal(struct {
					IDs []string `json:"ids"`
				}{ids})
				if err != nil || writeStreamControl(w, controller, streamDeadline, "threads", string(data)) != nil {
					return
				}
				last = time.Now()
			}
			if sub.takeCalendar(person.CanOpen) {
				if writeStreamControl(w, controller, streamDeadline, "calendar", "{}") != nil {
					return
				}
				last = time.Now()
			}
			if projects := sub.takeNotes(person.CanOpen); len(projects) > 0 {
				data, err := json.Marshal(struct {
					Projects []string `json:"projects"`
				}{projects})
				if err != nil || writeStreamControl(w, controller, streamDeadline, "notes", string(data)) != nil {
					return
				}
				last = time.Now()
			}
			for at, cards := range sub.takeCanvases() {
				if !inDashboard {
					break // An API token has no canvas.
				}
				hears, err := person.HearsOfCards(r.Context(), at, cards)
				if err != nil {
					next = time.After(events.gap) // Kept for later, like the Threads above.
					sub.addCanvas(at, cards)
					continue
				}
				if !hears {
					continue
				}
				data, err := json.Marshal(at)
				if err != nil || writeStreamControl(w, controller, streamDeadline, "canvas", string(data)) != nil {
					return
				}
				last = time.Now()
			}
		}
	}
}

func (f *threadFeed) waitReady(ctx context.Context) error {
	start := time.NewTimer(threadEventsStart)
	defer start.Stop()
	select {
	case <-f.ready:
		return nil
	case <-f.done:
	case <-start.C:
	case <-ctx.Done():
	}
	return errors.New("Thread events are unavailable")
}
