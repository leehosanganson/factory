package livepage

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type manualClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []manualTimer
}

type manualTimer struct {
	at time.Time
	f  func()
}

func newManualClock() *manualClock {
	return &manualClock{now: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) AfterFunc(d time.Duration, f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timers = append(c.timers, manualTimer{at: c.now.Add(d), f: f})
}

// Advance moves the time on and runs the timers that are due.
func (c *manualClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []func()
	kept := c.timers[:0]
	for _, timer := range c.timers {
		if timer.at.After(c.now) {
			kept = append(kept, timer)
		} else {
			due = append(due, timer.f)
		}
	}
	c.timers = kept
	c.mu.Unlock()
	for _, f := range due {
		f()
	}
}

var (
	ana   = User{ID: "u-ana", Name: "Ana", Kind: KindPerson}
	ben   = User{ID: "u-ben", Name: "Ben", Kind: KindPerson}
	cy    = User{ID: "u-cy", Name: "Cy", Kind: KindPerson}
	agent = User{ID: "agent-research", Name: "Research agent", Kind: KindAgent}
)

func newTestSession(text string) (*Session, *manualClock) {
	clock := newManualClock()
	counter := 0
	var mu sync.Mutex
	session := NewSession(Options{Epoch: "e1", Text: text, Clock: clock, NewID: func() string {
		mu.Lock()
		defer mu.Unlock()
		counter++
		return fmt.Sprint(counter)
	}})
	return session, clock
}

// open opens the page for user and connects a stream once, so the client is not forgotten.
func open(t *testing.T, session *Session, user User, canEdit bool) Snapshot {
	t.Helper()
	snapshot, err := session.Open(user, canEdit)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := session.Subscribe(snapshot.You.ClientID, snapshot.Epoch, snapshot.Seq)
	if err != nil {
		t.Fatal(err)
	}
	sub.Close()
	return snapshot
}

func step(session *Session, clientID string, baseRev int, stepID, changes string) (StepsResponse, error) {
	var set ChangeSet
	if err := set.UnmarshalJSON([]byte(changes)); err != nil {
		return StepsResponse{}, err
	}
	return session.Step(StepsRequest{Epoch: "e1", BaseRev: baseRev, ClientID: clientID, StepID: stepID, Changes: set})
}

func mustStep(t *testing.T, session *Session, clientID string, baseRev int, stepID, changes string) StepsResponse {
	t.Helper()
	response, err := step(session, clientID, baseRev, stepID, changes)
	if err != nil {
		t.Fatalf("step %s: %v", stepID, err)
	}
	return response
}

func wantCode(t *testing.T, err error, code string) *Error {
	t.Helper()
	var sessionErr *Error
	if !errors.As(err, &sessionErr) || sessionErr.Code != code {
		t.Fatalf("error %v, want %s", err, code)
	}
	return sessionErr
}

// drain reads the events already queued on a subscription.
func drain(sub *Subscription) []Event {
	var events []Event
	closed := make(chan struct{})
	close(closed)
	for {
		sub.mu.Lock()
		empty := len(sub.queue) == 0
		sub.mu.Unlock()
		if empty {
			return events
		}
		event, ok := sub.Next(closed)
		if !ok {
			return events
		}
		events = append(events, event)
	}
}

func eventTypesOf(events []Event) []string {
	types := make([]string, 0, len(events))
	for _, event := range events {
		types = append(types, event.Type)
	}
	return types
}

func TestOpenReturnsSnapshotAndRegistersClient(t *testing.T) {
	session, _ := newTestSession("# Plan\n")
	first := open(t, session, ana, true)
	second := open(t, session, ana, true)
	reader := open(t, session, cy, false)

	if first.Epoch != "e1" || first.Rev != 0 || first.Seq != 0 || first.Text != "# Plan\n" || first.SavedRev != 0 {
		t.Fatalf("snapshot %+v", first)
	}
	if first.Hash != hashText("# Plan\n") || len(first.Hash) != 64 {
		t.Fatalf("hash %q", first.Hash)
	}
	if first.Delegations == nil || first.Suggestions == nil {
		t.Fatal("empty lists must be present, not null")
	}
	if first.Limits != (Limits{MaxStepBytes: 65536, MaxPageBytes: 262144, StepsPerSecond: 20, PresenceIntervalMS: 100, StreamLifetimeSeconds: 600}) {
		t.Fatalf("limits %+v", first.Limits)
	}
	if first.You.ClientID == second.You.ClientID {
		t.Fatal("two tabs got one client id")
	}
	if len(reader.Participants) != 3 || reader.You.CanEdit || !reader.Participants[0].CanEdit {
		t.Fatalf("participants %+v", reader.Participants)
	}
	if reader.Participants[0].Color != reader.Participants[1].Color || reader.Participants[0].Color == reader.Participants[2].Color {
		t.Fatalf("colours must be stable per user: %+v", reader.Participants)
	}
}

func TestOpenRefusesThe33rdParticipant(t *testing.T) {
	session, _ := newTestSession("")
	for range MaxParticipants {
		open(t, session, ana, true)
	}
	_, err := session.Open(ben, true)
	wantCode(t, err, CodeStreamCapacity)
}

func TestStepAppliesAndFansOut(t *testing.T) {
	session, _ := newTestSession("Hello")
	a := open(t, session, ana, true)
	b := open(t, session, ben, true)
	sub, err := session.Subscribe(b.You.ClientID, "e1", 0)
	if err != nil {
		t.Fatal(err)
	}
	drain(sub)

	response := mustStep(t, session, a.You.ClientID, 0, "s1", `[5,[0," team"]]`)
	if response != (StepsResponse{Rev: 1, Seq: 1}) {
		t.Fatalf("response %+v", response)
	}
	if state := session.State(); state.Text != "Hello team" || state.Rev != 1 || state.Seq != 1 {
		t.Fatalf("state %+v", state)
	}
	events := drain(sub)
	if len(events) != 1 || events[0].Type != EventSteps || events[0].ID() != "e1:1" {
		t.Fatalf("events %+v", events)
	}
	data := events[0].Data.(StepsEvent)
	if data.Seq != 1 || data.Steps[0].Rev != 1 || data.Steps[0].Author != ana || data.Steps[0].StepID != "s1" || data.Steps[0].At != "2026-12-19T10:00:00Z" {
		t.Fatalf("steps event %+v", data)
	}
}

func TestStepRefusals(t *testing.T) {
	big := strings.Repeat("x", MaxStepBytes+1)
	for name, test := range map[string]struct {
		epoch, client string
		baseRev       int
		stepID        string
		changes       string
		code          string
	}{
		"old epoch":             {epoch: "e0", baseRev: 0, stepID: "s", changes: `[3]`, code: CodeEpochChanged},
		"unknown client":        {client: "c-nobody", baseRev: 0, stepID: "s", changes: `[3]`, code: CodeNotFound},
		"read only":             {client: "reader", baseRev: 0, stepID: "s", changes: `[3]`, code: CodeReadOnly},
		"bad step id":           {baseRev: 0, stepID: "a b", changes: `[3]`, code: CodeInvalidRequest},
		"future revision":       {baseRev: 1, stepID: "s", changes: `[3]`, code: CodeInvalidChanges},
		"lengths do not match":  {baseRev: 0, stepID: "s", changes: `[4]`, code: CodeInvalidChanges},
		"splits a pair":         {baseRev: 0, stepID: "s", changes: `[1,[0,"x"],2]`, code: CodeInvalidChanges},
		"inserted text too big": {baseRev: 0, stepID: "s", changes: `[3,[0,"` + big + `"]]`, code: CodeStepTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			session, _ := newTestSession("🚀x")
			writer := open(t, session, ana, true)
			reader := open(t, session, cy, false)
			client := writer.You.ClientID
			switch test.client {
			case "reader":
				client = reader.You.ClientID
			case "":
			default:
				client = test.client
			}
			epoch := "e1"
			if test.epoch != "" {
				epoch = test.epoch
			}
			changes := mustChanges(t, test.changes)
			_, err := session.Step(StepsRequest{Epoch: epoch, BaseRev: test.baseRev, ClientID: client, StepID: test.stepID, Changes: changes})
			refusal := wantCode(t, err, test.code)
			if test.code == CodeEpochChanged && (refusal.Epoch != "e1" || refusal.Rev == nil || *refusal.Rev != 0) {
				t.Fatalf("epoch_changed must carry epoch and rev: %+v", refusal)
			}
			if session.State().Rev != 0 {
				t.Fatal("a refused step changed the page")
			}
		})
	}
}

func TestStepRefusesAPageOverTheLimit(t *testing.T) {
	session, _ := newTestSession(strings.Repeat("y", MaxPageBytes-10))
	a := open(t, session, ana, true)
	_, err := step(session, a.You.ClientID, 0, "s", fmt.Sprintf(`[%d,[0,"%s"]]`, MaxPageBytes-10, strings.Repeat("z", 11)))
	wantCode(t, err, CodePageTooLarge)
}

func TestStepsAreRateLimitedPerClient(t *testing.T) {
	session, clock := newTestSession("")
	a := open(t, session, ana, true)
	rev := 0
	for i := range StepBurst {
		mustStep(t, session, a.You.ClientID, rev, fmt.Sprint("s", i), fmt.Sprintf(`[%d,[0,"x"]]`, rev))
		rev++
	}
	_, err := step(session, a.You.ClientID, rev, "over", fmt.Sprintf(`[%d,[0,"x"]]`, rev))
	if refusal := wantCode(t, err, CodeRateLimited); refusal.RetryAfter <= 0 {
		t.Fatalf("retry after %v", refusal.RetryAfter)
	}
	clock.Advance(60 * time.Millisecond)
	mustStep(t, session, a.You.ClientID, rev, "after", fmt.Sprintf(`[%d,[0,"x"]]`, rev))
}

// Two clients type at once: the slower one gets stale_rev with the missed step, rebases its change
// over it as @codemirror/collab does, resends with a new step_id, and both end on one text.
func TestRacingClientsConverge(t *testing.T) {
	session, _ := newTestSession("Hello world")
	a := open(t, session, ana, true)
	b := open(t, session, ben, true)

	// Both insert at position 5 against revision 0.
	aChanges := mustChanges(t, `[5,[0,", Ana"],6]`)
	bChanges := mustChanges(t, `[5,[0,", Ben"],6]`)
	bLocal, _ := bChanges.Apply("Hello world")

	mustStep(t, session, a.You.ClientID, 0, "a1", `[5,[0,", Ana"],6]`)
	_, err := session.Step(StepsRequest{Epoch: "e1", BaseRev: 0, ClientID: b.You.ClientID, StepID: "b1", Changes: bChanges})
	stale := wantCode(t, err, CodeStaleRev)
	if stale.Epoch != "e1" || *stale.Rev != 1 || len(stale.Steps) != 1 || stale.Steps[0].StepID != "a1" {
		t.Fatalf("stale_rev %+v", stale)
	}

	rebased := bChanges
	for _, missed := range stale.Steps {
		if rebased, err = rebased.Map(missed.Changes, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := session.Step(StepsRequest{Epoch: "e1", BaseRev: 1, ClientID: b.You.ClientID, StepID: "b2", Changes: rebased}); err != nil {
		t.Fatal(err)
	}

	// Ben's editor applied his change first and then Ana's step mapped over it.
	remote, err := aChanges.Map(bChanges, true)
	if err != nil {
		t.Fatal(err)
	}
	bView, err := remote.Apply(bLocal)
	if err != nil {
		t.Fatal(err)
	}
	server := session.State().Text
	if server != "Hello, Ana, Ben world" || bView != server {
		t.Fatalf("server %q, Ben sees %q", server, bView)
	}
}

func TestStepIsIdempotentByStepID(t *testing.T) {
	session, clock := newTestSession("abc")
	a := open(t, session, ana, true)
	b := open(t, session, ben, true)

	first := mustStep(t, session, a.You.ClientID, 0, "s1", `[3,[0,"d"]]`)
	mustStep(t, session, b.You.ClientID, 1, "s2", `[[0,"_"],4]`)

	again, err := step(session, a.You.ClientID, 0, "s1", `[3,[0,"d"]]`)
	if err != nil || again != first {
		t.Fatalf("retry got %+v, %v; want the first answer %+v", again, err, first)
	}
	if state := session.State(); state.Rev != 2 || state.Text != "_abcd" {
		t.Fatalf("a retry changed the page: %+v", state)
	}
	_, err = step(session, a.You.ClientID, 0, "s1", `[3,[0,"e"]]`)
	wantCode(t, err, CodeIdempotencyConflict)

	// Ben may use the same id: keys are per person.
	mustStep(t, session, b.You.ClientID, 2, "s1", `[5,[0,"!"]]`)

	// After 15 minutes the key is forgotten; the old base is now stale and the missed steps show
	// the client's own step, which confirms it.
	clock.Advance(IdempotencyTTL + time.Second)
	_, err = step(session, a.You.ClientID, 0, "s1", `[3,[0,"d"]]`)
	stale := wantCode(t, err, CodeStaleRev)
	if stale.Steps[0].StepID != "s1" || stale.Steps[0].ClientID != a.You.ClientID {
		t.Fatalf("missed steps %+v", stale.Steps)
	}
}

func TestTrimmedLogNeedsResync(t *testing.T) {
	session, clock := newTestSession("")
	a := open(t, session, ana, true)
	rev := 0
	for i := range MaxLogSteps + 1 {
		mustStep(t, session, a.You.ClientID, rev, fmt.Sprint("s", i), fmt.Sprintf(`[%d,[0,"x"]]`, rev))
		rev++
		if i%StepBurst == 0 {
			clock.Advance(2 * time.Second)
		}
	}
	_, err := step(session, a.You.ClientID, 0, "late", `[[0,"y"]]`)
	if refusal := wantCode(t, err, CodeResyncRequired); refusal.Epoch != "e1" || *refusal.Rev != rev {
		t.Fatalf("resync_required %+v", refusal)
	}
	_, err = step(session, a.You.ClientID, 1, "late", `[1,[0,"y"]]`)
	if stale := wantCode(t, err, CodeStaleRev); len(stale.Steps) != MaxLogSteps {
		t.Fatalf("stale_rev carries %d steps", len(stale.Steps))
	}

	sub, err := session.Subscribe(a.You.ClientID, "e1", 0)
	if err != nil {
		t.Fatal(err)
	}
	events := drain(sub)
	if len(events) != 1 || events[0].Type != EventResync || events[0].Data.(ResyncEvent).Reason != ResyncLogTrimmed || events[0].ID() != "" {
		t.Fatalf("events %+v", events)
	}
	if _, ok := sub.Next(nil); ok {
		t.Fatal("a resync must end the stream")
	}
}

func TestLogIsTrimmedByBytes(t *testing.T) {
	session, clock := newTestSession("")
	a := open(t, session, ana, true)
	chunk := strings.Repeat("w", 60<<10)
	rev := 0
	for i := 0; i < 40; i++ {
		mustStep(t, session, a.You.ClientID, rev, fmt.Sprint("in", i), `[[0,"`+chunk+`"]]`)
		mustStep(t, session, a.You.ClientID, rev+1, fmt.Sprint("out", i), fmt.Sprintf(`[[%d]]`, len(chunk)))
		rev += 2
		clock.Advance(time.Second)
	}
	session.mu.Lock()
	kept, size := len(session.log), session.logBytes
	session.mu.Unlock()
	if kept >= 80 || size > MaxLogBytes {
		t.Fatalf("log keeps %d steps, %d bytes", kept, size)
	}
	_, err := step(session, a.You.ClientID, 0, "late", `[]`)
	wantCode(t, err, CodeResyncRequired)
}

func TestSubscribeReplaysThenJoinsThenLive(t *testing.T) {
	session, _ := newTestSession("ab")
	a := open(t, session, ana, true)
	b := open(t, session, ben, true)
	mustStep(t, session, a.You.ClientID, 0, "s1", `[2,[0,"c"]]`)
	mustStep(t, session, a.You.ClientID, 1, "s2", `[3,[0,"d"]]`)

	sub, err := session.Subscribe(b.You.ClientID, "e1", 1)
	if err != nil {
		t.Fatal(err)
	}
	events := drain(sub)
	if got := strings.Join(eventTypesOf(events), ","); got != "steps,participant.join,participant.join" {
		t.Fatalf("events %s", got)
	}
	if events[0].Seq != 2 || events[0].ID() != "e1:2" || events[1].ID() != "" {
		t.Fatalf("ids %q %q", events[0].ID(), events[1].ID())
	}

	c := open(t, session, cy, false)
	session.Leave(c.You.ClientID)
	mustStep(t, session, a.You.ClientID, 2, "s3", `[4,[0,"e"]]`)
	if got := strings.Join(eventTypesOf(drain(sub)), ","); got != "participant.join,participant.leave,steps" {
		t.Fatalf("live events %s", got)
	}

	other, err := session.Subscribe(b.You.ClientID, "old-epoch", 0)
	if err != nil {
		t.Fatal(err)
	}
	if events := drain(other); len(events) != 1 || events[0].Data.(ResyncEvent) != (ResyncEvent{Reason: ResyncEpochChanged, Epoch: "e1"}) {
		t.Fatalf("events %+v", events)
	}
	if _, err := session.Subscribe("c-nobody", "e1", 0); ErrorCode(err) != CodeNotFound {
		t.Fatalf("error %v", err)
	}
}

func TestSubscriptionWaitsForLiveEvents(t *testing.T) {
	session, _ := newTestSession("")
	a := open(t, session, ana, true)
	sub, err := session.Subscribe(a.You.ClientID, "e1", 0)
	if err != nil {
		t.Fatal(err)
	}
	drain(sub)
	got := make(chan Event)
	go func() {
		event, _ := sub.Next(nil)
		got <- event
	}()
	mustStep(t, session, a.You.ClientID, 0, "s1", `[[0,"x"]]`)
	if event := <-got; event.Type != EventSteps {
		t.Fatalf("event %+v", event)
	}
	sub.Close()
	if _, ok := sub.Next(nil); ok {
		t.Fatal("a closed subscription returned an event")
	}
}

func TestSlowSubscriberIsToldToResync(t *testing.T) {
	session, clock := newTestSession("")
	a := open(t, session, ana, true)
	b := open(t, session, ben, true)
	sub, err := session.Subscribe(b.You.ClientID, "e1", 0)
	if err != nil {
		t.Fatal(err)
	}
	for range maxPendingEvents + 1 {
		if err := session.Presence(PresenceRequest{Epoch: "e1", ClientID: a.You.ClientID, Cursor: &Cursor{Anchor: 0, Head: 0, Rev: 0}}); err != nil {
			t.Fatal(err)
		}
		clock.Advance(presenceFanoutInterval)
	}
	events := drain(sub)
	if len(events) != 1 || events[0].Data.(ResyncEvent).Reason != ResyncTooSlow {
		t.Fatalf("got %d events, first %+v", len(events), events[0])
	}
}

func TestPresenceIsThrottledAndNotEchoed(t *testing.T) {
	session, clock := newTestSession("hello")
	a := open(t, session, ana, true)
	b := open(t, session, ben, true)
	subA, _ := session.Subscribe(a.You.ClientID, "e1", 0)
	subB, _ := session.Subscribe(b.You.ClientID, "e1", 0)
	drain(subA)
	drain(subB)

	for head := 1; head <= 3; head++ {
		if err := session.Presence(PresenceRequest{Epoch: "e1", ClientID: a.You.ClientID, Cursor: &Cursor{Anchor: 0, Head: head, Rev: 0}}); err != nil {
			t.Fatal(err)
		}
		clock.Advance(10 * time.Millisecond)
	}
	events := drain(subB)
	if len(events) != 1 || events[0].Data.(PresenceEvent).Cursor.Head != 1 || events[0].ID() != "" {
		t.Fatalf("first window %+v", events)
	}
	clock.Advance(presenceFanoutInterval)
	events = drain(subB)
	if len(events) != 1 || events[0].Data.(PresenceEvent).Cursor.Head != 3 {
		t.Fatalf("after the window %+v", events)
	}
	if echoed := drain(subA); len(echoed) != 0 {
		t.Fatalf("presence echoed to the sender: %+v", echoed)
	}
	if err := session.Presence(PresenceRequest{Epoch: "e1", ClientID: b.You.ClientID, Cursor: nil}); err != nil {
		t.Fatal(err)
	}
	if events := drain(subA); len(events) != 1 || events[0].Data.(PresenceEvent).Cursor != nil {
		t.Fatalf("null cursor %+v", events)
	}
	wantCode(t, session.Presence(PresenceRequest{Epoch: "e0", ClientID: a.You.ClientID}), CodeEpochChanged)
	wantCode(t, session.Presence(PresenceRequest{Epoch: "e1", ClientID: "c-nobody"}), CodeNotFound)
	if participants := session.Participants(); participants[0].Cursor.Head != 3 {
		t.Fatalf("participant cursor %+v", participants[0].Cursor)
	}
}

func TestClientWithoutStreamIsForgotten(t *testing.T) {
	session, clock := newTestSession("")
	a := open(t, session, ana, true)
	if _, err := session.Open(ben, true); err != nil {
		t.Fatal(err)
	}
	clock.Advance(StreamOpenTimeout)
	participants := session.Participants()
	if len(participants) != 1 || participants[0].ClientID != a.You.ClientID {
		t.Fatalf("participants %+v", participants)
	}
}

func addSuggestion(t *testing.T, session *Session, rev, from, to int, insert string) Suggestion {
	t.Helper()
	added, err := session.AddSuggestions(agent, "d-1", rev, []SuggestionInput{{From: from, To: to, Insert: insert}})
	if err != nil {
		t.Fatal(err)
	}
	return added[0]
}

func suggestionByID(session *Session, id string) Suggestion {
	session.mu.Lock()
	defer session.mu.Unlock()
	for _, suggestion := range session.suggestions {
		if suggestion.ID == id {
			return *suggestion
		}
	}
	return Suggestion{}
}

func TestSuggestionsMapThroughSteps(t *testing.T) {
	// "world" is 6..11 in "Hello world!".
	for name, test := range map[string]struct {
		changes          string
		from, to         int
		status           string
		updateEventCount int
	}{
		"typing before":         {`[0,[0,"Oh "],12]`, 9, 14, SuggestionOpen, 0},
		"typing at the start":   {`[6,[0,"big "],6]`, 10, 15, SuggestionOpen, 0},
		"typing at the end":     {`[11,[0,"s"],1]`, 6, 11, SuggestionOpen, 0},
		"typing after":          {`[12,[0,"?"]]`, 6, 11, SuggestionOpen, 0},
		"typing inside":         {`[8,[0,"r"],4]`, 6, 12, SuggestionOutdated, 1},
		"deleting across start": {`[4,[3],5]`, 4, 8, SuggestionOutdated, 1},
		"deleting all of it":    {`[6,[5],1]`, 6, 6, SuggestionOutdated, 1},
		"deleting before":       {`[[6],6]`, 0, 5, SuggestionOpen, 0},
	} {
		t.Run(name, func(t *testing.T) {
			session, _ := newTestSession("Hello world!")
			a := open(t, session, ana, true)
			sub, _ := session.Subscribe(a.You.ClientID, "e1", 0)
			suggestion := addSuggestion(t, session, 0, 6, 11, "team")
			if suggestion.Deleted != "world" || suggestion.Status != SuggestionOpen || suggestion.CreatedRev != 0 || suggestion.Author != agent || suggestion.DelegationID != "d-1" {
				t.Fatalf("suggestion %+v", suggestion)
			}
			mustStep(t, session, a.You.ClientID, 0, "s1", test.changes)
			got := suggestionByID(session, suggestion.ID)
			if got.From != test.from || got.To != test.to || got.Status != test.status {
				t.Fatalf("suggestion %d..%d %s, want %d..%d %s", got.From, got.To, got.Status, test.from, test.to, test.status)
			}
			updates := 0
			for _, event := range drain(sub) {
				if event.Type == EventSuggestionUpdate {
					updates++
					if data := event.Data.(SuggestionEvent); data.Rev != 1 || data.Suggestion.Status != SuggestionOutdated || event.ID() == "" {
						t.Fatalf("update %+v", data)
					}
				}
			}
			if updates != test.updateEventCount {
				t.Fatalf("%d update events", updates)
			}
		})
	}
}

func TestEmptySuggestionStaysBeforeTextTypedAtIt(t *testing.T) {
	session, _ := newTestSession("ab")
	a := open(t, session, ana, true)
	suggestion := addSuggestion(t, session, 0, 1, 1, "X")
	mustStep(t, session, a.You.ClientID, 0, "s1", `[1,[0,"typed"],1]`)
	if got := suggestionByID(session, suggestion.ID); got.From != 6 || got.To != 6 || got.Status != SuggestionOpen {
		t.Fatalf("suggestion %+v", got)
	}
	mustStep(t, session, a.You.ClientID, 1, "s2", `[5,[2],0]`)
	if got := suggestionByID(session, suggestion.ID); got.Status != SuggestionOutdated {
		t.Fatalf("a deletion across an insertion point must outdate it: %+v", got)
	}
}

func TestAddSuggestionsAtAnOlderRevision(t *testing.T) {
	session, _ := newTestSession("one two three")
	a := open(t, session, ana, true)
	mustStep(t, session, a.You.ClientID, 0, "s1", `[[0,"zero "],13]`)
	mustStep(t, session, a.You.ClientID, 1, "s2", `[15,[0,"!"],3]`) // inside "three"

	added, err := session.AddSuggestions(agent, "d-1", 0, []SuggestionInput{{From: 4, To: 7, Insert: "2"}, {From: 8, To: 13, Insert: "3"}})
	if err != nil {
		t.Fatal(err)
	}
	if added[0].From != 9 || added[0].To != 12 || added[0].Deleted != "two" || added[0].Status != SuggestionOpen || added[0].CreatedRev != 2 {
		t.Fatalf("first %+v", added[0])
	}
	if added[1].Status != SuggestionOutdated {
		t.Fatalf("second %+v", added[1])
	}
	if _, err := session.AddSuggestions(agent, "d-1", 0, []SuggestionInput{{From: 4, To: 99}}); ErrorCode(err) != CodeInvalidChanges {
		t.Fatalf("error %v", err)
	}
	if _, err := session.AddSuggestions(agent, "d-1", 3, nil); ErrorCode(err) != CodeInvalidChanges {
		t.Fatalf("error %v", err)
	}
}

func TestOpenSuggestionsAreCapped(t *testing.T) {
	session, _ := newTestSession("text")
	inputs := make([]SuggestionInput, MaxOpenSuggestions)
	if _, err := session.AddSuggestions(agent, "d-1", 0, inputs); err != nil {
		t.Fatal(err)
	}
	if _, err := session.AddSuggestions(agent, "d-2", 0, inputs[:1]); !errors.Is(err, ErrTooManySuggestions) {
		t.Fatalf("error %v", err)
	}
	if snapshot := open(t, session, ana, true); len(snapshot.Suggestions) != MaxOpenSuggestions {
		t.Fatalf("%d suggestions in the snapshot", len(snapshot.Suggestions))
	}
}

func TestKeepAndDrop(t *testing.T) {
	session, _ := newTestSession("Hello world!")
	a := open(t, session, ana, true)
	reader := open(t, session, cy, false)
	sub, _ := session.Subscribe(a.You.ClientID, "e1", 0)
	keep := addSuggestion(t, session, 0, 6, 11, "team")
	drop := addSuggestion(t, session, 0, 0, 5, "Hi")
	drain(sub)

	_, err := session.Keep("e1", reader.You.ClientID, keep.ID)
	wantCode(t, err, CodeReadOnly)
	_, err = session.Keep("e1", a.You.ClientID, "s-missing")
	wantCode(t, err, CodeNotFound)

	response, err := session.Keep("e1", a.You.ClientID, keep.ID)
	if err != nil {
		t.Fatal(err)
	}
	kept := response.Suggestions[0]
	if kept.Status != SuggestionKept || kept.DecidedBy == nil || *kept.DecidedBy != ana || kept.DecidedAt == "" || response.Rev != 1 {
		t.Fatalf("response %+v", response)
	}
	if text := session.State().Text; text != "Hello team!" {
		t.Fatalf("text %q", text)
	}
	events := drain(sub)
	if got := strings.Join(eventTypesOf(events), ","); got != "steps,suggestion.resolve" {
		t.Fatalf("events %s", got)
	}
	keptStep := events[0].Data.(StepsEvent).Steps[0]
	if keptStep.Author != ana || keptStep.SuggestionID != keep.ID || keptStep.ClientID != a.You.ClientID {
		t.Fatalf("step %+v", keptStep)
	}
	if response.Seq != events[1].Seq {
		t.Fatalf("seq %d, want %d", response.Seq, events[1].Seq)
	}

	again, err := session.Keep("e1", a.You.ClientID, keep.ID)
	if err != nil || again.Rev != 1 || again.Suggestions[0].Status != SuggestionKept {
		t.Fatalf("keeping twice %+v %v", again, err)
	}
	_, err = session.Drop("e1", a.You.ClientID, keep.ID)
	wantCode(t, err, CodeSuggestionResolved)

	if _, err := session.Drop("e1", a.You.ClientID, drop.ID); err != nil {
		t.Fatal(err)
	}
	_, err = session.Keep("e1", a.You.ClientID, drop.ID)
	wantCode(t, err, CodeSuggestionResolved)
	if text := session.State().Text; text != "Hello team!" {
		t.Fatalf("a drop changed the text: %q", text)
	}
	if snapshot := open(t, session, ben, true); len(snapshot.Suggestions) != 0 {
		t.Fatalf("decided suggestions in the snapshot: %+v", snapshot.Suggestions)
	}
}

func TestOutdatedSuggestionCanOnlyBeDropped(t *testing.T) {
	session, _ := newTestSession("Hello world!")
	a := open(t, session, ana, true)
	suggestion := addSuggestion(t, session, 0, 6, 11, "team")
	mustStep(t, session, a.You.ClientID, 0, "s1", `[8,[1],3]`)
	_, err := session.Keep("e1", a.You.ClientID, suggestion.ID)
	wantCode(t, err, CodeSuggestionOutdated)
	response, err := session.Drop("e1", a.You.ClientID, suggestion.ID)
	if err != nil || response.Suggestions[0].Status != SuggestionDropped {
		t.Fatalf("drop %+v %v", response, err)
	}
}

func TestKeepAllDecidesOnlyTheListedSuggestions(t *testing.T) {
	session, _ := newTestSession("one two three four")
	a := open(t, session, ana, true)
	first := addSuggestion(t, session, 0, 0, 3, "1")
	second := addSuggestion(t, session, 0, 8, 13, "3")
	outdated := addSuggestion(t, session, 0, 4, 7, "2")
	mustStep(t, session, a.You.ClientID, 0, "s1", `[5,[1,"W"],12]`) // inside "two"
	later := addSuggestion(t, session, 1, 14, 18, "4")              // arrived after the click

	response, err := session.KeepAll("e1", a.You.ClientID, []string{first.ID, second.ID, outdated.ID, first.ID})
	if err != nil {
		t.Fatal(err)
	}
	statuses := []string{}
	for _, suggestion := range response.Suggestions {
		statuses = append(statuses, suggestion.Status)
	}
	if strings.Join(statuses, ",") != "kept,kept,outdated" {
		t.Fatalf("statuses %v", statuses)
	}
	if text := session.State().Text; text != "1 tWo 3 four" {
		t.Fatalf("text %q", text)
	}
	if got := suggestionByID(session, later.ID); got.Status != SuggestionOpen || got.Deleted != "four" {
		t.Fatalf("later suggestion %+v", got)
	}

	response, err = session.DropAll("e1", a.You.ClientID, []string{later.ID, first.ID, outdated.ID})
	if err != nil {
		t.Fatal(err)
	}
	if response.Suggestions[0].Status != SuggestionDropped || response.Suggestions[1].Status != SuggestionKept || response.Suggestions[2].Status != SuggestionOutdated {
		t.Fatalf("drop-all %+v", response.Suggestions)
	}

	_, err = session.KeepAll("e1", a.You.ClientID, make([]string, MaxBatchIDs+1))
	wantCode(t, err, CodeInvalidRequest)
	_, err = session.DropAll("e1", a.You.ClientID, []string{"s-missing"})
	wantCode(t, err, CodeNotFound)
}

// Positions are UTF-16 code units: an emoji outside the Basic Multilingual Plane is two.
func TestEmojiPositionsAreUTF16(t *testing.T) {
	session, _ := newTestSession("Café ☕ 🚀 go")
	a := open(t, session, ana, true)
	// 🚀 is 7..9.
	suggestion := addSuggestion(t, session, 0, 7, 9, "🛸")
	if suggestion.Deleted != "🚀" {
		t.Fatalf("deleted %q", suggestion.Deleted)
	}
	_, err := session.AddSuggestions(agent, "d-1", 0, []SuggestionInput{{From: 8, To: 9}})
	wantCode(t, err, CodeInvalidChanges)

	mustStep(t, session, a.You.ClientID, 0, "s1", `[[0,"🎉"],12]`)
	if got := suggestionByID(session, suggestion.ID); got.From != 9 || got.To != 11 {
		t.Fatalf("mapped to %d..%d", got.From, got.To)
	}
	if _, err := session.Keep("e1", a.You.ClientID, suggestion.ID); err != nil {
		t.Fatal(err)
	}
	if text := session.State().Text; text != "🎉Café ☕ 🛸 go" {
		t.Fatalf("text %q", text)
	}
}

func TestImportDiskAppliesTheChangeAsADiskStep(t *testing.T) {
	session, _ := newTestSession("one\ntwo\n")
	a := open(t, session, ana, true)
	sub, _ := session.Subscribe(a.You.ClientID, "e1", 0)
	drain(sub)

	if _, ok, err := session.ImportDisk("one\ntwo\n"); ok || err != nil {
		t.Fatalf("an unchanged file made a step: %v %v", ok, err)
	}
	imported, ok, err := session.ImportDisk("one\ntwo\nthree\n")
	if err != nil || !ok {
		t.Fatalf("import %v %v", ok, err)
	}
	if imported.Author != DiskUser || imported.Rev != 1 || session.State().Text != "one\ntwo\nthree\n" {
		t.Fatalf("step %+v", imported)
	}
	if events := drain(sub); len(events) != 1 || events[0].Data.(StepsEvent).Steps[0].Author.Kind != KindDisk {
		t.Fatalf("events %+v", events)
	}
}

func TestImportDiskMapsOverUnsavedSteps(t *testing.T) {
	session, _ := newTestSession("alpha\nbeta\n")
	a := open(t, session, ana, true)
	// Typed in the session but not yet on disk.
	mustStep(t, session, a.You.ClientID, 0, "s1", `[[0,"# "],11]`)
	// Someone appends a line to the file meanwhile.
	if _, _, err := session.ImportDisk("alpha\nbeta\ngamma\n"); err != nil {
		t.Fatal(err)
	}
	mustStep(t, session, a.You.ClientID, 2, "s2", `[8,[4,"BETA"],7]`)
	// And edits the first line on disk, which still has neither session change.
	if _, _, err := session.ImportDisk("ALPHA\nbeta\ngamma\n"); err != nil {
		t.Fatal(err)
	}
	if text := session.State().Text; text != "# ALPHA\nBETA\ngamma\n" {
		t.Fatalf("text %q", text)
	}

	// After a save, the file holds the session text; a later change maps from there.
	state := session.State()
	if _, err := session.MarkSaved(state.Rev, state.Text, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := session.ImportDisk(state.Text + "delta\n"); err != nil {
		t.Fatal(err)
	}
	if text := session.State().Text; text != "# ALPHA\nBETA\ngamma\ndelta\n" {
		t.Fatalf("text %q", text)
	}
}

func TestImportDiskKeepsTypingBeyondTheStepLimit(t *testing.T) {
	session, clock := newTestSession("old")
	a := open(t, session, ana, true)
	for rev := range MaxLogSteps + 1 {
		mustStep(t, session, a.You.ClientID, rev, fmt.Sprint("s", rev), fmt.Sprintf(`[%d,[0,"x"],3]`, rev))
		clock.Advance(100 * time.Millisecond)
	}
	if _, _, err := session.ImportDisk("old, and saved elsewhere"); err != nil {
		t.Fatal(err)
	}
	if text := session.State().Text; text != strings.Repeat("x", MaxLogSteps+1)+"old, and saved elsewhere" {
		t.Fatalf("%d bytes, ends with %q", len(text), text[max(0, len(text)-40):])
	}
}

func TestContributorsAreThePeopleSinceTheLastCommit(t *testing.T) {
	session, _ := newTestSession("")
	a := open(t, session, ana, true)
	b := open(t, session, ben, true)
	names := func(rev int) string {
		var out []string
		for _, mark := range session.Contributors(rev) {
			name := mark.User.ID
			if mark.Agent.ID != "" {
				name = mark.Agent.ID + "/" + name
			}
			out = append(out, name)
		}
		return strings.Join(out, " ")
	}

	if got := names(0); got != "" {
		t.Fatalf("an unchanged page has contributors: %s", got)
	}
	if _, _, err := session.ImportDisk("disk\n"); err != nil {
		t.Fatal(err)
	}
	if got := names(1); got != "" {
		t.Fatalf("disk steps alone must not make a commit: %s", got)
	}

	mustStep(t, session, a.You.ClientID, 1, "a1", `[5,[0,"a"]]`) // rev 2
	mustStep(t, session, a.You.ClientID, 2, "a2", `[6,[0,"a"]]`) // rev 3
	mustStep(t, session, b.You.ClientID, 3, "b1", `[7,[0,"b"]]`) // rev 4
	if _, _, err := session.ImportDisk("DISK\n"); err != nil {   // rev 5
		t.Fatal(err)
	}
	suggestion := addSuggestion(t, session, 5, 0, 4, "Disk")
	if _, err := session.Keep("e1", a.You.ClientID, suggestion.ID); err != nil { // rev 6, by Ana
		t.Fatal(err)
	}
	for rev, want := range map[int]string{2: ana.ID, 3: ana.ID, 4: ana.ID + " " + ben.ID, 5: ana.ID + " " + ben.ID, 6: ana.ID + " " + ben.ID + " " + suggestion.Author.ID + "/" + ana.ID} {
		if got := names(rev); got != want {
			t.Errorf("contributors at %d: %q, want %q", rev, got, want)
		}
	}

	// A commit in the middle of Ana's run credits only the rest of it to the next one.
	if _, err := session.MarkSaved(2, "irrelevant", true, "aaa111"); err != nil {
		t.Fatal(err)
	}
	if got := names(2) + "," + names(3); got != ","+ana.ID {
		t.Fatalf("after a commit at 2: %q", got)
	}

	// A commit at rev 3 leaves Ben and Ana's keep.
	if saved, err := session.MarkSaved(3, "irrelevant", true, "abc123"); err != nil || !saved.Committed || saved.Commit != "abc123" || saved.Rev != 3 {
		t.Fatalf("saved %+v %v", saved, err)
	}
	if got := names(3); got != "" {
		t.Fatalf("a committed revision still has contributors: %s", got)
	}
	if got := names(5); got != ben.ID {
		t.Fatalf("contributors at 5: %q", got)
	}
	if _, err := session.MarkSaved(6, session.State().Text, true, "def456"); err != nil {
		t.Fatal(err)
	}
	if got := names(6); got != "" {
		t.Fatalf("everything is committed: %s", got)
	}
	if state := session.State(); state.SavedRev != 6 {
		t.Fatalf("saved rev %d", state.SavedRev)
	}
	if _, err := session.MarkSaved(2, "", false, ""); ErrorCode(err) != CodeInvalidRequest {
		t.Fatalf("saving an older revision: %v", err)
	}
}

func TestSavedEventIsDurable(t *testing.T) {
	session, _ := newTestSession("x")
	a := open(t, session, ana, true)
	sub, _ := session.Subscribe(a.You.ClientID, "e1", 0)
	drain(sub)
	saved, err := session.MarkSaved(0, "x", false, "ignored")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Commit != "" || saved.Hash != hashText("x") || saved.Seq != 1 {
		t.Fatalf("saved %+v", saved)
	}
	if events := drain(sub); len(events) != 1 || events[0].Type != EventSaved || events[0].ID() != "e1:1" {
		t.Fatalf("events %+v", events)
	}
}

func TestErrorResponseMatchesTheContract(t *testing.T) {
	session, _ := newTestSession("ab")
	a := open(t, session, ana, true)
	mustStep(t, session, a.You.ClientID, 0, "s1", `[2,[0,"c"]]`)
	_, err := step(session, a.You.ClientID, 0, "s2", `[2,[0,"d"]]`)
	body := wantCode(t, err, CodeStaleRev).Response()
	if body.Error.Code != "stale_rev" || body.Epoch != "e1" || *body.Rev != 1 || len(body.Steps) != 1 {
		t.Fatalf("body %+v", body)
	}
	for _, code := range []string{CodeInvalidRequest, CodeInvalidChanges, CodeReadOnly, CodeNotFound, CodeStaleRev, CodeEpochChanged, CodeResyncRequired, CodeIdempotencyConflict, CodeSuggestionOutdated, CodeSuggestionResolved, CodeStepTooLarge, CodePageTooLarge, CodeRateLimited, CodeStreamCapacity} {
		found := false
		for _, contractCode := range errorCodes {
			found = found || contractCode == code
		}
		if !found {
			t.Errorf("%s is not in the contract's error table", code)
		}
	}
}

// Many clients send steps at once, rebasing on stale_rev, while subscribers read: every
// subscriber that replays the steps ends on the server's text. Run with -race.
func TestConcurrentStepsAndSubscribers(t *testing.T) {
	session := NewSession(Options{Epoch: "e1", Text: "start\n"})
	const writers, stepsEach = 6, 15
	var clients []string
	for i := range writers {
		snapshot, err := session.Open(User{ID: fmt.Sprint("u", i), Name: "U", Kind: KindPerson}, true)
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, snapshot.You.ClientID)
	}
	type reader struct {
		sub  *Subscription
		text string
	}
	var readers []*reader
	for range 3 {
		sub, err := session.Subscribe(clients[0], "e1", 0)
		if err != nil {
			t.Fatal(err)
		}
		readers = append(readers, &reader{sub: sub, text: "start\n"})
	}
	stop := make(chan struct{})
	var readersDone sync.WaitGroup
	for _, r := range readers {
		readersDone.Add(1)
		go func() {
			defer readersDone.Done()
			for {
				event, ok := r.sub.Next(stop)
				if !ok {
					return
				}
				if event.Type != EventSteps {
					continue
				}
				for _, s := range event.Data.(StepsEvent).Steps {
					next, err := s.Changes.Apply(r.text)
					if err != nil {
						t.Error(err)
						return
					}
					r.text = next
				}
			}
		}()
	}

	var writersDone sync.WaitGroup
	for w, clientID := range clients {
		writersDone.Add(1)
		go func() {
			defer writersDone.Done()
			for n := range stepsEach {
				state := session.State()
				length := utf16Len(state.Text)
				changes := ChangeSet{{Keep: length}, {Replace: true, Insert: []string{fmt.Sprintf("w%d-%d;", w, n)}}}
				base := state.Rev
				for attempt := 0; ; attempt++ {
					_, err := session.Step(StepsRequest{Epoch: "e1", BaseRev: base, ClientID: clientID, StepID: fmt.Sprintf("w%d-%d-%d", w, n, attempt), Changes: changes})
					if err == nil {
						break
					}
					var refusal *Error
					if errors.As(err, &refusal) && refusal.Code == CodeRateLimited {
						time.Sleep(refusal.RetryAfter)
						continue
					}
					if refusal == nil || refusal.Code != CodeStaleRev {
						t.Error(err)
						return
					}
					for _, missed := range refusal.Steps {
						if changes, err = changes.Map(missed.Changes, false); err != nil {
							t.Error(err)
							return
						}
					}
					base = *refusal.Rev
				}
			}
		}()
	}
	writersDone.Wait()

	final := session.State()
	if final.Rev != writers*stepsEach {
		t.Fatalf("rev %d, want %d", final.Rev, writers*stepsEach)
	}
	for w := range writers {
		for n := range stepsEach {
			if !strings.Contains(final.Text, fmt.Sprintf("w%d-%d;", w, n)) {
				t.Fatalf("lost w%d-%d in %q", w, n, final.Text)
			}
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for _, r := range readers {
		for {
			r.sub.mu.Lock()
			empty := len(r.sub.queue) == 0
			r.sub.mu.Unlock()
			if empty || time.Now().After(deadline) {
				break
			}
			time.Sleep(time.Millisecond)
		}
	}
	close(stop)
	readersDone.Wait()
	for _, r := range readers {
		if r.text != final.Text {
			t.Fatalf("subscriber text %q, server %q", r.text, final.Text)
		}
	}
}

// A commit in the middle of a person's run must not credit them with the disk steps after it.
func TestContributorsAfterAMidRunCommit(t *testing.T) {
	session, _ := newTestSession("")
	a := open(t, session, ana, true)
	mustStep(t, session, a.You.ClientID, 0, "a1", `[[0,"a"]]`)    // rev 1
	if _, ok, err := session.ImportDisk("d"); err != nil || !ok { // rev 2
		t.Fatal(err)
	}
	mustStep(t, session, a.You.ClientID, 2, "a2", `[2,[0,"a"]]`) // rev 3
	if _, err := session.MarkSaved(1, "a", true, "c1"); err != nil {
		t.Fatal(err)
	}
	if got := session.Contributors(2); len(got) != 0 {
		t.Fatalf("contributors at 2 = %v; only a disk step follows the commit", got)
	}
	if got := session.Contributors(3); len(got) != 1 || got[0].User != ana {
		t.Fatalf("contributors at 3 = %v", got)
	}
}

func TestImportDiskRefusesAnOversizedFileAndKeepsItsState(t *testing.T) {
	session, _ := newTestSession("a")
	a := open(t, session, ana, true)
	mustStep(t, session, a.You.ClientID, 0, "a1", `[1,[0,"b"]]`) // "ab", not yet on disk
	before := session.State()

	_, ok, err := session.ImportDisk(strings.Repeat("x", MaxPageBytes+1))
	wantCode(t, err, CodePageTooLarge)
	if ok || session.State() != before {
		t.Fatalf("state %+v, want %+v", session.State(), before)
	}

	// The next change on disk still maps from the text last known there, "a".
	if _, _, err := session.ImportDisk("a\nc"); err != nil {
		t.Fatal(err)
	}
	if text := session.State().Text; text != "ab\nc" {
		t.Fatalf("text %q", text)
	}
}

func TestImportDiskKeepsTypingBeyondTheByteLimit(t *testing.T) {
	session, clock := newTestSession("")
	a := open(t, session, ana, true)
	chunk := strings.Repeat("x", 60<<10)
	rev := 0
	for joined := false; !joined; {
		changes := fmt.Sprintf(`[[0,%q]]`, chunk) // insert, then delete it again
		if rev%2 == 1 {
			changes = fmt.Sprintf(`[[%d]]`, len(chunk))
		}
		mustStep(t, session, a.You.ClientID, rev, fmt.Sprint("s", rev), changes)
		rev++
		joined = rev > 1 && len(session.diskPending) < rev
		clock.Advance(100 * time.Millisecond)
	}
	if rev >= MaxLogSteps {
		t.Fatalf("the limit was reached by count after %d steps, not by bytes", rev)
	}
	if _, _, err := session.ImportDisk("from disk"); err != nil {
		t.Fatal(err)
	}
	want := "from disk"
	if rev%2 == 1 {
		want = chunk + want
	}
	if text := session.State().Text; text != want {
		t.Fatalf("%d bytes, want %d", len(text), len(want))
	}
}

func TestRenameTellsEveryoneOnce(t *testing.T) {
	session, _ := newTestSession("abc")
	a := open(t, session, ana, true)
	b := open(t, session, ben, true)
	sub, err := session.Subscribe(b.You.ClientID, "e1", 0)
	if err != nil {
		t.Fatal(err)
	}
	drain(sub)
	session.Rename(a.You.ClientID, ana.Name)
	session.Rename("c-gone", "Nobody")
	if events := drain(sub); len(events) != 0 {
		t.Fatalf("an unchanged name sent %v", events)
	}
	session.Rename(a.You.ClientID, "Ana Ray")
	events := drain(sub)
	if len(events) != 1 || events[0].Type != EventParticipantJoin {
		t.Fatalf("a new name sent %v", events)
	}
	got := events[0].Data.(ParticipantJoinEvent).Participant
	if got.ClientID != a.You.ClientID || got.User.ID != ana.ID || got.User.Name != "Ana Ray" {
		t.Fatalf("renamed participant %+v", got)
	}
	if people := open(t, session, ben, true).Participants; people[0].User.Name != "Ana Ray" {
		t.Fatalf("a later reader sees %q", people[0].User.Name)
	}
}

func TestKeepAllIsAllOrNothing(t *testing.T) {
	text := strings.Repeat("x", MaxPageBytes-100)
	session, _ := newTestSession(text)
	a := open(t, session, ana, true)
	grow := strings.Repeat("y", 61) // each keep adds 60 bytes; both pass the limit
	first := addSuggestion(t, session, 0, 0, 1, grow)
	second := addSuggestion(t, session, 0, len(text)-1, len(text), grow)
	sub, _ := session.Subscribe(a.You.ClientID, "e1", session.State().Seq)
	drain(sub)

	_, err := session.KeepAll("e1", a.You.ClientID, []string{first.ID, second.ID})
	wantCode(t, err, CodePageTooLarge)
	if state := session.State(); state.Rev != 0 || state.Text != text {
		t.Fatalf("rev %d after a refused batch", state.Rev)
	}
	for _, id := range []string{first.ID, second.ID} {
		if got := suggestionByID(session, id); got.Status != SuggestionOpen {
			t.Fatalf("suggestion %s is %s", id, got.Status)
		}
	}
	for _, event := range drain(sub) {
		if event.Type != EventParticipantJoin {
			t.Fatalf("a refused batch sent %s", event.Type)
		}
	}
	if _, err := session.KeepAll("e1", a.You.ClientID, []string{first.ID}); err != nil {
		t.Fatalf("one keep alone fits: %v", err)
	}
}

// The replay and joins a stream starts with may pass the slow-subscriber limit by themselves.
func TestFullReplayDoesNotCountAsSlow(t *testing.T) {
	session, clock := newTestSession("")
	a := open(t, session, ana, true)
	for rev := range MaxLogSteps {
		mustStep(t, session, a.You.ClientID, rev, fmt.Sprint("s", rev), fmt.Sprintf(`[%d,[0,"x"]]`, rev))
		clock.Advance(100 * time.Millisecond)
	}
	clients := []string{a.You.ClientID}
	for len(clients) < MaxParticipants {
		clients = append(clients, open(t, session, ben, false).You.ClientID)
	}
	sub, err := session.Subscribe(clients[1], "e1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if replay := MaxLogSteps + MaxParticipants; replay < maxPendingEvents {
		t.Fatalf("replay of %d does not reach the limit of %d", replay, maxPendingEvents)
	}
	mustStep(t, session, a.You.ClientID, MaxLogSteps, "live", fmt.Sprintf(`[%d,[0,"x"]]`, MaxLogSteps))
	events := drain(sub)
	if len(events) != MaxLogSteps+MaxParticipants+1 || events[len(events)-1].Type != EventSteps {
		t.Fatalf("got %d events, last %+v", len(events), events[len(events)-1])
	}
}

func TestLeaveEndsTheClientsSubscriptions(t *testing.T) {
	session, _ := newTestSession("")
	a := open(t, session, ana, true)
	b := open(t, session, ben, true)
	subA, _ := session.Subscribe(a.You.ClientID, "e1", 0)
	subB, _ := session.Subscribe(b.You.ClientID, "e1", 0)
	drain(subA)
	drain(subB)

	session.Leave(b.You.ClientID)
	if _, ok := subB.Next(nil); ok {
		t.Fatal("a left client's subscription returned an event")
	}
	if events := drain(subA); len(events) != 1 || events[0].Type != EventParticipantLeave {
		t.Fatalf("events %+v", events)
	}
	mustStep(t, session, a.You.ClientID, 0, "s1", `[[0,"x"]]`)
	if _, ok := subB.Next(nil); ok {
		t.Fatal("a left client's subscription received a later step")
	}
}

func TestAuthorMarksAreCapped(t *testing.T) {
	session, clock := newTestSession("")
	a := open(t, session, ana, true)
	b := open(t, session, ben, true)
	// A one-off writer should survive a long run by other people.
	early := open(t, session, User{ID: "early", Name: "Early", Kind: KindPerson}, true)
	// Alternating authors make one mark per step.
	steps := 2*maxAuthorMarks + 5
	for rev := 0; rev < steps; rev++ {
		clientID := a.You.ClientID
		if rev == 0 {
			clientID = early.You.ClientID
		}
		if rev%2 == 1 {
			clientID = b.You.ClientID
		}
		clock.Advance(time.Second / StepsPerSecond)
		mustStep(t, session, clientID, rev, fmt.Sprintf("s%d", rev), fmt.Sprintf(`[%d,[0,"x"]]`, rev))
	}
	session.mu.Lock()
	marks := len(session.authorMarks)
	session.mu.Unlock()
	if marks != maxAuthorMarks {
		t.Fatalf("%d marks, want the cap %d", marks, maxAuthorMarks)
	}
	if got := session.Contributors(steps); len(got) != 3 || got[0].User.ID != "early" {
		t.Fatalf("contributors after log trimming: %+v", got)
	}
}

// TestStepAnswerSeqIsTheStepsEvent pins Step's answer: Seq is the seq of the steps event that carries
// the step, not of events the step caused after it, and a retry answers the same Rev and Seq.
func TestStepAnswerSeqIsTheStepsEvent(t *testing.T) {
	session, _ := newTestSession("Hello world!")
	a := open(t, session, ana, true)
	sub, _ := session.Subscribe(a.You.ClientID, "e1", 0)
	addSuggestion(t, session, 0, 6, 11, "team") // seq 1

	answer := mustStep(t, session, a.You.ClientID, 0, "s1", `[8,[0,"r"],4]`) // steps seq 2, outdates the suggestion at seq 3
	if answer.Rev != 1 || answer.Seq != 2 {
		t.Fatalf("answer %+v, want rev 1 seq 2", answer)
	}
	var stepsSeq int
	for _, event := range drain(sub) {
		if event.Type == EventSteps {
			stepsSeq = event.Seq
		}
	}
	if stepsSeq != answer.Seq || session.State().Seq != 3 {
		t.Fatalf("steps event seq %d, session seq %d; answer %+v", stepsSeq, session.State().Seq, answer)
	}
	if _, err := session.MarkSaved(1, session.State().Text, false, ""); err != nil { // seq 4
		t.Fatal(err)
	}
	if again := mustStep(t, session, a.You.ClientID, 0, "s1", `[8,[0,"r"],4]`); again != answer {
		t.Fatalf("retry answered %+v, want %+v", again, answer)
	}
}

// A save can reach the disk without the session hearing of it: its answer is late, or the API stops.
func TestImportDiskKnowsATriedSave(t *testing.T) {
	for _, restart := range []bool{false, true} {
		journal := newMemJournal()
		session := newJournaledSession("abc", journal)
		a := open(t, session, ana, true)
		if _, _, err := session.ImportDisk("Xabc"); err != nil {
			t.Fatal(err)
		}
		mustStep(t, session, a.You.ClientID, 1, "s1", `[4,[0,"!"]]`)
		session.TrySave(2, hashText("Xabc!"))
		mustStep(t, session, a.You.ClientID, 2, "s2", `[5,[0,"?"]]`)
		session.TrySave(3, hashText("Xabc!?"))
		if restart {
			session = journal.restore(t)
		}
		if _, changed, err := session.ImportDisk("Xabc!"); err != nil || changed {
			t.Fatalf("restart %v: changed %v, %v", restart, changed, err)
		}
		if state := session.State(); state.Text != "Xabc!?" || state.SavedRev != 2 {
			t.Fatalf("restart %v: %+v", restart, state)
		}
		// Only the last change is still missing on disk.
		if _, _, err := session.ImportDisk("Yabc!"); err != nil {
			t.Fatal(err)
		}
		if text := session.State().Text; text != "Yabc!?" {
			t.Fatalf("restart %v: text %q", restart, text)
		}
	}
}

// Someone else can write what a person typed and took back. That is their change, not a save of the session.
func TestImportDiskKeepsAChangeThatLooksLikeEarlierTyping(t *testing.T) {
	session, _ := newTestSession("abc")
	a := open(t, session, ana, true)
	mustStep(t, session, a.You.ClientID, 0, "s1", `[3,[0,"!"]]`)
	session.TrySave(1, hashText("abc!"))() // Refused, so it wrote nothing.
	mustStep(t, session, a.You.ClientID, 1, "s2", `[3,[1]]`)
	mustStep(t, session, a.You.ClientID, 2, "s3", `[[0,"X"],3]`)
	if _, _, err := session.ImportDisk("abc!"); err != nil {
		t.Fatal(err)
	}
	if text := session.State().Text; text != "Xabc!" {
		t.Fatalf("text %q", text)
	}
}
