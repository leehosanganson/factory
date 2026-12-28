package restapi

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// boardStream is one open connection. blocks holds each event or comment as it was sent.
type boardStream struct {
	t      *testing.T
	status int
	header http.Header
	body   string
	blocks chan string
	cancel context.CancelFunc
}

// boardEventServer serves the handler over HTTP with short stream times. The header X-Test-User picks a
// dashboard session: "admin" is the operator, any other name a submitter. Without it the bearer token counts.
func boardEventServer(t *testing.T, manager restjobs.Manager) (*Handler, *httptest.Server) {
	t.Helper()
	handler := ownerControlHandler(t, manager)
	handler.config.DashboardOperatorID = "admin"
	handler.threadEvents.gap = 200 * time.Millisecond
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch user := r.Header.Get("X-Test-User"); user {
		case "":
			handler.ServeHTTP(w, r)
		case "admin":
			handler.ServeAsDashboardOperator(w, r)
		default:
			handler.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: user, Role: "submitter"})
		}
	}))
	t.Cleanup(server.Close)
	return handler, server
}

func openBoardStream(t *testing.T, server *httptest.Server, header, value string) *boardStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/v1/threads/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set(header, value)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	stream := &boardStream{t: t, status: response.StatusCode, header: response.Header, blocks: make(chan string, 256), cancel: cancel}
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		stream.body = string(body)
		return stream
	}
	go func() {
		defer close(stream.blocks)
		defer response.Body.Close()
		var lines []string
		for scanner := bufio.NewScanner(response.Body); scanner.Scan(); {
			if scanner.Text() != "" {
				lines = append(lines, scanner.Text())
				continue
			}
			stream.blocks <- strings.Join(lines, "\n")
			lines = nil
		}
	}()
	return stream
}

func openReadyBoardStream(t *testing.T, server *httptest.Server, header, value string) *boardStream {
	t.Helper()
	stream := openBoardStream(t, server, header, value)
	if stream.status != http.StatusOK || stream.header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("open = %d %s %s", stream.status, stream.header.Get("Content-Type"), stream.body)
	}
	if first := stream.next(); first != "event: ready\ndata: {}" {
		t.Fatalf("first event = %q, want ready", first)
	}
	return stream
}

func (s *boardStream) next() string {
	s.t.Helper()
	select {
	case block, ok := <-s.blocks:
		if !ok {
			s.t.Fatal("the stream ended")
		}
		return block
	case <-time.After(5 * time.Second):
		s.t.Fatal("no event within 5 seconds")
	}
	return ""
}

// ids reads one threads event, which holds the IDs and nothing else.
func (s *boardStream) ids() []string {
	s.t.Helper()
	block := s.next()
	data, ok := strings.CutPrefix(block, "event: threads\ndata: ")
	var event map[string][]string
	if !ok || json.Unmarshal([]byte(data), &event) != nil || len(event) != 1 || len(event["ids"]) == 0 {
		s.t.Fatalf("event = %q, want a threads event with ids only", block)
	}
	return event["ids"]
}

func (s *boardStream) silent(wait time.Duration) {
	s.t.Helper()
	select {
	case block, ok := <-s.blocks:
		s.t.Fatalf("got %q (open %v), want nothing", block, ok)
	case <-time.After(wait):
	}
}

func (s *boardStream) wantEnd(why string) {
	s.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-s.blocks:
			if !ok {
				return
			}
		case <-deadline:
			s.t.Fatalf("the stream stayed open after %s", why)
		}
	}
}

func setPriority(t *testing.T, store restjobs.ThreadStore, id, priority string) {
	t.Helper()
	if _, err := store.SetThreadPriorityAs(id, "admin", true, priority); err != nil {
		t.Fatal(err)
	}
}

// Each caller gets the IDs of the tickets they may read, as the lists show them, and a change to a hidden
// ticket sends nothing at all.
func TestThreadEventsNeverNameHiddenTickets(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	mine := boardThread(t, manager, "alice", "mine")
	retired, _, err := manager.AdmitThreadAs("retired", "alice", restjobs.Request{Repository: "retired", Task: "gone project"})
	if err != nil {
		t.Fatal(err)
	}
	hidden := retired.Thread.ID
	_, server := boardEventServer(t, manager)
	bearer := func(name string) *boardStream {
		return openReadyBoardStream(t, server, "Authorization", "Bearer "+namedPrincipalToken(name))
	}
	streams := map[string]*boardStream{
		"operator bearer": bearer("admin"), "submitter bearer": bearer("alice"), "teammate bearer": bearer("bob"),
		"operator dashboard": openReadyBoardStream(t, server, "X-Test-User", "admin"), "teammate dashboard": openReadyBoardStream(t, server, "X-Test-User", "bob"),
	}
	sees := func(id string, names ...string) {
		t.Helper()
		for name, stream := range streams {
			if slices.Contains(names, name) {
				if got := stream.ids(); !slices.Equal(got, []string{id}) {
					t.Errorf("%s got %v, want only %s", name, got, id)
				}
			} else {
				stream.silent(300 * time.Millisecond)
			}
		}
	}
	setPriority(t, manager, mine, "high")
	sees(mine, "operator bearer", "submitter bearer", "operator dashboard", "teammate dashboard")
	setPriority(t, manager, hidden, "high")
	sees(hidden, "operator bearer", "submitter bearer", "operator dashboard")
}

// A burst arrives as one event right away and at most one more per gap, each ID once per event.
func TestThreadEventsMergeBursts(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	one, two := boardThread(t, manager, "alice", "one"), boardThread(t, manager, "alice", "two")
	handler, server := boardEventServer(t, manager)
	gap := 500 * time.Millisecond
	handler.threadEvents.gap = gap
	stream := openReadyBoardStream(t, server, "X-Test-User", "admin")
	start := time.Now()
	setPriority(t, manager, one, "low")
	if got := stream.ids(); !slices.Equal(got, []string{one}) {
		t.Fatalf("first event=%v, want %s", got, one)
	}
	for i := range 20 {
		priority := []string{"high", "medium"}[i%2]
		setPriority(t, manager, one, priority)
		setPriority(t, manager, two, priority)
	}
	want := []string{one, two}
	slices.Sort(want)
	if got := stream.ids(); !slices.Equal(got, want) {
		t.Fatalf("merged event=%v, want %v", got, want)
	}
	if elapsed := time.Since(start); elapsed < gap {
		t.Fatalf("two events within %s, want at least %s between them", elapsed, gap)
	}
	stream.silent(gap + 200*time.Millisecond)
}

func TestThreadEventsSignalCommentsRunsAndNewTickets(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	id := boardThread(t, manager, "alice", "one")
	_, server := boardEventServer(t, manager)
	stream := openReadyBoardStream(t, server, "X-Test-User", "bob")
	if _, err := manager.AddComment(t.Context(), restjobs.Comment{ThreadID: id, Author: "alice", Key: "c", Body: "a private word"}); err != nil {
		t.Fatal(err)
	}
	if got := stream.ids(); !slices.Equal(got, []string{id}) {
		t.Fatalf("comment event=%v", got)
	}
	claim, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if got := stream.ids(); !slices.Equal(got, []string{id}) {
		t.Fatalf("run event=%v", got)
	}
	if err := manager.RecordStepForAttempt(claim.Attempt, restjobs.Step{Code: "reading", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if got := stream.ids(); !slices.Equal(got, []string{id}) {
		t.Fatalf("step event=%v", got)
	}
	added := boardThread(t, manager, "alice", "two")
	if got := stream.ids(); !slices.Equal(got, []string{added}) {
		t.Fatalf("new ticket event=%v", got)
	}
}

func TestThreadEventsHeartbeatAndLifetime(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	handler, server := boardEventServer(t, manager)
	if handler.threadEvents.ping != 15*time.Second {
		t.Fatalf("heartbeat every %s, want 15s", handler.threadEvents.ping)
	}
	handler.threadEvents.ping, handler.threadEvents.lifetime = 50*time.Millisecond, 400*time.Millisecond
	stream := openReadyBoardStream(t, server, "X-Test-User", "admin")
	if block := stream.next(); block != ": heartbeat" {
		t.Fatalf("got %q, want a comment heartbeat", block)
	}
	stream.wantEnd("its lifetime")
}

func TestThreadEventsCapsAndRequestShape(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	handler, server := boardEventServer(t, manager)
	if cap(handler.threadEvents.slots.open) != 256 {
		t.Fatalf("process cap=%d, want 256", cap(handler.threadEvents.slots.open))
	}
	var open []*boardStream
	for range 16 {
		open = append(open, openReadyBoardStream(t, server, "X-Test-User", "bob"))
	}
	if refused := openBoardStream(t, server, "X-Test-User", "bob"); refused.status != http.StatusServiceUnavailable || !strings.Contains(refused.body, `"stream_capacity"`) {
		t.Fatalf("stream 17 = %d %s, want 503 stream_capacity", refused.status, refused.body)
	}
	openReadyBoardStream(t, server, "X-Test-User", "dana")
	// A closed connection gives its place back.
	open[0].cancel()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if stream := openBoardStream(t, server, "X-Test-User", "bob"); stream.status == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a closed stream kept its place")
		}
	}

	token := namedPrincipalToken("alice")
	for _, refused := range []struct {
		method, path, token string
		want                int
	}{
		{http.MethodGet, "/v1/threads/events?after=1", token, http.StatusBadRequest},
		{http.MethodPost, "/v1/threads/events", namedPrincipalToken("admin"), http.StatusMethodNotAllowed},
		{http.MethodGet, "/v1/threads/events", "wrong", http.StatusUnauthorized},
	} {
		if res := jsonRequest(handler, refused.method, refused.path, "", refused.token); res.Code != refused.want {
			t.Errorf("%s %s = %d, want %d", refused.method, refused.path, res.Code, refused.want)
		}
	}
}

// countingChanges counts the watches and can fail them, as a lost database connection does.
type countingChanges struct {
	*restjobs.LocalManager
	started, ended chan struct{}
	fail           chan struct{}
}

func (c *countingChanges) WatchThreadChanges(ctx context.Context, ready func(), report func([]string) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-c.fail:
			cancel()
		case <-ctx.Done():
		}
	}()
	c.started <- struct{}{}
	defer func() { c.ended <- struct{}{} }()
	return c.LocalManager.WatchThreadChanges(ctx, ready, report)
}

// Every connection of a process shares one watch, which runs only while someone is connected. When it
// fails the streams end, so clients reconnect and load the list again.
func TestThreadEventsShareOneWatch(t *testing.T) {
	store := &countingChanges{LocalManager: newTestManager(t, managerConfig(4, 8, 8)), started: make(chan struct{}, 8), ended: make(chan struct{}, 8), fail: make(chan struct{})}
	_, server := boardEventServer(t, store)
	wait := func(what string, signal chan struct{}) {
		t.Helper()
		select {
		case <-signal:
		case <-time.After(5 * time.Second):
			t.Fatalf("the watch did not %s", what)
		}
	}
	first, second := openReadyBoardStream(t, server, "X-Test-User", "admin"), openReadyBoardStream(t, server, "X-Test-User", "bob")
	wait("start", store.started)
	if len(store.started) != 0 {
		t.Fatal("two connections started two watches")
	}
	first.cancel()
	second.cancel()
	wait("stop after the last connection", store.ended)

	third := openReadyBoardStream(t, server, "X-Test-User", "admin")
	wait("start again", store.started)
	store.fail <- struct{}{}
	third.wantEnd("the watch failed")
	wait("end", store.ended)
	openReadyBoardStream(t, server, "X-Test-User", "admin")
}

func TestThreadEventsEndWithTheirSessionAndTheServer(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	id := boardThread(t, manager, "alice", "one")
	handler := ownerControlHandler(t, manager)
	handler.threadEvents.gap = 50 * time.Millisecond
	valid := make(chan bool, 1)
	valid <- true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		check := func() bool { current := <-valid; valid <- current; return current }
		handler.ServeAsDashboardSubmitter(w, r.WithContext(WithSessionCheck(r.Context(), check)), restserver.Principal{ID: "alice", Role: "submitter"})
	}))
	t.Cleanup(server.Close)
	stream := openReadyBoardStream(t, server, "X-Test-User", "alice")
	<-valid
	valid <- false
	stream.wantEnd("sign-out")
	setPriority(t, manager, id, "high")

	<-valid
	valid <- true
	open := openReadyBoardStream(t, server, "X-Test-User", "alice")
	handler.EndThreadEvents()
	open.wantEnd("the server shut down")
}

// A project taken away stops at the next event, without a new connection.
func TestThreadEventsFollowProjectAccess(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	id := boardThread(t, manager, "alice", "one")
	handler := ownerControlHandler(t, manager)
	request := httptest.NewRequest(http.MethodGet, "/v1/threads/events", nil)
	request = request.WithContext(context.WithValue(request.Context(), dashboardSubmitterContextKey{}, true))
	bob := restserver.Principal{ID: "bob", Role: "submitter"}
	readers, err := manager.ThreadReaders(t.Context(), []string{id})
	if err != nil {
		t.Fatal(err)
	}
	if !handler.viewer(request, bob).SeesThreads()(readers[id]) {
		t.Fatal("a teammate does not see a ticket of a shared project")
	}
	delete(handler.config.RepositoryAliases, "widget")
	if handler.viewer(request, bob).SeesThreads()(readers[id]) {
		t.Fatal("a teammate still sees a ticket of a removed project")
	}
	if handler.viewer(request, bob).SeesThreads()(restjobs.ThreadReaders{Submitter: "alice"}) {
		t.Fatal("a teammate sees a ticket without a project")
	}
}
