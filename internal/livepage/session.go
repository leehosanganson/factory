package livepage

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// Limits from the contract.
const (
	MaxStepBytes          = 64 << 10  // inserted UTF-8 text in one step
	MaxPageBytes          = 256 << 10 // page size after a step
	StepsPerSecond        = 20
	StepBurst             = 40
	PresenceIntervalMS    = 100
	StreamLifetimeSeconds = 600
	MaxParticipants       = 32
	MaxLogSteps           = 1000
	MaxLogBytes           = 2 << 20
	MaxOpenSuggestions    = 500
	MaxBatchIDs           = 500

	// IdempotencyTTL is how long a step_id is remembered per page and person.
	IdempotencyTTL = 15 * time.Minute
	// StreamOpenTimeout is how long an opened client may go without a stream before it is forgotten.
	StreamOpenTimeout = 30 * time.Second
	// presenceFanoutInterval is the shortest gap between two presence events from one client.
	presenceFanoutInterval = PresenceIntervalMS * time.Millisecond
	// maxPendingEvents is how far a subscriber may fall behind before it is told to resync.
	maxPendingEvents = 1024
	// maxAuthorMarks caps the commit-author marks kept between two commits. Past it a repeated mark (or the oldest)
	// is dropped: a checkpoint of a revision that old then makes no commit rather than name someone
	// who did not write it, and the next checkpoint commits the text.
	maxAuthorMarks = MaxLogSteps
	// maxSavedTexts caps the texts a session remembers it saved, to find which revision an agent's
	// result started from.
	maxSavedTexts = 64
	// maxTriedTexts caps the saves a session remembers while none of them is known to have reached the disk.
	maxTriedTexts = 256
	// stateEvery is how many steps may follow the last kept state before the session keeps it again,
	// which bounds the steps replayed when the session is restored.
	stateEvery = 100
	// maxKeptDecided caps the decided suggestions a kept state holds; undecided ones are all kept.
	maxKeptDecided = 100
	// restoreSeqGap moves a restored session's seq past every event the old process may have sent
	// after its last kept state, so no event id is used twice and every stream that reconnects resyncs.
	restoreSeqGap = 1 << 20
)

// Resync reasons.
const (
	ResyncEpochChanged = "epoch_changed"
	ResyncLogTrimmed   = "log_trimmed"
	ResyncTooSlow      = "too_slow"
	// ResyncMoved means that the page's address no longer leads to this session: the note was renamed or removed, or
	// its notebook moved into the database.
	ResyncMoved = "moved"
)

// DiskUser authors steps imported from a change on disk.
var DiskUser = User{ID: "disk", Name: "Disk", Kind: KindDisk}

// participantColors is the participant palette; each user on a page keeps the first colour given.
var participantColors = []string{"#5e6ad2", "#d9730d", "#0f7b6c", "#e03e3e", "#9065b0", "#2f80ed", "#c4554d", "#448361"}

var idempotencyKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// Clock gives the session the time and delayed calls; tests inject a manual one.
type Clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func())
}

type systemClock struct{}

func (systemClock) Now() time.Time                      { return time.Now() }
func (systemClock) AfterFunc(d time.Duration, f func()) { time.AfterFunc(d, f) }

// Options configure a new Session.
type Options struct {
	// Epoch names this incarnation of the page's session.
	Epoch string
	// Text is the page text, as read from disk, at revision 0.
	Text string
	// Clock defaults to the system clock.
	Clock Clock
	// NewID returns a unique id for clients, steps and suggestions; it defaults to random hex.
	NewID func() string
	// Journal keeps the session's state outside the process; nil keeps nothing.
	Journal Journal
	// Comments are the page's comments as the Journal keeps them.
	Comments []KeptComment
}

// Journal keeps a session's state in the API store, so a restarted API process can resume the page.
// The session calls it while it holds its lock, so a Journal must not call back into the session.
type Journal interface {
	// AppendStep keeps a step before the session accepts it. An error refuses the step, so every
	// step a client saw accepted is kept.
	AppendStep(step Step) error
	// SaveState keeps the whole state at its revision. Steps kept after it are replayed onto it when
	// the session is restored; steps up to it fill the restored step log.
	SaveState(state Kept) error
	// SaveComment keeps a comment, replacing the one with its id, before the session accepts it.
	SaveComment(comment KeptComment) error
	// DeleteComment forgets a comment before the session does.
	DeleteComment(id string) error
}

// Kept is a session's state as the Journal keeps it.
type Kept struct {
	Epoch    string `json:"epoch"`
	Rev      int    `json:"rev"`
	Seq      int    `json:"seq"`
	Text     string `json:"text"`
	SavedRev int    `json:"saved_rev"`
	// DiskText is the text last known on disk.
	DiskText    string       `json:"disk_text"`
	Saved       []SavedText  `json:"saved"`
	Tried       []SavedText  `json:"tried,omitempty"`
	AuthorMarks []AuthorMark `json:"author_marks"`
	// Suggestions holds every undecided suggestion and the last decided ones.
	Suggestions []Suggestion `json:"suggestions"`
	// Comments holds where each comment is at Rev; the comments are kept on their own.
	Comments []CommentAnchor `json:"comments,omitempty"`
}

// SavedText is a text the page on disk held at a revision, by its hash.
type SavedText struct {
	Rev  int    `json:"rev"`
	Hash string `json:"hash"`
}

// AuthorMark is a run of consecutive revisions all stepped by one person since the last commit.
type AuthorMark struct {
	From  int  `json:"from"`
	To    int  `json:"to"`
	User  User `json:"user"`
	Agent User `json:"agent,omitzero"`
}

// Event is one stream event. Seq is 0 for events that are not durable (presence, participants,
// resync); Data is one of the event data types in contract.go.
type Event struct {
	Type  string
	Epoch string
	Seq   int
	Data  any
}

// ID is the SSE id, {epoch}:{seq}, or "" for an event that is not durable.
func (e Event) ID() string {
	if e.Seq == 0 {
		return ""
	}
	return fmt.Sprintf("%s:%d", e.Epoch, e.Seq)
}

// SuggestionInput is one replacement in an agent's result: replace From..To with Insert.
type SuggestionInput struct {
	From   int
	To     int
	Insert string
}

// State is the session's current text and counters, for flushing to disk.
type State struct {
	Epoch    string
	Rev      int
	Seq      int
	SavedRev int
	Text     string
	Hash     string
}

// Session is the live state of one page: text, revision, a capped step log, durable events,
// participants, subscribers and suggestions. It is safe for concurrent use and keeps nothing on
// disk.
type Session struct {
	mu    sync.Mutex
	clock Clock
	newID func() string
	epoch string
	text  string
	rev   int
	seq   int
	// stepSeq is the seq of the last steps event.
	stepSeq int

	log      []Step // the last steps; log[i].Rev == rev-len(log)+i+1
	logSizes []int
	logBytes int

	events      []Event // the last durable events; events[i].Seq == seq-len(events)+i+1
	eventSizes  []int
	eventBytes  int
	subscribers map[*Subscription]struct{}

	clients []*client
	colors  map[string]string

	suggestions []*Suggestion
	// delegations holds the latest state of the page's delegations, in the order they arrived.
	delegations []Delegation
	// comments are the page's comments, open and resolved, oldest first. waiting lists those kept
	// after the state being restored, until the replay reaches their revision.
	comments      []*comment
	waiting       []*comment
	commentWrites map[string]commentAnswer

	keys     map[string]stepAnswer
	keyOrder []stepKey

	savedRev int
	// diskText is the text last known on disk, and diskPending the changes since then, in order,
	// so a change on disk can be mapped onto the current text. Past the limits they are kept as one change.
	diskText         string
	diskPending      []ChangeSet
	diskPendingBytes int
	// tried holds the saves begun since the text last known on disk. Each of them may have reached it.
	tried []SavedText

	// authorMarks lists the person-authored steps since the last commit, one mark per run of
	// consecutive revisions by one person, so every revision in a mark is that person's step and a
	// checkpoint can name its human author.
	authorMarks []AuthorMark
	// saved lists, oldest first, the texts the page on disk held and at which revision.
	saved []SavedText

	journal Journal
	// kept is true once the journal holds a state; keptRev is that state's revision. keptStale is
	// true when the last state change could not be kept, so the next step keeps the state first.
	kept      bool
	keptRev   int
	keptStale bool
}

type client struct {
	participant Participant
	streamed    bool
	tokens      float64
	refilled    time.Time
	lastFanout  time.Time
	pending     bool
	timerArmed  bool
}

type stepKey struct {
	key string
	at  time.Time
}

type stepAnswer struct {
	body     [32]byte
	response StepsResponse
}

// NewSession starts a session at revision 0 with the given text. It looks for each kept comment's
// passage in the text and detaches those it cannot place.
func NewSession(opts Options) *Session {
	session := newSession(opts)
	session.loadComments(opts.Comments, false, nil)
	return session
}

func newSession(opts Options) *Session {
	session := &Session{
		clock:         opts.Clock,
		newID:         opts.NewID,
		epoch:         opts.Epoch,
		text:          opts.Text,
		subscribers:   map[*Subscription]struct{}{},
		colors:        map[string]string{},
		keys:          map[string]stepAnswer{},
		commentWrites: map[string]commentAnswer{},
		diskText:      opts.Text,
		saved:         []SavedText{{Rev: 0, Hash: hashText(opts.Text)}},
		journal:       opts.Journal,
	}
	if session.clock == nil {
		session.clock = systemClock{}
	}
	if session.newID == nil {
		session.newID = randomID
	}
	return session
}

func randomID() string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(raw[:])
}

// Open registers a new client for user and returns the snapshot it starts from. A 33rd client is
// refused with stream_capacity. A client that does not subscribe within StreamOpenTimeout is
// forgotten.
func (s *Session) Open(user User, canEdit bool) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.clients) >= MaxParticipants {
		return Snapshot{}, newError(CodeStreamCapacity, "Live page capacity is full.")
	}
	color, ok := s.colors[user.ID]
	if !ok {
		color = participantColors[len(s.colors)%len(participantColors)]
		s.colors[user.ID] = color
	}
	now := s.clock.Now()
	c := &client{
		participant: Participant{ClientID: "c-" + s.newID(), User: user, Color: color, CanEdit: canEdit},
		tokens:      StepBurst,
		refilled:    now,
	}
	s.clients = append(s.clients, c)
	s.broadcast(Event{Type: EventParticipantJoin, Epoch: s.epoch, Data: ParticipantJoinEvent{Participant: copyParticipant(c.participant)}}, "")
	id := c.participant.ClientID
	s.clock.AfterFunc(StreamOpenTimeout, func() { s.forgetUnstreamed(id) })

	snapshot := Snapshot{
		Epoch:        s.epoch,
		Rev:          s.rev,
		Seq:          s.seq,
		Text:         s.text,
		Hash:         hashText(s.text),
		SavedRev:     s.savedRev,
		Participants: make([]Participant, 0, len(s.clients)),
		Suggestions:  []Suggestion{},
		Delegations:  []Delegation{},
		Comments:     make([]PageComment, 0, len(s.comments)),
		You:          You{ClientID: id, User: user, CanEdit: canEdit},
		Limits: Limits{
			MaxStepBytes:          MaxStepBytes,
			MaxPageBytes:          MaxPageBytes,
			StepsPerSecond:        StepsPerSecond,
			PresenceIntervalMS:    PresenceIntervalMS,
			StreamLifetimeSeconds: StreamLifetimeSeconds,
		},
	}
	for _, other := range s.clients {
		snapshot.Participants = append(snapshot.Participants, copyParticipant(other.participant))
	}
	for _, suggestion := range s.suggestions {
		if suggestion.Status == SuggestionOpen || suggestion.Status == SuggestionOutdated {
			snapshot.Suggestions = append(snapshot.Suggestions, *suggestion)
		}
	}
	for _, delegation := range s.delegations {
		if !DelegationFinished(delegation.Status) {
			snapshot.Delegations = append(snapshot.Delegations, delegation)
		}
	}
	for _, c := range s.comments {
		snapshot.Comments = append(snapshot.Comments, c.page().forUser(user.ID))
	}
	return snapshot, nil
}

func (s *Session) forgetUnstreamed(clientID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.client(clientID); c != nil && !c.streamed {
		s.removeClient(clientID)
	}
}

// Rename gives a client the name its person has now. Everyone hears of a new one as the same client joining again.
func (s *Session) Rename(clientID, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.client(clientID)
	if c == nil || c.participant.User.Name == name {
		return
	}
	c.participant.User.Name = name
	s.broadcast(Event{Type: EventParticipantJoin, Epoch: s.epoch, Data: ParticipantJoinEvent{Participant: copyParticipant(c.participant)}}, "")
}

// Leave forgets a client, tells everyone, and closes its subscriptions.
func (s *Session) Leave(clientID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeClient(clientID)
}

func (s *Session) removeClient(clientID string) {
	index := slices.IndexFunc(s.clients, func(c *client) bool { return c.participant.ClientID == clientID })
	if index < 0 {
		return
	}
	s.clients = slices.Delete(s.clients, index, index+1)
	for sub := range s.subscribers {
		if sub.clientID == clientID {
			delete(s.subscribers, sub)
			sub.finish(nil)
		}
	}
	s.broadcast(Event{Type: EventParticipantLeave, Epoch: s.epoch, Data: ParticipantLeaveEvent{ClientID: clientID}}, "")
}

// Participants returns the clients on the page.
func (s *Session) Participants() []Participant {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Participant, 0, len(s.clients))
	for _, c := range s.clients {
		out = append(out, copyParticipant(c.participant))
	}
	return out
}

// State returns the current text and counters.
func (s *Session) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return State{Epoch: s.epoch, Rev: s.rev, Seq: s.seq, SavedRev: s.savedRev, Text: s.text, Hash: hashText(s.text)}
}

// Step applies one change sent against base_rev. The answer's Seq is the seq of the steps event
// that carries this step, even when the step also sent later events (such as a suggestion becoming
// outdated), and a retry with the same step_id answers the same Rev and Seq.
func (s *Session) Step(req StepsRequest) (StepsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.editor(req.Epoch, req.ClientID)
	if err != nil {
		return StepsResponse{}, err
	}
	if !idempotencyKey.MatchString(req.StepID) {
		return StepsResponse{}, newError(CodeInvalidRequest, "step_id must be 1 to 128 characters of A-Z, a-z, 0-9, _ or -.")
	}
	now := s.clock.Now()
	key := c.participant.User.ID + "\x00" + req.StepID
	body := stepBodyHash(req)
	s.pruneKeys(now)
	if answer, ok := s.keys[key]; ok {
		if answer.body != body {
			return StepsResponse{}, newError(CodeIdempotencyConflict, "This key was used for a different request.")
		}
		return answer.response, nil
	}
	if wait := c.take(now); wait > 0 {
		return StepsResponse{}, &Error{Code: CodeRateLimited, Message: "Too many steps; wait and send again.", RetryAfter: wait}
	}
	if req.BaseRev > s.rev || req.BaseRev < 0 {
		return StepsResponse{}, newError(CodeInvalidChanges, "base_rev is not a revision of this page.")
	}
	if req.BaseRev < s.rev {
		if req.BaseRev < s.logBase() {
			return StepsResponse{}, revError(CodeResyncRequired, "The page moved on too far; open it again.", s.epoch, s.rev)
		}
		stale := revError(CodeStaleRev, "The page changed; rebase and send again.", s.epoch, s.rev)
		stale.Steps = slices.Clone(s.log[req.BaseRev-s.logBase():])
		return StepsResponse{}, stale
	}
	if insertedBytes(req.Changes) > MaxStepBytes {
		return StepsResponse{}, newError(CodeStepTooLarge, "The step inserts more than 64 KiB.")
	}
	text, err := req.Changes.Apply(s.text)
	if err != nil {
		return StepsResponse{}, newError(CodeInvalidChanges, err.Error())
	}
	if len(text) > MaxPageBytes {
		return StepsResponse{}, newError(CodePageTooLarge, "The page would grow past 256 KiB.")
	}
	step := Step{Rev: s.rev + 1, ClientID: req.ClientID, StepID: req.StepID, Author: c.participant.User, Changes: req.Changes, At: s.timestamp()}
	if err := s.journalStep(step); err != nil {
		return StepsResponse{}, err
	}
	s.applyStep(text, step, nil)
	s.afterStep()
	response := StepsResponse{Rev: step.Rev, Seq: s.stepSeq}
	s.keys[key] = stepAnswer{body: body, response: response}
	s.keyOrder = append(s.keyOrder, stepKey{key: key, at: now})
	return response, nil
}

// editor finds a client that may edit, after checking the epoch.
func (s *Session) editor(epoch, clientID string) (*client, error) {
	if epoch != s.epoch {
		return nil, revError(CodeEpochChanged, "The page's session restarted; open it again.", s.epoch, s.rev)
	}
	c := s.client(clientID)
	if c == nil {
		return nil, newError(CodeNotFound, "Unknown client.")
	}
	if !c.participant.CanEdit {
		return nil, newError(CodeReadOnly, "You may read this page but not edit it.")
	}
	return c, nil
}

func (s *Session) client(clientID string) *client {
	for _, c := range s.clients {
		if c.participant.ClientID == clientID {
			return c
		}
	}
	return nil
}

// take spends one step token, refilling at StepsPerSecond up to StepBurst, and returns how long to
// wait when none is left.
func (c *client) take(now time.Time) time.Duration {
	c.tokens = min(StepBurst, c.tokens+now.Sub(c.refilled).Seconds()*StepsPerSecond)
	c.refilled = now
	if c.tokens >= 1 {
		c.tokens--
		return 0
	}
	return time.Duration((1 - c.tokens) / StepsPerSecond * float64(time.Second))
}

func (s *Session) pruneKeys(now time.Time) {
	drop := 0
	for drop < len(s.keyOrder) && now.Sub(s.keyOrder[drop].at) > IdempotencyTTL {
		delete(s.keys, s.keyOrder[drop].key)
		drop++
	}
	s.keyOrder = s.keyOrder[drop:]
}

func stepBodyHash(req StepsRequest) [32]byte {
	body, _ := json.Marshal(req)
	return sha256.Sum256(body)
}

func insertedBytes(changes ChangeSet) int {
	total := 0
	for _, section := range changes {
		for i, line := range section.Insert {
			if i > 0 {
				total++
			}
			total += len(line)
		}
	}
	return total
}

// logBase is the oldest revision a step can still be based on.
func (s *Session) logBase() int { return s.rev - len(s.log) }

// applyStep records an accepted step, whose Rev is the next revision, that turned the text into
// text, sends the steps event, and maps the suggestions (except the kept suggestion) and the comments through it. s.stepSeq is the
// steps event's seq. A change strictly inside an open suggestion's range makes it outdated; an empty
// range is outdated when a deletion spans its point.
func (s *Session) applyStep(text string, step Step, kept *Suggestion) {
	before := s.text
	s.rev = step.Rev
	s.text = text
	changes, author := step.Changes, step.Author
	s.appendLog(step)
	if author.Kind == KindPerson {
		var agent User
		if kept != nil && kept.Author.Kind == KindAgent {
			agent = kept.Author
		}
		if last := len(s.authorMarks) - 1; last >= 0 && s.authorMarks[last].User == author && s.authorMarks[last].Agent == agent && s.authorMarks[last].To == s.rev-1 {
			s.authorMarks[last].To = s.rev
		} else {
			s.authorMarks = append(s.authorMarks, AuthorMark{From: s.rev, To: s.rev, User: author, Agent: agent})
			if len(s.authorMarks) > maxAuthorMarks {
				// Preserve a one-off writer or keeper even in long editing sessions.
				first := make(map[[2]string]int)
				drop := 0
				for i, m := range s.authorMarks {
					key := [2]string{m.User.ID, m.Agent.ID}
					if previous, ok := first[key]; ok {
						drop = previous
						break
					}
					first[key] = i
				}
				s.authorMarks = slices.Delete(s.authorMarks, drop, drop+1)
			}
		}
	}
	if author != DiskUser {
		s.addDiskPending(changes)
	}
	s.stepSeq = s.emit(EventSteps, func(seq int) any {
		return StepsEvent{Epoch: s.epoch, Seq: seq, Steps: []Step{step}}
	})
	for _, suggestion := range s.suggestions {
		if suggestion == kept || (suggestion.Status != SuggestionOpen && suggestion.Status != SuggestionOutdated) {
			continue
		}
		touched := changes.touchesInside(suggestion.From, suggestion.To)
		suggestion.From, suggestion.To = mapRange(changes, suggestion.From, suggestion.To)
		if touched && suggestion.Status == SuggestionOpen {
			suggestion.Status = SuggestionOutdated
			s.emitSuggestion(EventSuggestionUpdate, suggestion)
		}
	}
	s.mapComments(before, step)
}

// appendLog adds a step to the capped step log.
func (s *Session) appendLog(step Step) {
	size := jsonSize(step)
	s.log = append(s.log, step)
	s.logSizes = append(s.logSizes, size)
	s.logBytes += size
	for len(s.log) > MaxLogSteps || s.logBytes > MaxLogBytes {
		s.logBytes -= s.logSizes[0]
		s.log, s.logSizes = s.log[1:], s.logSizes[1:]
	}
}

// journalStep keeps a step before it is accepted, keeping the state first when the journal has none
// or an older state change was not kept. It refuses the step when the journal cannot keep it.
func (s *Session) journalStep(step Step) error {
	if s.journal == nil {
		return nil
	}
	if !s.kept || s.keptStale {
		if s.saveState() != nil {
			return storeUnavailable()
		}
	}
	if s.journal.AppendStep(step) != nil {
		return storeUnavailable()
	}
	return nil
}

// afterStep keeps the state once enough steps followed the last kept one.
func (s *Session) afterStep() {
	if s.journal != nil && s.rev-s.keptRev >= stateEvery {
		_ = s.saveState()
	}
}

// saveState keeps the whole state. On failure the state is kept again before the next step.
func (s *Session) saveState() error {
	if s.journal == nil {
		return nil
	}
	if err := s.journal.SaveState(s.keptState()); err != nil {
		s.keptStale = true
		return err
	}
	s.kept, s.keptRev, s.keptStale = true, s.rev, false
	return nil
}

func (s *Session) keptState() Kept {
	kept := Kept{
		Epoch:       s.epoch,
		Rev:         s.rev,
		Seq:         s.seq,
		Text:        s.text,
		SavedRev:    s.savedRev,
		DiskText:    s.diskText,
		Saved:       slices.Clone(s.saved),
		Tried:       slices.Clone(s.tried),
		AuthorMarks: slices.Clone(s.authorMarks),
		Suggestions: []Suggestion{},
		Comments:    s.commentAnchors(),
	}
	decided := 0
	for i := len(s.suggestions) - 1; i >= 0; i-- {
		suggestion := s.suggestions[i]
		if suggestion.Status == SuggestionKept || suggestion.Status == SuggestionDropped {
			if decided >= maxKeptDecided {
				continue
			}
			decided++
		}
		kept.Suggestions = append(kept.Suggestions, *suggestion)
	}
	slices.Reverse(kept.Suggestions)
	return kept
}

// Restore resumes a session from a kept state and the steps kept with it: steps up to the state's
// revision fill the step log and later ones are replayed onto the state. It keeps the epoch, since a
// step is kept before it is accepted, and moves seq far past the kept one, since durable events are
// not kept: every stream that reconnects resyncs. opts.Epoch and opts.Text are ignored.
func Restore(opts Options, state Kept, steps []Step) (*Session, error) {
	opts.Epoch, opts.Text = state.Epoch, state.Text
	s := newSession(opts)
	if state.Epoch == "" || state.Rev < 0 || state.SavedRev < 0 || state.SavedRev > state.Rev {
		return nil, fmt.Errorf("%w: kept state", ErrInvalidChanges)
	}
	s.rev, s.savedRev, s.diskText = state.Rev, state.SavedRev, state.DiskText
	if len(state.Saved) > 0 {
		s.saved = slices.Clone(state.Saved)
	}
	s.tried = slices.Clone(state.Tried)
	s.authorMarks = slices.Clone(state.AuthorMarks)
	for _, suggestion := range state.Suggestions {
		suggestion := suggestion
		s.suggestions = append(s.suggestions, &suggestion)
	}
	steps = slices.Clone(steps)
	slices.SortFunc(steps, func(a, b Step) int { return a.Rev - b.Rev })
	split := slices.IndexFunc(steps, func(step Step) bool { return step.Rev > state.Rev })
	if split < 0 {
		split = len(steps)
	}
	// The log is the run of steps that ends at the state's revision without a gap.
	before := steps[:split]
	start := len(before)
	for start > 0 && before[start-1].Rev == state.Rev-(len(before)-start) {
		start--
	}
	for _, step := range before[start:] {
		s.appendLog(step)
	}
	later := s.loadComments(opts.Comments, true, state.Comments)
	for _, comments := range later {
		s.waiting = append(s.waiting, comments...)
	}
	for _, step := range steps[split:] {
		if step.Rev != s.rev+1 {
			return nil, fmt.Errorf("%w: kept steps have a gap", ErrInvalidChanges)
		}
		text, err := step.Changes.Apply(s.text)
		if err != nil {
			return nil, err
		}
		s.replayStep(text, step)
		for _, c := range later[s.rev] {
			c.checkRange(utf16Len(s.text))
			s.waiting = slices.DeleteFunc(s.waiting, func(waiting *comment) bool { return waiting == c })
		}
	}
	for _, c := range s.waiting {
		c.wire.Detached = true
	}
	s.waiting = nil
	// The changes since the text on disk, as one change.
	s.joinDiskPending()
	s.events, s.eventSizes, s.eventBytes = nil, nil, 0
	s.seq = state.Seq + restoreSeqGap
	s.stepSeq = s.seq
	s.kept, s.keptRev = true, state.Rev
	return s, nil
}

// replayStep applies a kept step again. A step that kept a suggestion keeps it again, as decided by
// the step's author.
func (s *Session) replayStep(text string, step Step) {
	index := slices.IndexFunc(s.suggestions, func(suggestion *Suggestion) bool {
		return step.SuggestionID != "" && suggestion.ID == step.SuggestionID && suggestion.Status == SuggestionOpen
	})
	if index < 0 {
		s.applyStep(text, step, nil)
		return
	}
	suggestion := s.suggestions[index]
	s.applyStep(text, step, suggestion)
	suggestion.To = suggestion.From + utf16Len(suggestion.Insert)
	decider := step.Author
	suggestion.Status, suggestion.DecidedBy, suggestion.DecidedAt = SuggestionKept, &decider, step.At
}

func storeUnavailable() *Error {
	return newError(CodeNotebookUnavailable, "The page's changes cannot be kept right now; try again.")
}

// mapRange maps a suggestion range as the contract says: from with assoc 1 and to with assoc -1,
// both with assoc 1 when the range is empty, so text typed at either edge stays outside.
func mapRange(changes ChangeSet, from, to int) (int, int) {
	if from == to {
		pos := changes.MapPos(from, 1)
		return pos, pos
	}
	newFrom, newTo := changes.MapPos(from, 1), changes.MapPos(to, -1)
	return newFrom, max(newFrom, newTo)
}

func (s *Session) timestamp() string { return s.clock.Now().UTC().Format(time.RFC3339) }

// emit records a durable event under the next seq and sends it to every subscriber.
func (s *Session) emit(eventType string, data func(seq int) any) int {
	s.seq++
	event := Event{Type: eventType, Epoch: s.epoch, Seq: s.seq, Data: data(s.seq)}
	size := jsonSize(event.Data)
	s.events = append(s.events, event)
	s.eventSizes = append(s.eventSizes, size)
	s.eventBytes += size
	for len(s.events) > MaxLogSteps || s.eventBytes > MaxLogBytes {
		s.eventBytes -= s.eventSizes[0]
		s.events, s.eventSizes = s.events[1:], s.eventSizes[1:]
	}
	s.broadcast(event, "")
	return s.seq
}

func (s *Session) emitSuggestion(eventType string, suggestion *Suggestion) int {
	copied := *suggestion
	return s.emit(eventType, func(seq int) any { return SuggestionEvent{Seq: seq, Rev: s.rev, Suggestion: copied} })
}

// broadcast sends an event to every subscriber except those of the client skip.
func (s *Session) broadcast(event Event, skip string) {
	for sub := range s.subscribers {
		if skip != "" && sub.clientID == skip {
			continue
		}
		if !sub.push(event) {
			delete(s.subscribers, sub)
		}
	}
}

func jsonSize(value any) int {
	data, _ := json.Marshal(value)
	return len(data)
}

func hashText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func copyParticipant(p Participant) Participant {
	if p.Cursor != nil {
		cursor := *p.Cursor
		p.Cursor = &cursor
	}
	return p
}

// Presence records a client's cursor and fans it out to the others, at most once per 100 ms per
// client: updates inside the window are folded into one sent when it ends.
func (s *Session) Presence(req PresenceRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Epoch != s.epoch {
		return revError(CodeEpochChanged, "The page's session restarted; open it again.", s.epoch, s.rev)
	}
	c := s.client(req.ClientID)
	if c == nil {
		return newError(CodeNotFound, "Unknown client.")
	}
	c.participant.Cursor = nil
	if req.Cursor != nil {
		cursor := *req.Cursor
		c.participant.Cursor = &cursor
	}
	now := s.clock.Now()
	if elapsed := now.Sub(c.lastFanout); elapsed >= presenceFanoutInterval {
		s.sendPresence(c, now)
		return nil
	}
	c.pending = true
	if !c.timerArmed {
		c.timerArmed = true
		id := c.participant.ClientID
		s.clock.AfterFunc(presenceFanoutInterval-now.Sub(c.lastFanout), func() { s.flushPresence(id) })
	}
	return nil
}

func (s *Session) flushPresence(clientID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.client(clientID)
	if c == nil {
		return
	}
	c.timerArmed = false
	if c.pending {
		s.sendPresence(c, s.clock.Now())
	}
}

func (s *Session) sendPresence(c *client, now time.Time) {
	c.pending = false
	c.lastFanout = now
	participant := copyParticipant(c.participant)
	s.broadcast(Event{Type: EventPresence, Epoch: s.epoch, Data: PresenceEvent{ClientID: participant.ClientID, Cursor: participant.Cursor}}, c.participant.ClientID)
}

// Subscribe opens a client's event stream from fromSeq. It first replays the durable events after
// fromSeq, then one participant.join per participant, then live events. When the epoch differs or
// the events after fromSeq have left the log, the subscription holds one resync event and ends.
func (s *Session) Subscribe(clientID, epoch string, fromSeq int) (*Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.client(clientID)
	if c == nil {
		return nil, newError(CodeNotFound, "Unknown client.")
	}
	c.streamed = true
	sub := &Subscription{session: s, clientID: clientID, userID: c.participant.User.ID, notify: make(chan struct{}, 1)}
	reason := ""
	switch {
	case epoch != s.epoch:
		reason = ResyncEpochChanged
	case fromSeq < s.seq-len(s.events) || fromSeq > s.seq:
		reason = ResyncLogTrimmed
	}
	if reason != "" {
		sub.finish(&Event{Type: EventResync, Epoch: s.epoch, Data: ResyncEvent{Reason: reason, Epoch: s.epoch}})
		return sub, nil
	}
	sub.queue = append(sub.queue, s.events[len(s.events)-(s.seq-fromSeq):]...)
	for _, other := range s.clients {
		sub.queue = append(sub.queue, Event{Type: EventParticipantJoin, Epoch: s.epoch, Data: ParticipantJoinEvent{Participant: copyParticipant(other.participant)}})
	}
	sub.backlog = len(sub.queue)
	sub.notify <- struct{}{}
	s.subscribers[sub] = struct{}{}
	return sub, nil
}

// Subscription is one client's event stream. A subscriber that falls more than 1024 live events
// behind gets a resync (too_slow) and the subscription ends; the replay and joins it starts with do
// not count.
type Subscription struct {
	session  *Session
	clientID string
	userID   string

	mu    sync.Mutex
	queue []Event
	// backlog is how many events at the head of queue are still from the replay and joins.
	backlog int
	done    bool
	notify  chan struct{}
}

// push queues an event; it reports false when the subscription has ended.
func (sub *Subscription) push(event Event) bool {
	sub.mu.Lock()
	if sub.done {
		sub.mu.Unlock()
		return false
	}
	if len(sub.queue)-sub.backlog >= maxPendingEvents {
		sub.mu.Unlock()
		sub.finish(&Event{Type: EventResync, Epoch: event.Epoch, Data: ResyncEvent{Reason: ResyncTooSlow, Epoch: event.Epoch}})
		return false
	}
	sub.queue = append(sub.queue, event)
	sub.mu.Unlock()
	sub.wake()
	return true
}

// finish ends the subscription; a last event replaces anything still queued.
func (sub *Subscription) finish(last *Event) {
	sub.mu.Lock()
	if !sub.done {
		sub.done = true
		if last != nil {
			sub.queue, sub.backlog = []Event{*last}, 0
		}
	}
	sub.mu.Unlock()
	sub.wake()
}

func (sub *Subscription) wake() {
	select {
	case sub.notify <- struct{}{}:
	default:
	}
}

// Next waits for the next event. It returns false when the subscription has ended and every
// queued event was read, or when done is closed.
func (sub *Subscription) Next(done <-chan struct{}) (Event, bool) {
	for {
		sub.mu.Lock()
		if len(sub.queue) > 0 {
			event := sub.queue[0]
			sub.queue = sub.queue[1:]
			sub.backlog = max(0, sub.backlog-1)
			sub.mu.Unlock()
			return event.forUser(sub.userID), true
		}
		ended := sub.done
		sub.mu.Unlock()
		if ended {
			return Event{}, false
		}
		select {
		case <-sub.notify:
		case <-done:
			return Event{}, false
		}
	}
}

// Close ends the subscription without removing the client from the page.
func (sub *Subscription) Close() {
	sub.session.mu.Lock()
	delete(sub.session.subscribers, sub)
	sub.session.mu.Unlock()
	sub.finish(nil)
}

// SuggestionsOf returns what one delegation added to the page already, also what people decided about since.
func (s *Session) SuggestionsOf(delegationID string) []Suggestion {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found []Suggestion
	for _, suggestion := range s.suggestions {
		if suggestion.DelegationID == delegationID {
			found = append(found, *suggestion)
		}
	}
	return found
}

// AddSuggestions adds an agent's result as suggestions. Positions are at rev and are mapped to the
// current revision; one whose range was edited since is added as outdated. A result that would
// pass MaxOpenSuggestions is refused with ErrTooManySuggestions and nothing is added.
func (s *Session) AddSuggestions(author User, delegationID string, rev int, inputs []SuggestionInput) ([]Suggestion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rev > s.rev || rev < 0 {
		return nil, newError(CodeInvalidChanges, "rev is not a revision of this page.")
	}
	if rev < s.logBase() {
		return nil, revError(CodeResyncRequired, "The page moved on too far for this result.", s.epoch, s.rev)
	}
	if s.openSuggestions()+len(inputs) > MaxOpenSuggestions {
		return nil, ErrTooManySuggestions
	}
	steps := s.log[rev-s.logBase():]
	length := utf16Len(s.text)
	if len(steps) > 0 {
		length = steps[0].Changes.Length()
	}
	changes := make([]ChangeSet, 0, len(steps))
	for _, step := range steps {
		changes = append(changes, step.Changes)
	}
	return s.addSuggestions(author, delegationID, length, changes, inputs)
}

// addSuggestions adds inputs given in a document of length units, mapped through changes to the
// current text. The caller holds s.mu and has checked the open suggestion limit.
func (s *Session) addSuggestions(author User, delegationID string, length int, changes []ChangeSet, inputs []SuggestionInput) ([]Suggestion, error) {
	doc := utf16.Encode([]rune(s.text))
	created := make([]*Suggestion, 0, len(inputs))
	for _, input := range inputs {
		if input.From < 0 || input.From > input.To || input.To > length {
			return nil, newError(CodeInvalidChanges, "A suggestion range is outside the page.")
		}
		suggestion := &Suggestion{Author: author, DelegationID: delegationID, From: input.From, To: input.To, Insert: input.Insert, Status: SuggestionOpen}
		for _, change := range changes {
			if change.touchesInside(suggestion.From, suggestion.To) {
				suggestion.Status = SuggestionOutdated
			}
			suggestion.From, suggestion.To = mapRange(change, suggestion.From, suggestion.To)
		}
		if splitsPair(doc, suggestion.From) || splitsPair(doc, suggestion.To) {
			return nil, newError(CodeInvalidChanges, "A suggestion boundary splits a surrogate pair.")
		}
		suggestion.Deleted = string(utf16.Decode(doc[suggestion.From:suggestion.To]))
		created = append(created, suggestion)
	}
	now := s.timestamp()
	for _, suggestion := range created {
		suggestion.ID = "s-" + s.newID()
		suggestion.CreatedRev = s.rev
		suggestion.CreatedAt = now
		s.suggestions = append(s.suggestions, suggestion)
	}
	if s.journal != nil && len(created) > 0 && s.saveState() != nil {
		s.suggestions = s.suggestions[:len(s.suggestions)-len(created)]
		return nil, storeUnavailable()
	}
	out := make([]Suggestion, 0, len(created))
	for _, suggestion := range created {
		s.emitSuggestion(EventSuggestionCreate, suggestion)
		out = append(out, *suggestion)
	}
	return out, nil
}

func utf16Len(text string) int {
	n := 0
	for _, r := range text {
		n += utf16.RuneLen(r)
	}
	return n
}

// Keep applies one suggestion as a step authored by the client's person.
func (s *Session) Keep(epoch, clientID, id string) (SuggestionDecisionResponse, error) {
	return s.decide(epoch, clientID, []string{id}, true, false)
}

// Drop drops one suggestion.
func (s *Session) Drop(epoch, clientID, id string) (SuggestionDecisionResponse, error) {
	return s.decide(epoch, clientID, []string{id}, false, false)
}

// KeepAll keeps the listed suggestions in order, skipping any that are decided or outdated. It is
// all or nothing: when one keep would fail, for example past MaxPageBytes, none is kept.
func (s *Session) KeepAll(epoch, clientID string, ids []string) (SuggestionDecisionResponse, error) {
	return s.decide(epoch, clientID, ids, true, true)
}

// DropAll drops the listed suggestions, skipping any that are decided or outdated.
func (s *Session) DropAll(epoch, clientID string, ids []string) (SuggestionDecisionResponse, error) {
	return s.decide(epoch, clientID, ids, false, true)
}

func (s *Session) decide(epoch, clientID string, ids []string, keep, batch bool) (SuggestionDecisionResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.editor(epoch, clientID)
	if err != nil {
		return SuggestionDecisionResponse{}, err
	}
	if len(ids) > MaxBatchIDs {
		return SuggestionDecisionResponse{}, newError(CodeInvalidRequest, "List at most 500 suggestions.")
	}
	var targets []*Suggestion
	for _, id := range ids {
		index := slices.IndexFunc(s.suggestions, func(suggestion *Suggestion) bool { return suggestion.ID == id })
		if index < 0 {
			return SuggestionDecisionResponse{}, newError(CodeNotFound, "Unknown suggestion.")
		}
		if !slices.Contains(targets, s.suggestions[index]) {
			targets = append(targets, s.suggestions[index])
		}
	}
	want := SuggestionDropped
	if keep {
		want = SuggestionKept
	}
	if !batch {
		switch status := targets[0].Status; {
		case status == want:
			return SuggestionDecisionResponse{Rev: s.rev, Seq: s.seq, Suggestions: []Suggestion{*targets[0]}}, nil
		case keep && status == SuggestionOutdated:
			return SuggestionDecisionResponse{}, newError(CodeSuggestionOutdated, "The text under this suggestion changed; it can only be dropped.")
		case status == SuggestionKept || status == SuggestionDropped:
			return SuggestionDecisionResponse{}, newError(CodeSuggestionResolved, "This suggestion was already decided.")
		}
	}
	if keep {
		if err := s.checkKeeps(targets); err != nil {
			return SuggestionDecisionResponse{}, err
		}
	}
	user := c.participant.User
	if keep {
		// A keep is a step, kept before it is accepted, and a restored session replays it as a keep;
		// the state after the keeps is kept for the rest.
		defer func() { _ = s.saveState() }()
	}
	var dropped []Suggestion
	for _, suggestion := range targets {
		decided := suggestion.Status == SuggestionKept || suggestion.Status == SuggestionDropped
		if decided || suggestion.Status == SuggestionOutdated && (keep || batch) {
			continue
		}
		if keep {
			if err := s.keepOne(c, suggestion); err != nil {
				return SuggestionDecisionResponse{}, err
			}
		} else {
			dropped = append(dropped, *suggestion)
		}
		suggestion.Status = want
		decider := user
		suggestion.DecidedBy = &decider
		suggestion.DecidedAt = s.timestamp()
		if keep {
			s.emitSuggestion(EventSuggestionResolve, suggestion)
		}
	}
	if !keep && len(dropped) > 0 {
		// A drop has no step: it is refused, and undone, when its state cannot be kept.
		if s.saveState() != nil {
			for _, before := range dropped {
				for _, suggestion := range targets {
					if suggestion.ID == before.ID {
						*suggestion = before
					}
				}
			}
			return SuggestionDecisionResponse{}, storeUnavailable()
		}
		for _, suggestion := range targets {
			if slices.ContainsFunc(dropped, func(before Suggestion) bool { return before.ID == suggestion.ID }) {
				s.emitSuggestion(EventSuggestionResolve, suggestion)
			}
		}
	}
	out := make([]Suggestion, 0, len(targets))
	for _, suggestion := range targets {
		out = append(out, *suggestion)
	}
	return SuggestionDecisionResponse{Rev: s.rev, Seq: s.seq, Suggestions: out}, nil
}

// checkKeeps runs the keeps of targets on a copy, as decide would, so a batch that would fail
// partway is refused before anything is kept.
func (s *Session) checkKeeps(targets []*Suggestion) error {
	type span struct {
		from, to int
		skip     bool
	}
	spans := make([]span, len(targets))
	for i, suggestion := range targets {
		spans[i] = span{from: suggestion.From, to: suggestion.To, skip: suggestion.Status != SuggestionOpen}
	}
	text := s.text
	for i, suggestion := range targets {
		if spans[i].skip {
			continue
		}
		changes, next, err := keepChange(text, spans[i].from, spans[i].to, suggestion.Insert)
		if err != nil {
			return err
		}
		text = next
		for j := i + 1; j < len(spans); j++ {
			if !spans[j].skip {
				spans[j].skip = changes.touchesInside(spans[j].from, spans[j].to)
				spans[j].from, spans[j].to = mapRange(changes, spans[j].from, spans[j].to)
			}
		}
	}
	return nil
}

// keepChange returns the change that replaces from..to in text with insert, and the text after it.
func keepChange(text string, from, to int, insert string) (ChangeSet, string, error) {
	length := utf16Len(text)
	changes := ChangeSet{}
	if from > 0 {
		changes = append(changes, ChangeSection{Keep: from})
	}
	replace := ChangeSection{Delete: to - from, Replace: true}
	if insert != "" {
		replace.Insert = strings.Split(insert, "\n")
	}
	changes = append(changes, replace)
	if to < length {
		changes = append(changes, ChangeSection{Keep: length - to})
	}
	next, err := changes.Apply(text)
	if err != nil {
		return nil, "", newError(CodeInvalidChanges, err.Error())
	}
	if len(next) > MaxPageBytes {
		return nil, "", newError(CodePageTooLarge, "The page would grow past 256 KiB.")
	}
	return changes, next, nil
}

func (s *Session) keepOne(c *client, suggestion *Suggestion) error {
	changes, text, err := keepChange(s.text, suggestion.From, suggestion.To, suggestion.Insert)
	if err != nil {
		return err
	}
	step := Step{Rev: s.rev + 1, ClientID: c.participant.ClientID, StepID: "keep-" + s.newID(), Author: c.participant.User, Changes: changes, SuggestionID: suggestion.ID, At: s.timestamp()}
	if err := s.journalStep(step); err != nil {
		return err
	}
	s.applyStep(text, step, suggestion)
	suggestion.To = suggestion.From + utf16Len(suggestion.Insert)
	s.afterStep()
	return nil
}

// ImportDisk applies text found on disk that the session did not write. The change since the text
// last known on disk is mapped over the steps accepted since and applied as a step authored by
// DiskUser. It reports false when the text on disk adds nothing. A file that holds the session's text
// is that text saved, not a change: for example when the API stopped after writing the page but
// before it kept the save. The same goes for the text of a save that was tried earlier.
func (s *Session) ImportDisk(text string) (Step, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if text == s.text {
		if s.diskText != text || s.savedRev != s.rev {
			s.markSaved(s.rev, text, false, "")
		}
		return Step{}, false, nil
	}
	// Taken as a change, a save that reached the disk unnoticed would add its text a second time.
	hash := hashText(text)
	for _, tried := range s.tried {
		if tried.Hash == hash {
			s.markSaved(tried.Rev, text, false, "")
			return Step{}, false, nil
		}
	}
	changes := Diff(s.diskText, text)
	pending := make([]ChangeSet, 0, len(s.diskPending))
	for _, step := range s.diskPending {
		rebased, err := step.Map(changes, true)
		if err != nil {
			return Step{}, false, err
		}
		if changes, err = changes.Map(step, false); err != nil {
			return Step{}, false, err
		}
		pending = append(pending, rebased)
	}
	next, err := changes.Apply(s.text)
	if err != nil {
		return Step{}, false, newError(CodeInvalidChanges, err.Error())
	}
	if len(next) > MaxPageBytes {
		return Step{}, false, newError(CodePageTooLarge, "The page on disk is larger than 256 KiB.")
	}
	var step Step
	if !changes.Empty() {
		step = Step{Rev: s.rev + 1, ClientID: DiskUser.ID, StepID: "disk-" + s.newID(), Author: DiskUser, Changes: changes, At: s.timestamp()}
		if err := s.journalStep(step); err != nil {
			return Step{}, false, err
		}
	}
	// Accepted: the file holds text and still lacks the session's changes, rebased onto it.
	s.diskText, s.diskPending, s.diskPendingBytes, s.tried = text, pending, 0, nil
	for _, change := range pending {
		s.diskPendingBytes += jsonSize(change)
	}
	if !changes.Empty() {
		s.applyStep(next, step, nil)
	}
	// The text on disk is kept at once: a restored session takes the changes since it from it.
	_ = s.saveState()
	return step, !changes.Empty(), nil
}

// TrySave records that the text at rev is about to be written to disk. The answer can be lost, or the API can stop
// before it comes; ImportDisk then knows the text it finds. Call refused when the save certainly wrote nothing.
func (s *Session) TrySave(rev int, hash string) (refused func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tried) > 0 && s.tried[len(s.tried)-1].Rev == rev {
		return func() {} // The earlier try at this revision may have written it.
	}
	s.tried = append(s.tried, SavedText{Rev: rev, Hash: hash})
	if len(s.tried) > maxTriedTexts {
		s.tried = s.tried[1:]
	}
	_ = s.saveState()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.tried = slices.DeleteFunc(s.tried, func(tried SavedText) bool { return tried.Rev == rev })
		_ = s.saveState()
	}
}

// addDiskPending records a change that s.text has and the file on disk does not have yet.
func (s *Session) addDiskPending(changes ChangeSet) {
	s.diskPending = append(s.diskPending, changes)
	s.diskPendingBytes += jsonSize(changes)
	if len(s.diskPending) > MaxLogSteps || s.diskPendingBytes > MaxLogBytes {
		s.joinDiskPending()
	}
}

// joinDiskPending keeps everything the file on disk does not have yet as one change.
func (s *Session) joinDiskPending() {
	s.diskPending, s.diskPendingBytes = nil, 0
	if s.diskText != s.text {
		s.diskPending = []ChangeSet{Diff(s.diskText, s.text)}
		s.diskPendingBytes = jsonSize(s.diskPending[0])
	}
}

// MarkSaved records that the text at rev was written to disk, and committed when committed is
// true, then sends a saved event. The caller owns that text is the session's text at rev; the
// session does not check it.
func (s *Session) MarkSaved(rev int, text string, committed bool, commit string) (SavedEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rev > s.rev || rev < s.savedRev {
		return SavedEvent{}, newError(CodeInvalidRequest, "rev is not after the last save.")
	}
	return s.markSaved(rev, text, committed, commit), nil
}

// markSaved is MarkSaved once rev is checked. The caller holds the session's lock.
func (s *Session) markSaved(rev int, text string, committed bool, commit string) SavedEvent {
	s.savedRev = rev
	s.diskText, s.tried = text, nil
	if rev >= s.logBase() {
		s.diskPending, s.diskPendingBytes = nil, 0
		for _, step := range s.log[rev-s.logBase():] {
			s.diskPending = append(s.diskPending, step.Changes)
			s.diskPendingBytes += jsonSize(step.Changes)
		}
	} else {
		s.joinDiskPending()
	}
	if committed {
		s.authorMarks = slices.DeleteFunc(s.authorMarks, func(mark AuthorMark) bool { return mark.To <= rev })
		if len(s.authorMarks) > 0 && s.authorMarks[0].From <= rev {
			s.authorMarks[0].From = rev + 1
		}
	} else {
		commit = ""
	}
	s.saved = append(s.saved, SavedText{Rev: rev, Hash: hashText(text)})
	if len(s.saved) > maxSavedTexts {
		s.saved = s.saved[1:]
	}
	var saved SavedEvent
	s.emit(EventSaved, func(seq int) any {
		saved = SavedEvent{Seq: seq, Rev: rev, Hash: hashText(text), Committed: committed, Commit: commit, At: s.timestamp()}
		return saved
	})
	_ = s.saveState()
	return saved
}

// SavedRev returns the latest revision at which the page on disk held the text with hash.
func (s *Session) SavedRev(hash string) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.saved) - 1; i >= 0; i-- {
		if s.saved[i].Hash == hash {
			return s.saved[i].Rev, true
		}
	}
	return 0, false
}

// DiskHash is the hash of the text last known on disk.
func (s *Session) DiskHash() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return hashText(s.diskText)
}

// Contributors returns the distinct writers and kept agent/person pairs in a save snapshot.
func (s *Session) Contributors(rev int) []AuthorMark {
	s.mu.Lock()
	defer s.mu.Unlock()
	var marks []AuthorMark
	seen := make(map[[2]string]bool)
	for _, mark := range s.authorMarks {
		key := [2]string{mark.User.ID, mark.Agent.ID}
		if mark.From <= rev && mark.To > s.savedRev && !seen[key] {
			marks = append(marks, mark)
			seen[key] = true
		}
	}
	return marks
}
