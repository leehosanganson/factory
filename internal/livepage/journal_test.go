package livepage

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

// memJournal keeps what a session journals as JSON, as the API store does, and can refuse writes.
type memJournal struct {
	mu        sync.Mutex
	state     []byte
	steps     map[int][]byte
	saves     int
	failSteps bool
	failState bool
	// comments holds each kept comment as JSON.
	comments     map[string][]byte
	failComments bool
}

func newMemJournal() *memJournal {
	return &memJournal{steps: map[int][]byte{}, comments: map[string][]byte{}}
}

func (j *memJournal) AppendStep(step Step) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.failSteps {
		return errors.New("store down")
	}
	data, err := json.Marshal(step)
	if err != nil {
		return err
	}
	j.steps[step.Rev] = data
	return nil
}

func (j *memJournal) SaveState(state Kept) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.failState {
		return errors.New("store down")
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	j.state = data
	j.saves++
	for rev := range j.steps {
		if rev > state.Rev || rev <= state.Rev-MaxLogSteps {
			delete(j.steps, rev)
		}
	}
	return nil
}

func (j *memJournal) SaveComment(comment KeptComment) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.failComments {
		return errors.New("store down")
	}
	data, err := json.Marshal(comment)
	j.comments[comment.Comment.ID] = data
	return err
}

func (j *memJournal) DeleteComment(id string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.failComments {
		return errors.New("store down")
	}
	delete(j.comments, id)
	return nil
}

// keptComments decodes the comments the journal holds.
func (j *memJournal) keptComments(t *testing.T) []KeptComment {
	t.Helper()
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []KeptComment
	for _, data := range j.comments {
		var comment KeptComment
		if err := json.Unmarshal(data, &comment); err != nil {
			t.Fatal(err)
		}
		out = append(out, comment)
	}
	return out
}

// restore starts a new session from what the journal holds, as a restarted API process does.
func (j *memJournal) restore(t *testing.T) *Session {
	t.Helper()
	j.mu.Lock()
	var state Kept
	if err := json.Unmarshal(j.state, &state); err != nil {
		t.Fatal(err)
	}
	var steps []Step
	for _, data := range j.steps {
		var step Step
		if err := json.Unmarshal(data, &step); err != nil {
			t.Fatal(err)
		}
		steps = append(steps, step)
	}
	j.mu.Unlock()
	session, err := Restore(Options{Clock: newManualClock(), Journal: j, NewID: counterID("r"), Comments: j.keptComments(t)}, state, steps)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func counterID(prefix string) func() string {
	var mu sync.Mutex
	counter := 0
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		counter++
		return fmt.Sprint(prefix, counter)
	}
}

func newJournaledSession(text string, journal *memJournal) *Session {
	return NewSession(Options{Epoch: "e1", Text: text, Clock: newManualClock(), NewID: counterID(""), Journal: journal})
}

func TestRestoredSessionResumesTheSameEpoch(t *testing.T) {
	journal := newMemJournal()
	session := newJournaledSession("Hello world", journal)
	ana1 := open(t, session, ana, true)
	mustStep(t, session, ana1.You.ClientID, 0, "a1", `[5,[0,","],6]`)
	added, err := session.AddSuggestions(agent, "d-1", 1, []SuggestionInput{{From: 7, To: 12, Insert: "team"}, {From: 0, To: 5, Insert: "Hi"}, {From: 12, To: 12, Insert: "!"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.Drop("e1", ana1.You.ClientID, added[1].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := session.MarkSaved(1, "Hello, world", true, ""); err != nil {
		t.Fatal(err)
	}
	mustStep(t, session, ana1.You.ClientID, 1, "a2", `[[5,"Howdy"],7]`)
	before := session.State()

	restored := journal.restore(t)
	after := restored.State()
	if after.Epoch != "e1" || after.Rev != before.Rev || after.Text != "Howdy, world" || after.SavedRev != 1 {
		t.Fatalf("restored %+v, want %+v", after, before)
	}
	if after.Seq <= before.Seq {
		t.Fatalf("seq %d is not past %d", after.Seq, before.Seq)
	}
	// Every stream from before the restart resyncs: no event id is used twice.
	ben1 := open(t, restored, ben, true)
	sub, err := restored.Subscribe(ben1.You.ClientID, "e1", before.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if events := drain(sub); len(events) != 1 || events[0].Type != EventResync {
		t.Fatalf("events %v", eventTypesOf(events))
	}
	// Suggestions and their decisions survive; the undecided ones can still be decided.
	if len(ben1.Suggestions) != 2 || ben1.Suggestions[0].ID != added[0].ID || ben1.Suggestions[1].Status != SuggestionOpen {
		t.Fatalf("suggestions %+v", ben1.Suggestions)
	}
	if dropped := suggestionByID(restored, added[1].ID); dropped.Status != SuggestionDropped || dropped.DecidedBy == nil || dropped.DecidedBy.ID != ana.ID {
		t.Fatalf("dropped %+v", dropped)
	}
	if _, err := restored.Keep("e1", ben1.You.ClientID, added[0].ID); err != nil {
		t.Fatal(err)
	}
	if text := restored.State().Text; text != "Howdy, team" {
		t.Fatalf("text %q", text)
	}
	// A client that still holds a revision from before the restart rebases on the kept log.
	_, err = step(restored, ben1.You.ClientID, 1, "b1", `[12,[0,"?"]]`)
	if stale := wantCode(t, err, CodeStaleRev); len(stale.Steps) != 2 || stale.Steps[0].StepID != "a2" {
		t.Fatalf("stale %+v", stale.Steps)
	}
	if marks := restored.Contributors(restored.State().Rev); len(marks) == 0 || marks[len(marks)-1].User.ID != ben.ID {
		t.Fatalf("contributors %+v", marks)
	}
	if rev, ok := restored.SavedRev(hashText("Hello, world")); !ok || rev != 1 {
		t.Fatalf("saved rev %d %v", rev, ok)
	}
}

func TestStepIsRefusedWhenItCannotBeKept(t *testing.T) {
	journal := newMemJournal()
	session := newJournaledSession("abc", journal)
	snap := open(t, session, ana, true)
	journal.failSteps = true
	_, err := step(session, snap.You.ClientID, 0, "s1", `[3,[0,"d"]]`)
	wantCode(t, err, CodeNotebookUnavailable)
	if state := session.State(); state.Rev != 0 || state.Text != "abc" {
		t.Fatalf("state %+v", state)
	}
	journal.failSteps = false
	mustStep(t, session, snap.You.ClientID, 0, "s2", `[3,[0,"d"]]`)
	if restored := journal.restore(t).State(); restored.Rev != 1 || restored.Text != "abcd" {
		t.Fatalf("restored %+v", restored)
	}
}

func TestSuggestionsAreNotAddedWhenTheyCannotBeKept(t *testing.T) {
	journal := newMemJournal()
	session := newJournaledSession("abc", journal)
	journal.failState = true
	if _, err := session.AddSuggestions(agent, "d-1", 0, []SuggestionInput{{From: 0, To: 1, Insert: "A"}}); ErrorCode(err) != CodeNotebookUnavailable {
		t.Fatalf("error %v", err)
	}
	if session.HasOpenSuggestions() {
		t.Fatal("a suggestion that was not kept was added")
	}
	// The next step keeps the state first, and is refused while that fails.
	snap := open(t, session, ana, true)
	_, err := step(session, snap.You.ClientID, 0, "s1", `[3,[0,"d"]]`)
	wantCode(t, err, CodeNotebookUnavailable)
}

func TestStateIsKeptEveryHundredStepsAndTheLogIsBounded(t *testing.T) {
	journal := newMemJournal()
	clock := newManualClock()
	session := NewSession(Options{Epoch: "e1", Clock: clock, NewID: counterID(""), Journal: journal})
	snap := open(t, session, ana, true)
	for i := range 2*stateEvery + 10 {
		clock.Advance(time.Second)
		mustStep(t, session, snap.You.ClientID, i, fmt.Sprint("s", i), fmt.Sprintf(`[%d,[0,"x"]]`, i))
	}
	if journal.saves != 3 {
		t.Fatalf("states kept %d times, want 3 (the first step and every %d after)", journal.saves, stateEvery)
	}
	var state Kept
	if err := json.Unmarshal(journal.state, &state); err != nil {
		t.Fatal(err)
	}
	if state.Rev != 2*stateEvery || len(journal.steps) != 2*stateEvery+10 {
		t.Fatalf("state rev %d, %d steps kept", state.Rev, len(journal.steps))
	}
	restored := journal.restore(t)
	if got := restored.State(); got.Rev != 2*stateEvery+10 || len(got.Text) != got.Rev {
		t.Fatalf("restored %+v", got)
	}
	// The whole log came back: a step from revision 0 rebases.
	reopened := open(t, restored, ana, true)
	_, err := step(restored, reopened.You.ClientID, 0, "late", `[[0,"y"]]`)
	if stale := wantCode(t, err, CodeStaleRev); len(stale.Steps) != 2*stateEvery+10 {
		t.Fatalf("%d steps", len(stale.Steps))
	}
}

func TestRestoreReplaysAKeepAfterTheKeptState(t *testing.T) {
	journal := newMemJournal()
	session := newJournaledSession("one two", journal)
	snap := open(t, session, ana, true)
	added, err := session.AddSuggestions(agent, "d-1", 0, []SuggestionInput{{From: 4, To: 7, Insert: "three"}})
	if err != nil {
		t.Fatal(err)
	}
	// The keep's step is kept; the state after the decision is not.
	session.mu.Lock()
	session.journal = stepOnlyJournal{journal}
	session.mu.Unlock()
	if _, err := session.Keep("e1", snap.You.ClientID, added[0].ID); err != nil {
		t.Fatal(err)
	}
	restored := journal.restore(t)
	if text := restored.State().Text; text != "one three" {
		t.Fatalf("text %q", text)
	}
	if marks := restored.Contributors(1); len(marks) != 1 || marks[0].User != ana || marks[0].Agent != agent {
		t.Fatalf("restored credits: %+v", marks)
	}
	kept := suggestionByID(restored, added[0].ID)
	if kept.Status != SuggestionKept || kept.DecidedBy == nil || kept.DecidedBy.ID != ana.ID || kept.To != 9 {
		t.Fatalf("kept %+v", kept)
	}
}

// stepOnlyJournal keeps steps but never a state, as a store that fails after each step would.
type stepOnlyJournal struct{ *memJournal }

func (stepOnlyJournal) SaveState(Kept) error { return errors.New("store down") }

func TestRestoreRefusesStepsWithAGap(t *testing.T) {
	state := Kept{Epoch: "e1", Rev: 1, Text: "ab", DiskText: "ab"}
	steps := []Step{{Rev: 3, Changes: ChangeSet{{Keep: 2}, {Replace: true, Insert: []string{"c"}}}}}
	if _, err := Restore(Options{}, state, steps); err == nil {
		t.Fatal("restored over a gap")
	}
}

func TestRestoreTakesTheChangeSinceTheTextOnDisk(t *testing.T) {
	journal := newMemJournal()
	session := newJournaledSession("abc", journal)
	snap := open(t, session, ana, true)
	mustStep(t, session, snap.You.ClientID, 0, "s1", `[3,[0,"d"]]`)
	restored := journal.restore(t)
	if hash := restored.DiskHash(); hash != hashText("abc") {
		t.Fatalf("disk hash %s", hash)
	}
	// A change on disk made while the API was down is mapped over the unsaved step.
	if _, ok, err := restored.ImportDisk("Xabc"); err != nil || !ok {
		t.Fatalf("import %v %v", ok, err)
	}
	if text := restored.State().Text; text != "Xabcd" {
		t.Fatalf("text %q", text)
	}
	if !slices.ContainsFunc(restored.log, func(step Step) bool { return step.Author == DiskUser }) {
		t.Fatal("no disk step")
	}
}

// A crash after the page was written but before the save was kept leaves the restored session with
// an older text on disk; the file then holds the session's text, which is no change at all.
func TestRestoreTakesAFileThatHoldsTheSessionTextAsSaved(t *testing.T) {
	journal := newMemJournal()
	session := newJournaledSession("abc", journal)
	snap := open(t, session, ana, true)
	mustStep(t, session, snap.You.ClientID, 0, "s1", `[3,[0,"d"]]`)
	restored := journal.restore(t)
	if hash := restored.DiskHash(); hash != hashText("abc") {
		t.Fatalf("disk hash %s", hash)
	}
	step, changed, err := restored.ImportDisk("abcd")
	if err != nil || changed || step.Rev != 0 {
		t.Fatalf("import %+v %v %v", step, changed, err)
	}
	state := restored.State()
	if state.Text != "abcd" || state.Rev != 1 || state.SavedRev != 1 || restored.DiskHash() != hashText("abcd") {
		t.Fatalf("state %+v", state)
	}
	if slices.ContainsFunc(restored.log, func(step Step) bool { return step.Author == DiskUser }) {
		t.Fatal("a disk step was added")
	}
	// The save is kept: a second restart starts from it.
	if again := journal.restore(t).State(); again.SavedRev != 1 || again.Text != "abcd" {
		t.Fatalf("restored again %+v", again)
	}
}

// A drop has no step to replay, so one that cannot be kept is refused and undone rather than come
// back open after a restart.
func TestDropIsRefusedWhenItCannotBeKept(t *testing.T) {
	journal := newMemJournal()
	session := newJournaledSession("one two", journal)
	snap := open(t, session, ana, true)
	added, err := session.AddSuggestions(agent, "d-1", 0, []SuggestionInput{{From: 4, To: 7, Insert: "three"}})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := session.Subscribe(snap.You.ClientID, "e1", session.State().Seq)
	if err != nil {
		t.Fatal(err)
	}
	journal.mu.Lock()
	journal.failState = true
	journal.mu.Unlock()
	if _, err := session.Drop("e1", snap.You.ClientID, added[0].ID); ErrorCode(err) != CodeNotebookUnavailable {
		t.Fatalf("drop error %v", err)
	}
	if open := suggestionByID(session, added[0].ID); open.Status != SuggestionOpen || open.DecidedBy != nil {
		t.Fatalf("after a refused drop %+v", open)
	}
	if types := eventTypesOf(drain(sub)); slices.Contains(types, EventSuggestionResolve) {
		t.Fatalf("events %v", types)
	}
	journal.mu.Lock()
	journal.failState = false
	journal.mu.Unlock()
	if _, err := session.Drop("e1", snap.You.ClientID, added[0].ID); err != nil {
		t.Fatal(err)
	}
	if dropped := suggestionByID(journal.restore(t), added[0].ID); dropped.Status != SuggestionDropped {
		t.Fatalf("restored %+v", dropped)
	}
}
