package restapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// manualLiveClock is a livepage.Clock that moves only when a test advances it.
type manualLiveClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []manualLiveTimer
}

type manualLiveTimer struct {
	at time.Time
	f  func()
}

func (c *manualLiveClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualLiveClock) AfterFunc(d time.Duration, f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timers = append(c.timers, manualLiveTimer{at: c.now.Add(d), f: f})
}

// Advance moves the time on and runs the timers that are due, including ones they set.
func (c *manualLiveClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
	for {
		c.mu.Lock()
		index := slices.IndexFunc(c.timers, func(timer manualLiveTimer) bool { return !timer.at.After(c.now) })
		if index < 0 {
			c.mu.Unlock()
			return
		}
		f := c.timers[index].f
		c.timers = slices.Delete(c.timers, index, index+1)
		c.mu.Unlock()
		f()
	}
}

// recordingPages is the fake page store that also counts saves and can refuse the next ones.
type recordingPages struct {
	*fakePages
	mu       sync.Mutex
	saves    []string
	failNext error
	credits  []string
}

func (p *recordingPages) Save(ctx context.Context, notebook, pagePath, content, baseHash, credits string) (json.RawMessage, error) {
	p.mu.Lock()
	p.saves = append(p.saves, content)
	p.credits = append(p.credits, credits)
	fail := p.failNext
	p.failNext = nil
	p.mu.Unlock()
	if fail != nil {
		return nil, fail
	}
	return p.fakePages.Save(ctx, notebook, pagePath, content, baseHash, credits)
}

// serve makes the pages the notes of the notebook "plan" in the database.
func (p *recordingPages) serve(h *Handler) {
	notes := newMemoryNotes(nil)
	notes.fakePages = p.fakePages
	h.keepNotebooksIn(notes)
	h.pages = p
}

func (p *recordingPages) saveCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.saves)
}

func (p *recordingPages) disk() string {
	p.fakePages.mu.Lock()
	defer p.fakePages.mu.Unlock()
	return p.fakePages.pages["plan/pages/welcome.md"]
}

func (p *recordingPages) setDisk(text string) {
	p.fakePages.mu.Lock()
	defer p.fakePages.mu.Unlock()
	p.fakePages.pages["plan/pages/welcome.md"] = text
}

// welcomeKey is the live key of the page that the harness serves.
var welcomeKey = liveNotePrefix + memoryNoteID("plan", "pages/welcome.md")

const livePath = "/v1/folder/notebooks/plan/pages/welcome.md/live"

type liveHarness struct {
	t       *testing.T
	handler *Handler
	pages   *recordingPages
	clock   *manualLiveClock
	server  *httptest.Server
}

// newLiveHarness serves the handler over HTTP, so streams flush as they would for a browser. The
// header X-Test-User picks the caller: "alice" is a dashboard submitter, anyone else the operator
// "admin".
func newLiveHarness(t *testing.T, text string) *liveHarness {
	t.Helper()
	folderClock := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	handler := folderOperatorHandler(t, &folderClock)
	clock := &manualLiveClock{now: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
	handler.live = newLivePages(clock)
	pages := &recordingPages{fakePages: &fakePages{pages: map[string]string{"plan/pages/welcome.md": text}}}
	pages.serve(handler)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-User") == "alice" {
			handler.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: "alice", Role: "submitter"})
			return
		}
		handler.ServeAsDashboardOperator(w, r)
	}))
	t.Cleanup(server.Close)
	return &liveHarness{t: t, handler: handler, pages: pages, clock: clock, server: server}
}

func (x *liveHarness) send(user, method, path, key, body string) (int, http.Header, []byte) {
	x.t.Helper()
	request, err := http.NewRequest(method, x.server.URL+path, strings.NewReader(body))
	if err != nil {
		x.t.Fatal(err)
	}
	request.Header.Set("X-Test-User", user)
	request.Header.Set("Content-Type", "application/json")
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		x.t.Fatal(err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	return response.StatusCode, response.Header, data
}

// decodeStrict decodes a body into a contract type and refuses unknown fields.
func decodeStrict(t *testing.T, data []byte, destination any) {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		t.Fatalf("decode %T from %s: %v", destination, data, err)
	}
}

// wantLiveError checks a refusal's status and code, decoding it as the contract's error body.
func wantLiveError(t *testing.T, status int, data []byte, wantStatus int, code string) livepage.ErrorResponse {
	t.Helper()
	var body livepage.ErrorResponse
	decodeStrict(t, data, &body)
	if status != wantStatus || body.Error.Code != code {
		t.Fatalf("answer %d %s, want %d %s", status, data, wantStatus, code)
	}
	return body
}

// sameKeysAsFixture checks that data has the top-level fields of a contract fixture, leaving out the
// ones in optional.
func sameKeysAsFixture(t *testing.T, data []byte, fixture string, optional ...string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("../../docs/roadmap/live-editing-fixtures", fixture))
	if err != nil {
		t.Fatal(err)
	}
	keys := func(data []byte) []string {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(data, &object); err != nil {
			t.Fatalf("not an object: %s", data)
		}
		var out []string
		for key := range object {
			if !slices.Contains(optional, key) {
				out = append(out, key)
			}
		}
		slices.Sort(out)
		return out
	}
	if got, want := keys(data), keys(raw); !slices.Equal(got, want) {
		t.Fatalf("fields %v, fixture %s has %v", got, fixture, want)
	}
}

func (x *liveHarness) open(user string) livepage.Snapshot {
	x.t.Helper()
	status, _, data := x.send(user, http.MethodGet, livePath, "", "")
	if status != http.StatusOK {
		x.t.Fatalf("open as %s: %d %s", user, status, data)
	}
	var snapshot livepage.Snapshot
	decodeStrict(x.t, data, &snapshot)
	sameKeysAsFixture(x.t, data, "response-open.json")
	return snapshot
}

func (x *liveHarness) step(user string, snapshot livepage.Snapshot, baseRev int, stepID, changes string) (int, []byte) {
	x.t.Helper()
	body := fmt.Sprintf(`{"epoch":%q,"base_rev":%d,"client_id":%q,"step_id":%q,"changes":%s}`, snapshot.Epoch, baseRev, snapshot.You.ClientID, stepID, changes)
	status, _, data := x.send(user, http.MethodPost, livePath+"/steps", stepID, body)
	return status, data
}

func (x *liveHarness) mustStep(user string, snapshot livepage.Snapshot, baseRev int, stepID, changes string) livepage.StepsResponse {
	x.t.Helper()
	status, data := x.step(user, snapshot, baseRev, stepID, changes)
	if status != http.StatusOK {
		x.t.Fatalf("step %s: %d %s", stepID, status, data)
	}
	var response livepage.StepsResponse
	decodeStrict(x.t, data, &response)
	sameKeysAsFixture(x.t, data, "response-steps.json")
	return response
}

func (x *liveHarness) save(user string, snapshot livepage.Snapshot, key string) livepage.SaveResponse {
	x.t.Helper()
	status, _, data := x.send(user, http.MethodPost, livePath+"/save", key, fmt.Sprintf(`{"epoch":%q}`, snapshot.Epoch))
	if status != http.StatusOK {
		x.t.Fatalf("save: %d %s", status, data)
	}
	var response livepage.SaveResponse
	decodeStrict(x.t, data, &response)
	sameKeysAsFixture(x.t, data, "response-save.json", "commit")
	return response
}

func (x *liveHarness) session() *livepage.Session {
	x.t.Helper()
	live := x.handler.live.lookup("plan", welcomeKey)
	if live == nil {
		x.t.Fatal("no live session")
	}
	return live.session
}

// sseFrame is one Server-Sent Events frame.
type sseFrame struct {
	event, id string
	data      []byte
}

type liveStream struct {
	t      *testing.T
	cancel context.CancelFunc
	frames chan sseFrame
	status int
	body   []byte
}

// stream opens the events route. query is the raw query; lastEventID is sent when not empty.
func (x *liveHarness) stream(user, query, lastEventID string) *liveStream {
	x.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	x.t.Cleanup(cancel)
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, x.server.URL+livePath+"/events?"+query, nil)
	request.Header.Set("X-Test-User", user)
	if lastEventID != "" {
		request.Header.Set("Last-Event-ID", lastEventID)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		x.t.Fatal(err)
	}
	stream := &liveStream{t: x.t, cancel: cancel, frames: make(chan sseFrame, 64), status: response.StatusCode}
	if response.StatusCode != http.StatusOK {
		stream.body, _ = io.ReadAll(response.Body)
		response.Body.Close()
		close(stream.frames)
		return stream
	}
	if got := response.Header.Get("Content-Type"); got != "text/event-stream" {
		x.t.Fatalf("stream content type %q", got)
	}
	go func() {
		defer close(stream.frames)
		defer response.Body.Close()
		scanner := bufio.NewScanner(response.Body)
		var frame sseFrame
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case line == "":
				if frame.event != "" {
					stream.frames <- frame
				}
				frame = sseFrame{}
			case strings.HasPrefix(line, "event: "):
				frame.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "id: "):
				frame.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "data: "):
				frame.data = []byte(strings.TrimPrefix(line, "data: "))
			}
		}
	}()
	return stream
}

func (x *liveHarness) streamFor(user string, snapshot livepage.Snapshot) *liveStream {
	return x.stream(user, fmt.Sprintf("client_id=%s&epoch=%s&from_seq=%d", snapshot.You.ClientID, snapshot.Epoch, snapshot.Seq), "")
}

// next returns the next frame other than pings and participant events.
func (s *liveStream) next() sseFrame {
	s.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; {
		frame, ok := s.nextAny()
		if !ok || time.Now().After(deadline) {
			s.t.Fatalf("no such event within 5 seconds; the stream is open: %t", ok)
		}
		if frame.event != livepage.EventPing && frame.event != livepage.EventParticipantJoin && frame.event != livepage.EventParticipantLeave {
			return frame
		}
	}
}

func (s *liveStream) nextAny() (sseFrame, bool) {
	s.t.Helper()
	select {
	case frame, ok := <-s.frames:
		return frame, ok
	case <-time.After(5 * time.Second):
		s.t.Fatal("no event within 5 seconds")
		return sseFrame{}, false
	}
}

// ended reports whether the stream closes after the frames already read.
func (s *liveStream) ended() bool {
	select {
	case _, ok := <-s.frames:
		return !ok
	case <-time.After(5 * time.Second):
		return false
	}
}

func stepsOf(t *testing.T, frame sseFrame) livepage.StepsEvent {
	t.Helper()
	if frame.event != livepage.EventSteps {
		t.Fatalf("event %s %s, want steps", frame.event, frame.data)
	}
	var event livepage.StepsEvent
	decodeStrict(t, frame.data, &event)
	if frame.id != fmt.Sprintf("%s:%d", event.Epoch, event.Seq) {
		t.Fatalf("steps id %q for seq %d", frame.id, event.Seq)
	}
	return event
}

func savedOf(t *testing.T, frame sseFrame) livepage.SavedEvent {
	t.Helper()
	if frame.event != livepage.EventSaved {
		t.Fatalf("event %s %s, want saved", frame.event, frame.data)
	}
	var event livepage.SavedEvent
	decodeStrict(t, frame.data, &event)
	return event
}

func TestLivePageClientsConvergeOverHTTP(t *testing.T) {
	x := newLiveHarness(t, "abc")
	admin := x.open("admin")
	alice := x.open("alice")
	if admin.Text != "abc" || admin.Hash != textHash("abc") || admin.Rev != 0 || !admin.You.CanEdit || admin.You.User.ID != "admin" || admin.You.User.Kind != livepage.KindPerson {
		t.Fatalf("snapshot %+v", admin)
	}
	if alice.Epoch != admin.Epoch || len(alice.Participants) != 2 {
		t.Fatalf("second snapshot %+v", alice)
	}
	adminStream := x.streamFor("admin", admin)
	aliceStream := x.streamFor("alice", alice)

	first := x.mustStep("admin", admin, 0, "a1", `[3,[0,"d"]]`)
	if first.Rev != 1 {
		t.Fatalf("first step %+v", first)
	}
	// Alice sent against rev 0 too: she gets the step she missed, rebases and sends again.
	status, data := x.step("alice", alice, 0, "b1", `[[0,"_"],3]`)
	stale := wantLiveError(t, status, data, http.StatusConflict, livepage.CodeStaleRev)
	sameKeysAsFixture(t, data, "error-stale-rev.json")
	if stale.Epoch != admin.Epoch || stale.Rev == nil || *stale.Rev != 1 || len(stale.Steps) != 1 || stale.Steps[0].StepID != "a1" {
		t.Fatalf("stale %+v", stale)
	}
	second := x.mustStep("alice", alice, 1, "b2", `[[0,"_"],4]`)
	if second.Rev != 2 {
		t.Fatalf("second step %+v", second)
	}

	for name, stream := range map[string]*liveStream{"admin": adminStream, "alice": aliceStream} {
		one, two := stepsOf(t, stream.next()), stepsOf(t, stream.next())
		if one.Steps[0].StepID != "a1" || two.Steps[0].StepID != "b2" || one.Seq != first.Seq || two.Seq != second.Seq || two.Steps[0].Author.ID != "alice" {
			t.Fatalf("%s saw %+v then %+v", name, one, two)
		}
	}
	if state := x.session().State(); state.Text != "_abcd" {
		t.Fatalf("text %q", state.Text)
	}

	// A retry with the same key and body gets the first answer; a different body is refused.
	if again := x.mustStep("admin", admin, 0, "a1", `[3,[0,"d"]]`); again != first {
		t.Fatalf("retry answered %+v, want %+v", again, first)
	}
	status, data = x.step("admin", admin, 0, "a1", `[3,[0,"e"]]`)
	wantLiveError(t, status, data, http.StatusConflict, livepage.CodeIdempotencyConflict)
	status, data = x.step("admin", admin, 2, "a2", `[1]`)
	wantLiveError(t, status, data, http.StatusBadRequest, livepage.CodeInvalidChanges)

	// The key must be sent and equal step_id.
	body := fmt.Sprintf(`{"epoch":%q,"base_rev":2,"client_id":%q,"step_id":"a3","changes":[5,[0,"!"]]}`, admin.Epoch, admin.You.ClientID)
	status, _, data = x.send("admin", http.MethodPost, livePath+"/steps", "", body)
	wantLiveError(t, status, data, http.StatusBadRequest, livepage.CodeInvalidRequest)
	status, _, data = x.send("admin", http.MethodPost, livePath+"/steps", "other", body)
	wantLiveError(t, status, data, http.StatusBadRequest, livepage.CodeInvalidRequest)
	// Another person's client is unknown to the caller.
	body = fmt.Sprintf(`{"epoch":%q,"base_rev":2,"client_id":%q,"step_id":"a3","changes":[5,[0,"!"]]}`, admin.Epoch, alice.You.ClientID)
	status, _, data = x.send("admin", http.MethodPost, livePath+"/steps", "a3", body)
	wantLiveError(t, status, data, http.StatusNotFound, livepage.CodeNotFound)
	// An old epoch must open the page again.
	stale2 := admin
	stale2.Epoch = "old"
	status, data = x.step("admin", stale2, 2, "a4", `[5,[0,"!"]]`)
	if body := wantLiveError(t, status, data, http.StatusConflict, livepage.CodeEpochChanged); body.Epoch != admin.Epoch || body.Rev == nil || *body.Rev != 2 {
		t.Fatalf("epoch_changed %+v", body)
	}
}

func TestLivePageStepBodyLimit(t *testing.T) {
	x := newLiveHarness(t, "")
	admin := x.open("admin")
	large := strings.Repeat("x", maxLiveStepsBodyBytes)
	status, data := x.step("admin", admin, 0, "big", `[[0,"`+large+`"]]`)
	wantLiveError(t, status, data, http.StatusRequestEntityTooLarge, livepage.CodeStepTooLarge)
	status, data = x.step("admin", admin, 0, "bad", `[[0,7]]`)
	wantLiveError(t, status, data, http.StatusBadRequest, livepage.CodeInvalidChanges)
}

func TestLivePageStreamResumesAndResyncs(t *testing.T) {
	x := newLiveHarness(t, "abc")
	admin := x.open("admin")
	x.streamFor("admin", admin)
	x.mustStep("admin", admin, 0, "a1", `[3,[0,"d"]]`)
	x.mustStep("admin", admin, 1, "a2", `[4,[0,"e"]]`)

	// Last-Event-ID wins over the query: only the event after seq 1 is replayed.
	resumed := x.stream("admin", fmt.Sprintf("client_id=%s&epoch=%s&from_seq=0", admin.You.ClientID, admin.Epoch), admin.Epoch+":1")
	if event := stepsOf(t, resumed.next()); event.Seq != 2 || event.Steps[0].StepID != "a2" {
		t.Fatalf("resumed with %+v", event)
	}
	// The replay is followed by one participant.join per participant.
	if frame, _ := resumed.nextAny(); frame.event != livepage.EventParticipantJoin || frame.id != "" {
		t.Fatalf("after the replay: %s %q", frame.event, frame.id)
	}

	for name, test := range map[string]struct{ query, lastEventID, reason string }{
		"old epoch":         {fmt.Sprintf("client_id=%s&epoch=old&from_seq=0", admin.You.ClientID), "", livepage.ResyncEpochChanged},
		"old Last-Event-ID": {fmt.Sprintf("client_id=%s&epoch=%s&from_seq=0", admin.You.ClientID, admin.Epoch), "old:0", livepage.ResyncEpochChanged},
		"seq in the future": {fmt.Sprintf("client_id=%s&epoch=%s&from_seq=9", admin.You.ClientID, admin.Epoch), "", livepage.ResyncLogTrimmed},
	} {
		t.Run(name, func(t *testing.T) {
			stream := x.stream("admin", test.query, test.lastEventID)
			frame, _ := stream.nextAny()
			var resync livepage.ResyncEvent
			decodeStrict(t, frame.data, &resync)
			if frame.event != livepage.EventResync || frame.id != "" || resync.Reason != test.reason || resync.Epoch != admin.Epoch {
				t.Fatalf("frame %s %q %s", frame.event, frame.id, frame.data)
			}
			if !stream.ended() {
				t.Fatal("the stream stayed open after resync")
			}
		})
	}

	for name, query := range map[string]string{
		"no client":     "epoch=" + admin.Epoch,
		"bad seq":       fmt.Sprintf("client_id=%s&epoch=%s&from_seq=x", admin.You.ClientID, admin.Epoch),
		"unknown param": fmt.Sprintf("client_id=%s&epoch=%s&from_seq=0&x=1", admin.You.ClientID, admin.Epoch),
		"twice":         fmt.Sprintf("client_id=%s&client_id=%s&epoch=%s", admin.You.ClientID, admin.You.ClientID, admin.Epoch),
	} {
		if stream := x.stream("admin", query, ""); stream.status != http.StatusBadRequest {
			t.Errorf("%s: status %d %s", name, stream.status, stream.body)
		}
	}
	if stream := x.stream("admin", "client_id=c-unknown&epoch="+admin.Epoch, ""); stream.status != http.StatusNotFound {
		t.Errorf("unknown client: %d %s", stream.status, stream.body)
	}
	// Only the events route takes a query.
	if status, _, data := x.send("admin", http.MethodGet, livePath+"?client_id=x", "", ""); status != http.StatusBadRequest {
		t.Errorf("open with a query: %d %s", status, data)
	}
}

func TestLivePageStreamPings(t *testing.T) {
	x := newLiveHarness(t, "abc")
	x.handler.live.ping = 20 * time.Millisecond
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	for {
		frame, ok := stream.nextAny()
		if !ok {
			t.Fatal("the stream ended")
		}
		if frame.event == livepage.EventPing {
			var ping livepage.PingEvent
			decodeStrict(t, frame.data, &ping)
			if frame.id != "" || ping.At == "" {
				t.Fatalf("ping %q %s", frame.id, frame.data)
			}
			return
		}
	}
}

// Alice changes her name with the page open; the admin beside her sees it without either opening the page again.
func TestLivePageShowsANewName(t *testing.T) {
	x := newLiveHarness(t, "abc")
	x.handler.live.ping = 20 * time.Millisecond
	var name atomic.Value
	name.Store("Alice")
	x.handler.config.LivePeople = func() []Person {
		return []Person{{ID: "alice", Name: name.Load().(string), Role: "submitter", Enabled: true}}
	}
	alice, admin := x.open("alice"), x.open("admin")
	x.streamFor("alice", alice)
	stream := x.streamFor("admin", admin)
	name.Store("Alice Ray")
	for frames := 0; ; frames++ {
		frame, ok := stream.nextAny()
		if !ok || frames > 200 {
			t.Fatal("the new name never came")
		}
		if frame.event != livepage.EventParticipantJoin {
			continue
		}
		var joined livepage.ParticipantJoinEvent
		decodeStrict(t, frame.data, &joined)
		if joined.Participant.ClientID == alice.You.ClientID && joined.Participant.User.Name == "Alice Ray" {
			return
		}
	}
}

func TestLivePageStreamLifetimeEndsTheStream(t *testing.T) {
	x := newLiveHarness(t, "abc")
	x.handler.live.lifetime = 50 * time.Millisecond
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	stream.nextAny() // the participant.join
	if !stream.ended() {
		t.Fatal("the stream outlived its lifetime")
	}
}

func TestLivePagePresenceFansOutToOthers(t *testing.T) {
	x := newLiveHarness(t, "abc")
	admin := x.open("admin")
	alice := x.open("alice")
	adminStream := x.streamFor("admin", admin)
	aliceStream := x.streamFor("alice", alice)

	body := fmt.Sprintf(`{"epoch":%q,"client_id":%q,"cursor":{"anchor":1,"head":2,"rev":0}}`, alice.Epoch, alice.You.ClientID)
	if status, _, data := x.send("alice", http.MethodPost, livePath+"/presence", "", body); status != http.StatusNoContent {
		t.Fatalf("presence %d %s", status, data)
	}
	frame := adminStream.next()
	var presence livepage.PresenceEvent
	decodeStrict(t, frame.data, &presence)
	if frame.event != livepage.EventPresence || frame.id != "" || presence.ClientID != alice.You.ClientID || presence.Cursor == nil || presence.Cursor.Head != 2 {
		t.Fatalf("admin saw %s %s", frame.event, frame.data)
	}
	// The sender gets nothing back: its next event is the step that follows.
	x.mustStep("admin", admin, 0, "a1", `[3,[0,"d"]]`)
	if event := stepsOf(t, aliceStream.next()); event.Steps[0].StepID != "a1" {
		t.Fatalf("alice saw %+v", event)
	}

	body = fmt.Sprintf(`{"epoch":%q,"client_id":"c-nobody","cursor":null}`, alice.Epoch)
	status, _, data := x.send("alice", http.MethodPost, livePath+"/presence", "", body)
	wantLiveError(t, status, data, http.StatusNotFound, livepage.CodeNotFound)
	body = fmt.Sprintf(`{"epoch":"old","client_id":%q,"cursor":null}`, alice.You.ClientID)
	status, _, data = x.send("alice", http.MethodPost, livePath+"/presence", "", body)
	wantLiveError(t, status, data, http.StatusConflict, livepage.CodeEpochChanged)
}

func TestLivePageSuggestionDecisions(t *testing.T) {
	x := newLiveHarness(t, "Hello world!")
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	agent := livepage.User{ID: "agent-research", Name: "Research agent", Kind: livepage.KindAgent}
	added, err := x.session().AddSuggestions(agent, "d-1", 0, []livepage.SuggestionInput{{From: 6, To: 11, Insert: "team"}, {From: 0, To: 5, Insert: "Hi"}, {From: 11, To: 12, Insert: "?"}})
	if err != nil {
		t.Fatal(err)
	}
	for range added {
		if frame := stream.next(); frame.event != livepage.EventSuggestionCreate {
			t.Fatalf("event %s", frame.event)
		}
	}
	epoch := fmt.Sprintf(`{"epoch":%q}`, admin.Epoch)

	keepPath := livePath + "/suggestions/" + added[0].ID + "/keep"
	status, _, data := x.send("admin", http.MethodPost, keepPath, "k1", epoch)
	if status != http.StatusOK {
		t.Fatalf("keep %d %s", status, data)
	}
	var kept livepage.SuggestionDecisionResponse
	decodeStrict(t, data, &kept)
	sameKeysAsFixture(t, data, "response-suggestion-decision.json")
	if kept.Rev != 1 || len(kept.Suggestions) != 1 || kept.Suggestions[0].Status != livepage.SuggestionKept || kept.Suggestions[0].DecidedBy == nil || kept.Suggestions[0].DecidedBy.ID != "admin" {
		t.Fatalf("kept %+v", kept)
	}
	if event := stepsOf(t, stream.next()); event.Steps[0].SuggestionID != added[0].ID || event.Steps[0].Author.ID != "admin" {
		t.Fatalf("keep step %+v", event)
	}
	if frame := stream.next(); frame.event != livepage.EventSuggestionResolve {
		t.Fatalf("event %s", frame.event)
	}
	// The same key and body answer the first answer; the same key on another request is refused.
	if status, _, again := x.send("admin", http.MethodPost, keepPath, "k1", epoch); status != http.StatusOK || !bytes.Equal(again, data) {
		t.Fatalf("retry %d %s, want %s", status, again, data)
	}
	status, _, data = x.send("admin", http.MethodPost, livePath+"/suggestions/"+added[0].ID+"/drop", "k1", epoch)
	wantLiveError(t, status, data, http.StatusConflict, livepage.CodeIdempotencyConflict)
	status, _, data = x.send("admin", http.MethodPost, livePath+"/suggestions/"+added[0].ID+"/drop", "k2", epoch)
	wantLiveError(t, status, data, http.StatusConflict, livepage.CodeSuggestionResolved)
	status, _, data = x.send("admin", http.MethodPost, livePath+"/suggestions/s-unknown/keep", "k3", epoch)
	wantLiveError(t, status, data, http.StatusNotFound, livepage.CodeNotFound)
	status, _, data = x.send("admin", http.MethodPost, keepPath, "", epoch)
	wantLiveError(t, status, data, http.StatusBadRequest, livepage.CodeInvalidRequest)

	batch := fmt.Sprintf(`{"epoch":%q,"ids":[%q,%q]}`, admin.Epoch, added[1].ID, added[2].ID)
	status, _, data = x.send("admin", http.MethodPost, livePath+"/suggestions/drop-all", "k4", batch)
	if status != http.StatusOK {
		t.Fatalf("drop-all %d %s", status, data)
	}
	var dropped livepage.SuggestionDecisionResponse
	decodeStrict(t, data, &dropped)
	if len(dropped.Suggestions) != 2 || dropped.Suggestions[0].Status != livepage.SuggestionDropped || dropped.Suggestions[1].Status != livepage.SuggestionDropped {
		t.Fatalf("dropped %+v", dropped)
	}
	status, _, data = x.send("admin", http.MethodPost, livePath+"/suggestions/keep-all", "k5", batch)
	if status != http.StatusOK {
		t.Fatalf("keep-all of decided suggestions %d %s", status, data)
	}
	if state := x.session().State(); state.Text != "Hello team!" {
		t.Fatalf("text %q", state.Text)
	}
}

func TestLivePageSaveCommitsOnceAndEmitsSaved(t *testing.T) {
	x := newLiveHarness(t, "abc")
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	step := x.mustStep("admin", admin, 0, "a1", `[3,[0,"d"]]`)
	stepsOf(t, stream.next())

	saved := x.save("admin", admin, "save-1")
	if !saved.Committed || saved.Rev != step.Rev || saved.Hash != textHash("abcd") {
		t.Fatalf("save %+v", saved)
	}
	if x.pages.saveCount() != 1 || x.pages.disk() != "abcd" {
		t.Fatalf("saves %v, disk %q", x.pages.saves, x.pages.disk())
	}
	if event := savedOf(t, stream.next()); !event.Committed || event.Rev != 1 || event.Hash != saved.Hash {
		t.Fatalf("saved event %+v", event)
	}
	// A retry is answered from memory; a new save with nothing changed commits nothing.
	if again := x.save("admin", admin, "save-1"); again != saved || x.pages.saveCount() != 1 {
		t.Fatalf("retry %+v, saves %d", again, x.pages.saveCount())
	}
	if unchanged := x.save("admin", admin, "save-2"); unchanged.Committed || x.pages.saveCount() != 1 {
		t.Fatalf("unchanged save %+v, saves %d", unchanged, x.pages.saveCount())
	}
	if event := savedOf(t, stream.next()); event.Committed {
		t.Fatalf("saved event %+v", event)
	}
	if state := x.session().State(); state.SavedRev != 1 {
		t.Fatalf("saved rev %d", state.SavedRev)
	}

	// The notes cannot be reached: the session keeps the text.
	x.mustStep("admin", admin, 1, "a2", `[4,[0,"e"]]`)
	x.pages.mu.Lock()
	x.pages.failNext = &notebookCallError{respond: func(w http.ResponseWriter) {
		writeError(w, http.StatusServiceUnavailable, "notebook_unavailable", notebookUnavailable)
	}}
	x.pages.mu.Unlock()
	status, _, data := x.send("admin", http.MethodPost, livePath+"/save", "save-3", fmt.Sprintf(`{"epoch":%q}`, admin.Epoch))
	if status != http.StatusServiceUnavailable || !strings.Contains(string(data), "notebook_unavailable") {
		t.Fatalf("save without a Worker %d %s", status, data)
	}
	if state := x.session().State(); state.Text != "abcde" || state.SavedRev != 1 {
		t.Fatalf("state %+v", state)
	}
	status, _, data = x.send("admin", http.MethodPost, livePath+"/save", "save-4", `{"epoch":"old"}`)
	wantLiveError(t, status, data, http.StatusConflict, livepage.CodeEpochChanged)
}

func TestCheckpointContributorsSurviveRetry(t *testing.T) {
	x := newLiveHarness(t, "abc")
	x.handler.config.People = []Person{{ID: "admin", Name: "Mira"}, {ID: "alice", Name: "Leo"}}
	admin, alice := x.open("admin"), x.open("alice")
	x.mustStep("admin", admin, 0, "a1", `[3,[0,"d"]]`)
	x.mustStep("alice", alice, 1, "b1", `[4,[0,"e"]]`)
	x.mustStep("admin", admin, 2, "a2", `[5,[0,"f"]]`)
	added, err := x.session().AddSuggestions(livepage.User{ID: "agent", Name: "Claude Code", Kind: livepage.KindAgent}, "d-1", 3, []livepage.SuggestionInput{{From: 0, To: 1, Insert: "A"}})
	if err != nil {
		t.Fatal(err)
	}
	status, _, body := x.send("admin", http.MethodPost, livePath+"/suggestions/"+added[0].ID+"/keep", "keep", fmt.Sprintf(`{"epoch":%q}`, admin.Epoch))
	if status != 200 {
		t.Fatalf("keep: %s", body)
	}
	x.pages.failNext = fmt.Errorf("offline")
	status, _, _ = x.send("admin", http.MethodPost, livePath+"/save", "fail", fmt.Sprintf(`{"epoch":%q}`, admin.Epoch))
	if status == 200 {
		t.Fatal("expected failure")
	}
	x.save("admin", admin, "retry")
	x.mustStep("alice", alice, 4, "b2", `[6,[0,"g"]]`)
	x.save("alice", alice, "next")
	want := []projectsfolder.Contribution{{Person: "admin", Name: "Mira"}, {Person: "alice", Name: "Leo"}, {Person: "admin", Name: "Mira", Agent: "agent", Label: "Claude Code"}}
	got := x.pages.credits
	if len(got) != 3 || got[0] != got[1] || !slices.Equal(projectsfolder.DecodeContributors(got[1]), want) || !slices.Equal(projectsfolder.DecodeContributors(got[2]), want[1:2]) {
		t.Fatalf("unexpected credits %v", got)
	}
}

func TestLivePageIdleCheckpoint(t *testing.T) {
	x := newLiveHarness(t, "abc")
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	x.mustStep("admin", admin, 0, "a1", `[3,[0,"d"]]`)
	x.clock.Advance(30 * time.Second)
	x.mustStep("admin", admin, 1, "a2", `[4,[0,"e"]]`)
	x.clock.Advance(30 * time.Second)
	if x.pages.saveCount() != 0 {
		t.Fatal("saved while typing continued")
	}
	x.clock.Advance(30 * time.Second)
	if x.pages.saveCount() != 1 || x.pages.disk() != "abcde" {
		t.Fatalf("saves %v, disk %q", x.pages.saves, x.pages.disk())
	}
	stepsOf(t, stream.next())
	stepsOf(t, stream.next())
	if event := savedOf(t, stream.next()); !event.Committed || event.Rev != 2 {
		t.Fatalf("saved %+v", event)
	}
}

func TestLivePageLastLeaveCheckpointsThenDrops(t *testing.T) {
	x := newLiveHarness(t, "abc")
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	x.mustStep("admin", admin, 0, "a1", `[3,[0,"d"]]`)
	stepsOf(t, stream.next())
	stream.cancel()
	x.waitForStreams(0)
	x.clock.Advance(liveSaveAfterLast)
	if x.pages.saveCount() != 1 || x.pages.disk() != "abcd" || len(x.session().Participants()) != 1 {
		t.Fatalf("saves %v, disk %q", x.pages.saves, x.pages.disk())
	}
	x.clock.Advance(liveLeaveAfter - liveSaveAfterLast)
	if x.pages.saveCount() != 1 || len(x.session().Participants()) != 0 {
		t.Fatalf("saves %v after the client left", x.pages.saves)
	}
	x.clock.Advance(liveDropAfter)
	if x.handler.live.lookup("plan", welcomeKey) != nil {
		t.Fatal("an idle saved session was kept")
	}
	// Opening again starts a new session from the saved page.
	if again := x.open("admin"); again.Epoch == admin.Epoch || again.Text != "abcd" || again.Rev != 0 {
		t.Fatalf("reopened %+v", again)
	}
}

// An open page stays in memory for a while after everyone leaves. A change made to its file in that time, such as a kept
// result, is there when the page is opened again.
func TestLivePageOpenedAgainShowsAChangeMadeAfterEveryoneLeft(t *testing.T) {
	x := newLiveHarness(t, "one\n")
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	x.mustStep("admin", admin, 0, "a1", `[4,[0,"two",""]]`)
	stream.cancel()
	x.waitForStreams(0)
	x.clock.Advance(liveSaveAfterLast)
	if x.pages.disk() != "one\ntwo\n" {
		t.Fatalf("disk %q", x.pages.disk())
	}
	x.pages.setDisk("one\ntwo\nfrom an agent\n")

	again := x.open("admin")
	if again.Text != "one\ntwo\nfrom an agent\n" || again.Rev != again.SavedRev {
		t.Fatalf("reopened %+v", again)
	}
	if x.pages.saveCount() != 1 {
		t.Fatalf("saves %v", x.pages.saves)
	}
}

func TestLivePageOpenedAgainCombinesUnsavedTypingWithTheChange(t *testing.T) {
	x := newLiveHarness(t, "one\ntwo\n")
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	x.mustStep("admin", admin, 0, "a1", `[0,[0,"my "],8]`)
	stream.cancel()
	x.waitForStreams(0)
	x.pages.setDisk("one\ntwo\nthree\n")

	want := "my one\ntwo\nthree\n"
	if again := x.open("admin"); again.Text != want || again.Rev == again.SavedRev {
		t.Fatalf("reopened %+v", again)
	}
	x.clock.Advance(liveSaveAfterLast)
	if x.pages.disk() != want {
		t.Fatalf("disk %q", x.pages.disk())
	}
}

func TestLivePageOpensAgainWhenItsFileCannotBeRead(t *testing.T) {
	x := newLiveHarness(t, "abc")
	admin := x.open("admin")
	x.mustStep("admin", admin, 0, "a1", `[3,[0,"d"]]`)
	x.handler.pages = failingPages{}
	if again := x.open("admin"); again.Text != "abcd" {
		t.Fatalf("reopened %+v", again)
	}
}

// failingPages is a page store that cannot be reached.
type failingPages struct{ notebookPages }

func (failingPages) Read(context.Context, string, string) (json.RawMessage, error) {
	return nil, &notebookCallError{}
}

// A kept or restored result changes the notebook's files. The notes people have open show the new text at once, combined
// with what they type.
func TestLivePageShowsAKeptResultAtOnce(t *testing.T) {
	for action, body := range map[string]string{"keep": "", "restore-before": "", "choose": `{"choice":"factory"}`} {
		t.Run(action, func(t *testing.T) {
			b := newKeepBench(t, newTestManager(t, managerConfig(4, 64, 8)))
			pages := &recordingPages{fakePages: &fakePages{pages: map[string]string{"plan/pages/welcome.md": "one\ntwo\n"}}}
			b.h.pages = pages
			job := b.result("alice", "Plan")
			if action == "restore-before" {
				b.must(keepAdmin, job, "keep", "", http.StatusOK)
			}
			live, opened, err := b.h.live.open(t.Context(), pages, "plan", "pages/welcome.md", livepage.User{ID: "admin", Kind: livepage.KindPerson}, true)
			if err != nil {
				t.Fatal(err)
			}
			b.h.liveStreamStarted(live, opened.You.ClientID)
			var changes livepage.ChangeSet
			if err := json.Unmarshal([]byte(`[0,[0,"my "],8]`), &changes); err != nil {
				t.Fatal(err)
			}
			if _, err := live.session.Step(livepage.StepsRequest{Epoch: opened.Epoch, ClientID: opened.You.ClientID, StepID: "a1", Changes: changes}); err != nil {
				t.Fatal(err)
			}
			pages.setDisk("one\ntwo\nthree\n")
			b.must(keepAdmin, job, action, body, http.StatusOK)
			if text := live.session.State().Text; text != "my one\ntwo\nthree\n" {
				t.Fatalf("open note shows %q", text)
			}
		})
	}
}

func TestLivePageIsNotSavedWhenAStreamReconnects(t *testing.T) {
	x := newLiveHarness(t, "abc")
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	x.mustStep("admin", admin, 0, "a1", `[3,[0,"d"]]`)
	stream.cancel()
	x.waitForStreams(0)
	x.streamFor("admin", admin)
	x.waitForStreams(1)
	x.clock.Advance(liveLeaveAfter)
	if x.pages.saveCount() != 0 || len(x.session().Participants()) != 1 {
		t.Fatalf("saves %v", x.pages.saves)
	}
}

// waitForStreams waits until count clients have an event stream on the page.
func (x *liveHarness) waitForStreams(count int) {
	x.t.Helper()
	live := x.handler.live.lookup("plan", welcomeKey)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		live.mu.Lock()
		open := len(live.streams)
		live.mu.Unlock()
		if open == count {
			return
		}
		if time.Now().After(deadline) {
			x.t.Fatalf("%d streams, want %d", open, count)
		}
	}
}

func TestLivePageNeverStreamedClientIsDropped(t *testing.T) {
	x := newLiveHarness(t, "abc")
	x.open("admin")
	x.clock.Advance(livepage.StreamOpenTimeout + liveDropAfter)
	if x.handler.live.lookup("plan", welcomeKey) != nil {
		t.Fatal("a page nobody streamed was kept")
	}
}

func TestLivePageSaveImportsAChangeOnDiskAndRetries(t *testing.T) {
	x := newLiveHarness(t, "one\ntwo\n")
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	x.mustStep("admin", admin, 0, "a1", `[0,[0,"# "],8]`) // "# one\ntwo\n"
	stepsOf(t, stream.next())
	x.pages.setDisk("one\ntwo\nthree\n")

	saved := x.save("admin", admin, "save-1")
	want := "# one\ntwo\nthree\n"
	if !saved.Committed || saved.Rev != 2 || x.pages.disk() != want || x.pages.saveCount() != 2 {
		t.Fatalf("save %+v, disk %q, saves %d", saved, x.pages.disk(), x.pages.saveCount())
	}
	if event := stepsOf(t, stream.next()); event.Steps[0].Author != livepage.DiskUser {
		t.Fatalf("import step %+v", event)
	}
	if event := savedOf(t, stream.next()); event.Rev != 2 || !event.Committed {
		t.Fatalf("saved %+v", event)
	}
	if state := x.session().State(); state.Text != want {
		t.Fatalf("text %q", state.Text)
	}
}

func TestLivePagePlainPutIsRefusedWhileStepsAreUnsaved(t *testing.T) {
	x := newLiveHarness(t, "abc")
	admin := x.open("admin")
	page := "/v1/folder/notebooks/plan/pages/welcome.md"
	put := func(content, base string) (int, []byte) {
		status, _, data := x.send("admin", http.MethodPut, page, "", fmt.Sprintf(`{"content":%q,"base_hash":%q}`, content, base))
		return status, data
	}
	x.mustStep("admin", admin, 0, "a1", `[3,[0,"d"]]`)
	status, data := put("old client", textHash("abc"))
	if status != http.StatusConflict {
		t.Fatalf("PUT %d %s", status, data)
	}
	fixture, _ := os.ReadFile("../../docs/roadmap/live-editing-fixtures/error-page-live.json")
	var got, want any
	_ = json.Unmarshal(data, &got)
	_ = json.Unmarshal(fixture, &want)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("page_live body %s, fixture %s", data, fixture)
	}
	if x.pages.disk() != "abc" {
		t.Fatalf("disk %q", x.pages.disk())
	}

	// Once saved, a PUT goes through and the session takes the new text from disk.
	x.save("admin", admin, "save-1")
	if status, data := put("new text", textHash("abcd")); status != http.StatusOK {
		t.Fatalf("PUT after save %d %s", status, data)
	}
	if state := x.session().State(); state.Text != "new text" || state.SavedRev != state.Rev {
		t.Fatalf("state %+v", state)
	}
}

func TestLivePageRestoreReachesOpenPagesAtOnce(t *testing.T) {
	x := newLiveHarness(t, "new")
	version := strings.Repeat("a", 40)
	x.pages.versions = map[string]string{version: "old"}
	restore := func(base string) int {
		status, _, _ := x.send("admin", http.MethodPost, "/v1/folder/notebooks/plan/pages/welcome.md/history/"+version+"/restore", "", fmt.Sprintf(`{"base_hash":%q}`, base))
		return status
	}
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	if status := restore(textHash("new")); status != http.StatusOK || x.pages.disk() != "old" {
		t.Fatalf("restore %d, disk %q", status, x.pages.disk())
	}
	if event := stepsOf(t, stream.next()); event.Steps[0].Author != livepage.DiskUser {
		t.Fatalf("restore step %+v", event)
	}
	if event := savedOf(t, stream.next()); event.Rev != 1 {
		t.Fatalf("saved %+v", event)
	}
	if state := x.session().State(); state.Text != "old" || state.Rev != state.SavedRev {
		t.Fatalf("session %+v", state)
	}

	// Text not yet saved is saved first, and the restore, made for the page without it, is refused.
	x.mustStep("admin", admin, 1, "a1", `[3,[0,"er"]]`)
	if status := restore(textHash("old")); status != http.StatusConflict || x.pages.disk() != "older" {
		t.Fatalf("restore over new text %d, disk %q", status, x.pages.disk())
	}
	if status := restore(textHash("older")); status != http.StatusOK || x.session().State().Text != "old" {
		t.Fatalf("second restore %d", status)
	}
}

func TestLivePageReadOnlyCallerMayStreamButNotWrite(t *testing.T) {
	x := newLiveHarness(t, "abc")
	x.handler.live.canEdit = func(principal string) bool { return principal != "alice" }
	admin := x.open("admin")
	alice := x.open("alice")
	if alice.You.CanEdit {
		t.Fatal("alice may edit")
	}
	stream := x.streamFor("alice", alice)
	x.mustStep("admin", admin, 0, "a1", `[3,[0,"d"]]`)
	if event := stepsOf(t, stream.next()); event.Steps[0].StepID != "a1" {
		t.Fatalf("alice saw %+v", event)
	}
	status, data := x.step("alice", alice, 1, "b1", `[4,[0,"e"]]`)
	wantLiveError(t, status, data, http.StatusForbidden, livepage.CodeReadOnly)
	body := fmt.Sprintf(`{"epoch":%q,"client_id":%q,"cursor":null}`, alice.Epoch, alice.You.ClientID)
	if status, _, data := x.send("alice", http.MethodPost, livePath+"/presence", "", body); status != http.StatusNoContent {
		t.Fatalf("presence %d %s", status, data)
	}
	epoch := fmt.Sprintf(`{"epoch":%q}`, alice.Epoch)
	status, _, data = x.send("alice", http.MethodPost, livePath+"/save", "s1", epoch)
	wantLiveError(t, status, data, http.StatusForbidden, livepage.CodeReadOnly)
	added, err := x.session().AddSuggestions(livepage.User{ID: "agent", Name: "Agent", Kind: livepage.KindAgent}, "", 1, []livepage.SuggestionInput{{From: 0, To: 1, Insert: "A"}})
	if err != nil {
		t.Fatal(err)
	}
	status, _, data = x.send("alice", http.MethodPost, livePath+"/suggestions/"+added[0].ID+"/keep", "k1", epoch)
	wantLiveError(t, status, data, http.StatusForbidden, livepage.CodeReadOnly)
	if x.pages.saveCount() != 0 {
		t.Fatal("a read-only caller saved")
	}
}

func TestLivePageStreamCapacity(t *testing.T) {
	x := newLiveHarness(t, "abc")
	admin := x.open("admin")
	query := fmt.Sprintf("client_id=%s&epoch=%s&from_seq=0", admin.You.ClientID, admin.Epoch)
	for i := 0; i < liveStreamsPerPerson; i++ {
		if stream := x.stream("admin", query, ""); stream.status != http.StatusOK {
			t.Fatalf("stream %d: %d %s", i, stream.status, stream.body)
		}
	}
	refused := x.stream("admin", query, "")
	body := wantLiveError(t, refused.status, refused.body, http.StatusServiceUnavailable, livepage.CodeStreamCapacity)
	fixture, _ := os.ReadFile("../../docs/roadmap/live-editing-fixtures/error-stream-capacity.json")
	var want livepage.ErrorResponse
	decodeStrict(t, fixture, &want)
	if body.Error != want.Error {
		t.Fatalf("refusal %+v, fixture %+v", body, want)
	}

}

func TestLivePageProcessStreamCapIsItsOwn(t *testing.T) {
	x := newLiveHarness(t, "abc")
	x.handler.live.slots.open = make(chan struct{}, 1)
	admin := x.open("admin")
	alice := x.open("alice")
	if stream := x.streamFor("admin", admin); stream.status != http.StatusOK {
		t.Fatalf("first stream %d %s", stream.status, stream.body)
	}
	refused := x.stream("alice", fmt.Sprintf("client_id=%s&epoch=%s&from_seq=0", alice.You.ClientID, alice.Epoch), "")
	wantLiveError(t, refused.status, refused.body, http.StatusServiceUnavailable, livepage.CodeStreamCapacity)
	// The job event stream pool is untouched.
	if len(x.handler.eventStreams) != 0 || cap(x.handler.eventStreams) != eventStreamConcurrency {
		t.Fatal("a live stream took a job event stream slot")
	}
}

func TestLivePageOfAMissingNote(t *testing.T) {
	x := newLiveHarness(t, "abc")
	status, _, data := x.send("admin", http.MethodGet, "/v1/folder/notebooks/plan/pages/missing.md/live", "", "")
	wantLiveError(t, status, data, http.StatusNotFound, livepage.CodeNotFound)
}

func TestLiveRoutesAreNotebookRoutes(t *testing.T) {
	for _, test := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodGet, livePath, true},
		{http.MethodPost, livePath, false},
		{http.MethodGet, livePath + "/events", true},
		{http.MethodPost, livePath + "/events", false},
		{http.MethodPost, livePath + "/steps", true},
		{http.MethodGet, livePath + "/steps", false},
		{http.MethodPost, livePath + "/presence", true},
		{http.MethodPost, livePath + "/save", true},
		{http.MethodPost, livePath + "/suggestions/keep-all", true},
		{http.MethodPost, livePath + "/suggestions/drop-all", true},
		{http.MethodPost, livePath + "/suggestions/s-1/keep", true},
		{http.MethodPost, livePath + "/suggestions/s-1/drop", true},
		{http.MethodPost, livePath + "/suggestions/s-1/other", false},
		{http.MethodPost, livePath + "/suggestions//keep", false},
		{http.MethodPost, livePath + "/comments", true},
		{http.MethodGet, livePath + "/comments", false},
		{http.MethodPost, livePath + "/comments/pc-1/replies", true},
		{http.MethodPost, livePath + "/comments/pc-1/resolve", true},
		{http.MethodPost, livePath + "/comments/pc-1/reopen", true},
		{http.MethodPost, livePath + "/comments//resolve", false},
		{http.MethodDelete, livePath + "/comments/pc-1", false},
		{http.MethodDelete, livePath + "/comments/pc-1/messages/cm-1", true},
		{http.MethodPost, livePath + "/comments/pc-1/messages/cm-1", false},
		{http.MethodDelete, livePath + "/comments/pc-1/messages/", false},
		{http.MethodPost, livePath + "/other", false},
	} {
		if got := NotebookRouteAllowed(test.path, test.method); got != test.want {
			t.Errorf("%s %s allowed = %t, want %t", test.method, test.path, got, test.want)
		}
	}
	query := map[string][]string{"client_id": {"c"}, "epoch": {"e"}, "from_seq": {"0"}}
	if !NotebookRouteQueryAllowed(livePath+"/events", http.MethodGet, query) {
		t.Error("the stream query was refused")
	}
	if NotebookRouteQueryAllowed(livePath, http.MethodGet, query) || NotebookRouteQueryAllowed(livePath+"/events", http.MethodGet, map[string][]string{"other": {"1"}}) {
		t.Error("a query was allowed where the route takes none")
	}
}

// A save that answers too late has still written the page. What was typed since must not be doubled.
func TestLivePageLateSaveIsNotAddedAgain(t *testing.T) {
	x := newLiveHarness(t, "abc")
	admin := x.open("admin")
	x.mustStep("admin", admin, 0, "a1", `[3,[0,"!"]]`)
	x.pages.failNext = errors.New("the answer came too late")
	if _, err := x.handler.checkpointLive(t.Context(), x.handler.live.lookup("plan", welcomeKey), true); err == nil {
		t.Fatal("the save did not fail")
	}
	x.pages.setDisk("abc!")
	x.mustStep("admin", admin, 1, "a2", `[4,[0,"?"]]`)
	x.save("admin", admin, "save-1")
	if x.pages.disk() != "abc!?" {
		t.Fatalf("disk %q", x.pages.disk())
	}
}

// A newer version that does not fit beside unsaved typing stays on disk until someone makes room.
func TestLivePageOpenedAgainNeverReplacesAVersionItCannotMerge(t *testing.T) {
	x := newLiveHarness(t, "")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	x.handler.live.store = sqliteLiveStore(t, filepath.Join(dir, "jobs.db"))
	full := strings.Repeat("x", livepage.MaxPageBytes-1)
	x.pages.setDisk(full)
	admin := x.open("admin")
	x.mustStep("admin", admin, 0, "a1", fmt.Sprintf(`[%d,[0,"!"]]`, len(full)))
	x.pages.setDisk("?" + full)
	store := x.handler.live.store
	x.handler.live = newLivePages(x.clock)
	x.handler.live.store = store

	if again := x.open("admin"); again.Text != full+"!" {
		t.Fatal("the typed text is gone")
	}
	if _, err := x.handler.checkpointLive(t.Context(), x.handler.live.lookup("plan", welcomeKey), true); err == nil {
		t.Fatal("saved over the newer version")
	}
	if x.pages.disk() != "?"+full {
		t.Fatal("the newer version is gone")
	}
}

// A refused save wrote nothing, so the same text on disk later is someone else's.
func TestLivePageRefusedSaveIsForgotten(t *testing.T) {
	for _, test := range []struct{ code, want string }{{"notebook_full", "Xabc!"}, {"failed", "Xabc"}} {
		x := newLiveHarness(t, "abc")
		admin := x.open("admin")
		x.mustStep("admin", admin, 0, "a1", `[3,[0,"!"]]`)
		x.pages.failNext = &notebookCallError{code: test.code}
		if _, err := x.handler.checkpointLive(t.Context(), x.handler.live.lookup("plan", welcomeKey), true); err == nil {
			t.Fatal("the save did not fail")
		}
		x.mustStep("admin", admin, 1, "a2", `[3,[1]]`)
		x.mustStep("admin", admin, 2, "a3", `[[0,"X"],3]`)
		x.pages.setDisk("abc!")
		x.save("admin", admin, "save-1")
		if x.pages.disk() != test.want {
			t.Fatalf("%s: disk %q, want %q", test.code, x.pages.disk(), test.want)
		}
	}
}
