package restapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// Live page limits and timings from docs/reference/live-editing.md. Live streams have their own
// cap, separate from the job event stream pool.
const (
	liveStreamConcurrency = 256
	liveStreamsPerPerson  = 16
	liveStreamLifetime    = livepage.StreamLifetimeSeconds * time.Second
	liveStreamPing        = 15 * time.Second
	// liveAccessReuse is how long live pages act on one read of the project access, so typing does not read the
	// store. Someone who lost access can type and read what others type for at most this long.
	liveAccessReuse = time.Second
	// liveCheckpointIdle is how long a page goes without steps before its checkpoint.
	liveCheckpointIdle = 60 * time.Second
	// liveTypingQuiet is how long nobody writes in a notebook before it moves to the database.
	liveTypingQuiet = 2 * time.Minute
	// liveLeaveAfter is how long a client may go without a stream before it leaves the page, so a
	// stream that ends at its lifetime can reconnect.
	liveLeaveAfter = livepage.StreamOpenTimeout
	// liveSaveAfterLast is how long after the last stream ends the page is saved, so its file and This
	// week have the text soon after everyone left. A stream that only reconnects is back by then.
	liveSaveAfterLast = time.Second
	// liveDropAfter is how long a session with no participants and nothing unsaved is kept.
	liveDropAfter = 30 * time.Second

	maxLiveStepsBodyBytes = 128 << 10
	maxLiveBodyBytes      = 64 << 10
	// maxLiveAnswers caps the remembered answers of one page's decisions and saves.
	maxLiveAnswers = 1000

	pageLiveMessage = "This page is open for live editing."
)

var liveIdempotencyKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// systemLiveClock is the clock live sessions use outside tests.
type systemLiveClock struct{}

func (systemLiveClock) Now() time.Time                      { return time.Now() }
func (systemLiveClock) AfterFunc(d time.Duration, f func()) { time.AfterFunc(d, f) }

// livePages holds the live sessions of this API process, one per notebook page. One API process owns
// each page's session; several API replicas behind one page is a documented limit.
type livePages struct {
	clock livepage.Clock
	// process is a random value of this process.
	process string
	// store keeps each page's state and the delegations, so an API restart resumes them. It is the
	// server's job store; nil keeps nothing.
	store restjobs.LivePageStore
	// canEdit reports whether a principal may change a page. Today every principal that reaches a
	// notebook route may PUT its pages, so it always may; tests replace it to check read-only callers.
	canEdit func(principal string) bool
	slots   *streamSlots
	// access is the read of the project access that typing and open streams share; tests shorten its reuse.
	access recentAccess
	// ping and lifetime time a stream; tests shorten them.
	ping     time.Duration
	lifetime time.Duration
	// delegationPoll is how often a delegation's job is read; tests shorten it.
	delegationPoll time.Duration
	delegations    *liveDelegations

	mu       sync.Mutex
	sessions map[string]*liveSession

	// Path-only callers (delegations and agent suggestions) still require a Worker.
	refuse func(ctx context.Context, notebook string) error
}

func newLivePages(clock livepage.Clock) *livePages {
	return &livePages{
		clock:          clock,
		process:        newLiveEpoch(),
		canEdit:        func(string) bool { return true },
		slots:          newStreamSlots(),
		access:         recentAccess{reuse: liveAccessReuse},
		ping:           liveStreamPing,
		lifetime:       liveStreamLifetime,
		delegationPoll: time.Second,
		delegations:    newLiveDelegations(),
		sessions:       map[string]*liveSession{},
	}
}

// liveSession is one page's session with what the API keeps beside it.
type liveSession struct {
	notebook, page string
	session        *livepage.Session

	mu sync.Mutex
	// streams counts each client's open streams.
	streams map[string]int
	// stepGen counts accepted steps, so an idle checkpoint knows whether steps came after it was set.
	stepGen int
	// typed is when the last of them came.
	typed       time.Time
	answers     map[string]liveAnswer
	answerOrder []liveAnswerKey

	// saveMu serializes writes of the page: checkpoints and a plain PUT.
	saveMu sync.Mutex
	// diskHash is the hash of the text the session last read or saved. saveMu guards it.
	diskHash string
}

type liveAnswer struct {
	request [32]byte
	status  int
	body    []byte
}

type liveAnswerKey struct {
	key string
	at  time.Time
}

func liveKey(notebook, pagePath string) string { return notebook + "/" + pagePath }

// lookup returns the page's session, or nil when nobody has it open.
func (l *livePages) lookup(notebook, pagePath string) *liveSession {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sessions[liveKey(notebook, pagePath)]
}

// forget ends a session without touching what the store keeps of it.
func (l *livePages) forget(live *liveSession) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if key := liveKey(live.notebook, live.page); l.sessions[key] == live {
		delete(l.sessions, key)
	}
}

// open registers a client for user on the page, creating the session from the page on disk when there
// is none. A session stays for a while after everyone left; the page can have changed on disk since, so
// it is read again. While someone is on the page, a kept or restored result reaches it by refreshNotebook.
func (l *livePages) open(ctx context.Context, pages notebookPages, notebook, pagePath string, user livepage.User, canEdit bool) (*liveSession, livepage.Snapshot, error) {
	key := liveKey(notebook, pagePath)
	if live := l.lookup(notebook, pagePath); live != nil && !live.streaming() {
		live.refresh(ctx, pages)
	}
	for {
		live, err := l.ensure(ctx, pages, notebook, pagePath)
		if err != nil {
			return nil, livepage.Snapshot{}, err
		}
		// The session is opened under the lock that drops idle sessions, so a client never joins a
		// dropped one.
		l.mu.Lock()
		if l.sessions[key] == live {
			snapshot, err := live.session.Open(user, canEdit)
			l.mu.Unlock()
			return live, snapshot, err
		}
		l.mu.Unlock()
	}
}

// ensure returns the page's session, creating it when there is none: restored from the store when
// the store keeps the page, otherwise from the page on disk with a new epoch. A restored session
// imports a change made on disk since as a disk step. A new session lists the page's active
// delegations.
func (l *livePages) ensure(ctx context.Context, pages notebookPages, notebook, pagePath string) (*liveSession, error) {
	if l.refuse != nil && !strings.HasPrefix(pagePath, liveNotePrefix) {
		if err := l.refuse(ctx, notebook); err != nil {
			return nil, err
		}
	}
	if live := l.lookup(notebook, pagePath); live != nil {
		return live, nil
	}
	text, hash, err := readLivePage(ctx, pages, notebook, pagePath)
	if err != nil {
		return nil, err
	}
	session, err := l.newSession(notebook, pagePath, text)
	if err != nil {
		return nil, err
	}
	key := liveKey(notebook, pagePath)
	l.mu.Lock()
	live := l.sessions[key]
	if live != nil {
		l.mu.Unlock()
		return live, nil
	}
	live = &liveSession{
		notebook: notebook,
		page:     pagePath,
		session:  session,
		streams:  map[string]int{},
		answers:  map[string]liveAnswer{},
		diskHash: session.DiskHash(),
	}
	l.sessions[key] = live
	l.mu.Unlock()
	live.saveMu.Lock()
	if live.diskHash != textHash(text) {
		// Best effort: a change on disk that cannot be imported now is imported at the next save. Until then the
		// session keeps the older hash, so that save cannot replace the change.
		if _, _, err := session.ImportDisk(text); err == nil {
			live.diskHash = hash
		}
	}
	live.saveMu.Unlock()
	l.seedDelegations(live)
	return live, nil
}

// newSession starts a page's session: restored from the store when it keeps one, otherwise from text
// with a new epoch. A kept state that cannot be read starts over from text. A store that cannot be
// read refuses the page.
func (l *livePages) newSession(notebook, pagePath, text string) (*livepage.Session, error) {
	opts := livepage.Options{Epoch: newLiveEpoch(), Text: text, Clock: l.clock}
	if l.store == nil {
		return livepage.NewSession(opts), nil
	}
	opts.Journal = liveJournal{store: l.store, notebook: notebook, page: pagePath}
	kept, found, err := l.store.LoadLivePage(notebook, pagePath)
	if err != nil {
		return nil, liveError(livepage.CodeNotebookUnavailable, "Live pages cannot be read right now; try again.")
	}
	comments, err := l.keptComments(notebook, pagePath)
	if err != nil {
		return nil, liveError(livepage.CodeNotebookUnavailable, "The page's comments cannot be read right now; try again.")
	}
	opts.Comments = comments
	if found {
		if session, err := restoreLiveSession(opts, kept); err == nil {
			return session, nil
		}
	}
	return livepage.NewSession(opts), nil
}

func (l *livePages) keptComments(notebook, pagePath string) ([]livepage.KeptComment, error) {
	rows, err := l.store.ListLivePageComments(notebook, pagePath)
	if err != nil {
		return nil, err
	}
	comments := make([]livepage.KeptComment, 0, len(rows))
	for _, row := range rows {
		var comment livepage.KeptComment
		if err := json.Unmarshal(row, &comment); err != nil {
			return nil, err
		}
		comments = append(comments, comment)
	}
	return comments, nil
}

func restoreLiveSession(opts livepage.Options, kept restjobs.LivePage) (*livepage.Session, error) {
	var state livepage.Kept
	if err := json.Unmarshal(kept.State, &state); err != nil {
		return nil, err
	}
	steps := make([]livepage.Step, 0, len(kept.Steps))
	for _, data := range kept.Steps {
		var step livepage.Step
		if err := json.Unmarshal(data, &step); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return livepage.Restore(opts, state, steps)
}

// liveJournal keeps one page's session in the store.
type liveJournal struct {
	store          restjobs.LivePageStore
	notebook, page string
}

func (j liveJournal) AppendStep(step livepage.Step) error {
	data, err := json.Marshal(step)
	if err != nil {
		return err
	}
	return j.store.AppendLivePageStep(j.notebook, j.page, step.Rev, data)
}

func (j liveJournal) SaveState(state livepage.Kept) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return j.store.SaveLivePageState(j.notebook, j.page, state.Rev, data)
}

func (j liveJournal) SaveComment(comment livepage.KeptComment) error {
	data, err := json.Marshal(comment)
	if err != nil {
		return err
	}
	return j.store.SaveLivePageComment(j.notebook, j.page, comment.Comment.ID, data)
}

func (j liveJournal) DeleteComment(id string) error {
	return j.store.DeleteLivePageComment(j.notebook, j.page, id)
}

func newLiveEpoch() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(raw[:])
}

// refreshNotebook brings changes just made to a notebook's files into its open pages, so everyone on them sees
// the new text at once.
func (l *livePages) refreshNotebook(ctx context.Context, pages notebookPages, notebook string) {
	for _, live := range l.openPages(notebook) {
		live.refresh(ctx, pages)
	}
}

// typing reports whether somebody wrote in the notebook a moment ago. A page that is only open does not count.
func (l *livePages) typing(notebook string) bool {
	now := l.clock.Now()
	return slices.ContainsFunc(l.openPages(notebook), func(live *liveSession) bool {
		live.mu.Lock()
		defer live.mu.Unlock()
		return !live.typed.IsZero() && now.Sub(live.typed) < liveTypingQuiet
	})
}

func (l *livePages) openPages(notebook string) []*liveSession {
	l.mu.Lock()
	var open []*liveSession
	for _, live := range l.sessions {
		if live.notebook == notebook {
			open = append(open, live)
		}
	}
	l.mu.Unlock()
	return open
}

// saveOpenNotes stores what people typed in the open notes of a notebook in the database, before an agent gets its copy:
// their screen already calls those words saved. After a restart nobody may have opened such a note again. A note that cannot
// be saved now is handed out as it was stored last.
func (h *Handler) saveOpenNotes(ctx context.Context, notebook string) {
	ctx, cancel := context.WithTimeout(ctx, notebookWaitTimeout)
	defer cancel()
	unsaved, _ := h.notes.UnsavedNotes(ctx, notebook)
	for _, id := range unsaved {
		if live, err := h.live.ensure(ctx, h.pages, notebook, liveNotePrefix+id); err == nil {
			_, _ = h.checkpointLive(ctx, live, false)
			h.live.clock.AfterFunc(liveDropAfter, func() { h.dropLiveIfIdle(live) })
		}
	}
}

// readLivePage reads the page text and its hash through the page store.
func readLivePage(ctx context.Context, pages notebookPages, notebook, pagePath string) (string, string, error) {
	data, err := pages.Read(ctx, notebook, pagePath)
	if err != nil {
		return "", "", err
	}
	var answer struct {
		Page struct {
			Hash string `json:"hash"`
		} `json:"page"`
		Content *string `json:"content"`
	}
	if json.Unmarshal(data, &answer) != nil || answer.Content == nil {
		return "", "", errors.New("the page answer has no content")
	}
	hash := answer.Page.Hash
	if hash == "" {
		hash = textHash(*answer.Content)
	}
	return *answer.Content, hash, nil
}

func textHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// participant returns the client clientID on the page, when it exists.
func (live *liveSession) participant(clientID string) (livepage.Participant, bool) {
	for _, participant := range live.session.Participants() {
		if participant.ClientID == clientID {
			return participant, true
		}
	}
	return livepage.Participant{}, false
}

// ownClient reports false when clientID names another person's client. An unknown client is left to
// the session, which answers epoch_changed or not_found.
func (live *liveSession) ownClient(clientID, principal string) bool {
	participant, ok := live.participant(clientID)
	return !ok || participant.User.ID == principal
}

// callerClient picks the caller's client on the page for a decision that names none: one that may
// edit when there is one.
func (live *liveSession) callerClient(principal string) (string, bool) {
	found := ""
	for _, participant := range live.session.Participants() {
		if participant.User.ID != principal {
			continue
		}
		if participant.CanEdit {
			return participant.ClientID, true
		}
		if found == "" {
			found = participant.ClientID
		}
	}
	return found, found != ""
}

// answer returns the remembered answer for a person's key, pruning keys older than the contract's 15
// minutes.
func (live *liveSession) answer(key string, now time.Time) (liveAnswer, bool) {
	live.mu.Lock()
	defer live.mu.Unlock()
	drop := 0
	for drop < len(live.answerOrder) && now.Sub(live.answerOrder[drop].at) > livepage.IdempotencyTTL {
		delete(live.answers, live.answerOrder[drop].key)
		drop++
	}
	live.answerOrder = live.answerOrder[drop:]
	answer, ok := live.answers[key]
	return answer, ok
}

func (live *liveSession) remember(key string, answer liveAnswer, now time.Time) {
	live.mu.Lock()
	defer live.mu.Unlock()
	if _, ok := live.answers[key]; ok {
		return
	}
	live.answers[key] = answer
	live.answerOrder = append(live.answerOrder, liveAnswerKey{key: key, at: now})
	if len(live.answerOrder) > maxLiveAnswers {
		delete(live.answers, live.answerOrder[0].key)
		live.answerOrder = live.answerOrder[1:]
	}
}

// serveLive answers the live routes of one page.
func (h *Handler) serveLive(w http.ResponseWriter, r *http.Request, route notebookRoute, pagePath string, person viewer) {
	principal := person.caller.ID
	address := pagePath
	pagePath, err := h.livePageKey(r.Context(), route.name, address)
	// Existing editors may still journal steps. The switch carries them under the home lock.
	if errors.Is(err, errNotebookMoving) && route.live == "steps" && h.live.store != nil {
		pagePath, err = address, nil
	}
	if err != nil {
		writeLiveError(w, err)
		return
	}
	switch route.live {
	case "open":
		if pagePath != address {
			if _, err := h.carryLivePage(r.Context(), route.name, pagePath); err != nil {
				writeLiveError(w, err)
				return
			}
		}
		h.openLivePage(w, r, route.name, pagePath, route.file, principal)
		return
	case "events":
		h.streamLivePage(w, r, route.name, pagePath, address, person)
		return
	}
	live := h.live.lookup(route.name, pagePath)
	switch route.live {
	case "steps":
		h.postLiveStep(w, r, live, principal)
	case "presence":
		h.postLivePresence(w, r, live, principal)
	case "comment", "reply", "resolve", "reopen":
		h.postLiveComment(w, r, live, route, principal)
	case "delete-message":
		h.deleteLiveCommentMessage(w, live, route, principal)
	default:
		h.postLiveDecision(w, r, live, route, principal)
	}
}

func (h *Handler) openLivePage(w http.ResponseWriter, r *http.Request, notebook, pagePath, file, principal string) {
	user := livepage.User{ID: principal, Name: h.PersonName(principal), Kind: livepage.KindPerson}
	live, snapshot, err := h.live.open(r.Context(), h.pages, notebook, pagePath, user, h.live.canEdit(principal))
	if err != nil {
		writeLiveError(w, err)
		return
	}
	// A client that never streams is forgotten by the session; the page is dropped after that when
	// nobody else is on it.
	h.live.clock.AfterFunc(livepage.StreamOpenTimeout+liveDropAfter, func() { h.dropLiveIfIdle(live) })
	h.resumeSave(live)
	snapshot.AssetID = h.pageAssetID(notebook, file)
	if snapshot.Identity = h.pageIdentity(snapshot.AssetID); snapshot.Identity == "" {
		// A tab that opens the page again later could not tell whether it is still the same one.
		live.session.Leave(snapshot.You.ClientID)
		writeLiveError(w, liveError(livepage.CodeNotebookUnavailable, "The page cannot be opened right now. Try again."))
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

// pageIdentity says which page has this asset ID, in a form that no other page ever has. Numbers that do not last are
// given again after a restart, so this process is then a part of it. It is empty while that is not known.
func (h *Handler) pageIdentity(assetID string) string {
	store, ok := h.manager.(restjobs.AssetIDStore)
	if !ok || assetID == "" {
		return ""
	}
	if store.AssetNumbersLast() {
		return assetID
	}
	return h.live.process + "-" + assetID
}

func (h *Handler) postLiveStep(w http.ResponseWriter, r *http.Request, live *liveSession, principal string) {
	key, ok := liveIdempotencyKeyOf(w, r)
	if !ok {
		return
	}
	var request livepage.StepsRequest
	if _, ok := decodeLiveJSON(w, r, &request, maxLiveStepsBodyBytes, true); !ok {
		return
	}
	if request.StepID != key || request.Changes == nil {
		writeLiveError(w, liveError(livepage.CodeInvalidRequest, "Send the changes, with step_id equal to the Idempotency-Key."))
		return
	}
	if live == nil || !live.ownClient(request.ClientID, principal) {
		writeLiveError(w, liveError(livepage.CodeNotFound, "Unknown client."))
		return
	}
	response, err := live.session.Step(request)
	if err != nil {
		writeLiveError(w, err)
		return
	}
	h.stepAccepted(live)
	writeJSON(w, http.StatusOK, response)
}

func (h *Handler) postLivePresence(w http.ResponseWriter, r *http.Request, live *liveSession, principal string) {
	var request livepage.PresenceRequest
	if _, ok := decodeLiveJSON(w, r, &request, maxLiveBodyBytes, false); !ok {
		return
	}
	if live == nil || !live.ownClient(request.ClientID, principal) {
		writeLiveError(w, liveError(livepage.CodeNotFound, "Unknown client."))
		return
	}
	if err := live.session.Presence(request); err != nil {
		writeLiveError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// liveRequest is what one write asks for. The page's address is left out, so that a retry after a rename is the same one.
func liveRequest(route notebookRoute, body []byte) []byte {
	return append([]byte(strings.Join([]string{route.live, route.suggestion, route.comment}, "\n")+"\n"), body...)
}

// postLiveDecision answers save and the four suggestion decisions. A retry with the same
// Idempotency-Key and body gets the first answer.
func (h *Handler) postLiveDecision(w http.ResponseWriter, r *http.Request, live *liveSession, route notebookRoute, principal string) {
	key, ok := liveIdempotencyKeyOf(w, r)
	if !ok {
		return
	}
	var single livepage.SuggestionDecisionRequest
	var batch livepage.SuggestionBatchRequest
	var target any = &single
	if route.live == "keep-all" || route.live == "drop-all" {
		target = &batch
	}
	body, ok := decodeLiveJSON(w, r, target, maxLiveBodyBytes, false)
	if !ok {
		return
	}
	if live == nil {
		writeLiveError(w, liveError(livepage.CodeNotFound, "The page is not open."))
		return
	}
	now := h.live.clock.Now()
	answerKey := principal + "\x00" + key
	request := sha256.Sum256(liveRequest(route, body))
	if answer, ok := live.answer(answerKey, now); ok {
		if answer.request != request {
			writeLiveError(w, liveError(livepage.CodeIdempotencyConflict, "This key was used for a different request."))
			return
		}
		writeLiveAnswer(w, answer)
		return
	}
	var result any
	var err error
	if route.live == "save" {
		result, err = h.saveLive(r.Context(), live, single.Epoch, principal)
	} else {
		result, err = h.decideLive(live, route, single.Epoch, batch, principal)
	}
	if err != nil {
		writeLiveError(w, err)
		return
	}
	data, _ := json.Marshal(result)
	answer := liveAnswer{request: request, status: http.StatusOK, body: append(data, '\n')}
	live.remember(answerKey, answer, now)
	writeLiveAnswer(w, answer)
}

// postLiveComment answers a new page comment, a reply, a resolve and a reopen. A retry with the same
// Idempotency-Key and body changes nothing and gets the comment as it is now. The session remembers the
// keys and keeps them with the comment, so a retry after an API restart is known too.
func (h *Handler) postLiveComment(w http.ResponseWriter, r *http.Request, live *liveSession, route notebookRoute, principal string) {
	key, ok := liveIdempotencyKeyOf(w, r)
	if !ok {
		return
	}
	var create livepage.CommentRequest
	var reply livepage.CommentReplyRequest
	var target any = &struct{}{}
	status := http.StatusOK
	switch route.live {
	case "comment":
		target, status = &create, http.StatusCreated
	case "reply":
		target, status = &reply, http.StatusCreated
	}
	// Resolve and reopen carry nothing, so no body is as good as an empty object.
	var body []byte
	if status == http.StatusCreated || r.ContentLength != 0 {
		if body, ok = decodeLiveJSON(w, r, target, maxLiveBodyBytes, false); !ok {
			return
		}
	}
	clientID, err := h.commentClient(live, principal)
	if err != nil {
		writeLiveError(w, err)
		return
	}
	write := livepage.CommentWrite{Key: textHash(principal + "\x00" + key), Request: textHash(string(liveRequest(route, body)))}
	var comment livepage.PageComment
	switch route.live {
	case "comment":
		comment, err = live.session.CreateComment(clientID, create, write)
	case "reply":
		comment, err = live.session.ReplyComment(clientID, route.comment, reply.Body, write)
	default:
		comment, err = live.session.ResolveComment(clientID, route.comment, route.live == "resolve", write)
	}
	if err != nil {
		writeLiveError(w, err)
		return
	}
	writeJSON(w, status, comment)
}

func (h *Handler) deleteLiveCommentMessage(w http.ResponseWriter, live *liveSession, route notebookRoute, principal string) {
	clientID, err := h.commentClient(live, principal)
	if err == nil {
		err = live.session.DeleteCommentMessage(clientID, route.comment, route.message)
	}
	if err != nil {
		writeLiveError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// commentClient is the caller's client on the page, for a comment write. Whether the caller may edit is
// asked again, since it may have changed since the page was opened.
func (h *Handler) commentClient(live *liveSession, principal string) (string, error) {
	if !h.live.canEdit(principal) {
		return "", liveError(livepage.CodeReadOnly, "You may read this page but not edit it.")
	}
	if live == nil {
		return "", liveError(livepage.CodeNotFound, "The page is not open.")
	}
	clientID, ok := live.callerClient(principal)
	if !ok {
		return "", liveError(livepage.CodeNotFound, "Open the page first.")
	}
	return clientID, nil
}

func (h *Handler) decideLive(live *liveSession, route notebookRoute, epoch string, batch livepage.SuggestionBatchRequest, principal string) (livepage.SuggestionDecisionResponse, error) {
	clientID, ok := live.callerClient(principal)
	if !ok {
		if !h.live.canEdit(principal) {
			return livepage.SuggestionDecisionResponse{}, liveError(livepage.CodeReadOnly, "You may read this page but not edit it.")
		}
		return livepage.SuggestionDecisionResponse{}, liveError(livepage.CodeNotFound, "Open the page first.")
	}
	var response livepage.SuggestionDecisionResponse
	var err error
	switch route.live {
	case "keep":
		response, err = live.session.Keep(epoch, clientID, route.suggestion)
	case "drop":
		response, err = live.session.Drop(epoch, clientID, route.suggestion)
	case "keep-all":
		response, err = live.session.KeepAll(batch.Epoch, clientID, batch.IDs)
	case "drop-all":
		response, err = live.session.DropAll(batch.Epoch, clientID, batch.IDs)
	}
	if err == nil && (route.live == "keep" || route.live == "keep-all") {
		h.stepAccepted(live)
	}
	return response, err
}

func (h *Handler) saveLive(ctx context.Context, live *liveSession, epoch, principal string) (livepage.SaveResponse, error) {
	if !h.live.canEdit(principal) {
		return livepage.SaveResponse{}, liveError(livepage.CodeReadOnly, "You may read this page but not edit it.")
	}
	if state := live.session.State(); epoch != state.Epoch {
		rev := state.Rev
		return livepage.SaveResponse{}, &livepage.Error{Code: livepage.CodeEpochChanged, Message: "The page's session restarted; open it again.", Epoch: state.Epoch, Rev: &rev}
	}
	return h.checkpointLive(ctx, live, true)
}

// resumeSave sets the idle checkpoint of a session restored with steps that were not saved before the
// server stopped, so they do not wait for the next step.
func (h *Handler) resumeSave(live *liveSession) {
	live.mu.Lock()
	stepped := live.stepGen > 0
	live.mu.Unlock()
	if state := live.session.State(); !stepped && state.Rev != state.SavedRev {
		h.stepAccepted(live)
	}
}

// stepAccepted sets the idle checkpoint: when no step follows within liveCheckpointIdle, the page is
// saved.
func (h *Handler) stepAccepted(live *liveSession) {
	live.mu.Lock()
	live.stepGen++
	live.typed = h.live.clock.Now()
	gen := live.stepGen
	live.mu.Unlock()
	h.scheduleCheckpoint(live, gen)
}

func (h *Handler) scheduleCheckpoint(live *liveSession, gen int) {
	h.live.clock.AfterFunc(liveCheckpointIdle, func() {
		live.mu.Lock()
		idle := live.stepGen == gen
		live.mu.Unlock()
		if !idle {
			return
		}
		// While a tab stays open there may be no further edit or disconnect to retry a failed checkpoint.
		_, err := h.checkpointLive(context.Background(), live, false)
		if err != nil && strings.HasPrefix(live.page, liveNotePrefix) && live.streaming() && !refusedAs(err, "not_found") {
			h.scheduleCheckpoint(live, gen)
		}
	})
}

// checkpointLive saves the session's text through the page store, which commits it. It commits only
// when a person wrote steps since the last commit; a page that only took changes from disk already
// has its history. When the page changed on disk, the text on disk is imported as a disk step and the
// save is tried once more. Everyone gets a saved event; an explicit save sends one even when nothing
// changed.
func (h *Handler) checkpointLive(ctx context.Context, live *liveSession, explicit bool) (livepage.SaveResponse, error) {
	ctx = h.notebookOperation(ctx)
	live.saveMu.Lock()
	defer live.saveMu.Unlock()
	for attempt := 0; ; attempt++ {
		state := live.session.State()
		if state.Hash == live.diskHash {
			if state.Rev == state.SavedRev && !explicit {
				return livepage.SaveResponse{Rev: state.Rev, Hash: state.Hash}, nil
			}
			if _, err := live.session.MarkSaved(state.Rev, state.Text, false, ""); err != nil {
				return livepage.SaveResponse{}, err
			}
			return livepage.SaveResponse{Rev: state.Rev, Hash: state.Hash}, nil
		}
		marks := live.session.Contributors(state.Rev)
		if len(marks) == 0 {
			return livepage.SaveResponse{Rev: state.Rev, Hash: state.Hash}, nil
		}
		var people []projectsfolder.Contribution
		for _, mark := range marks {
			c := h.contribution(mark.User.ID, mark.Agent.ID)
			if c.Agent != "" && c.Label == "" && mark.Agent.Name != c.Agent && projectsfolder.ValidHistoryName(mark.Agent.Name) {
				c.Label = mark.Agent.Name
			}
			people = append(people, c)
		}
		pages, err := h.livePagesFor(ctx, live.notebook, live.page)
		if err != nil {
			return livepage.SaveResponse{}, err
		}
		refused := live.session.TrySave(state.Rev, state.Hash)
		_, err = pages.Save(ctx, live.notebook, live.page, state.Text, live.diskHash, projectsfolder.EncodeContributors(people))
		if wroteNothing(err) {
			refused()
		}
		if errors.Is(err, projectsfolder.ErrPageChanged) && attempt == 0 {
			text, hash, readErr := readLivePage(ctx, pages, live.notebook, live.page)
			if readErr != nil {
				return livepage.SaveResponse{}, readErr
			}
			if _, _, importErr := live.session.ImportDisk(text); importErr != nil {
				return livepage.SaveResponse{}, importErr
			}
			live.diskHash = hash
			continue
		}
		if err != nil {
			return livepage.SaveResponse{}, err
		}
		live.diskHash = state.Hash
		if _, err := live.session.MarkSaved(state.Rev, state.Text, true, ""); err != nil {
			return livepage.SaveResponse{}, err
		}
		return livepage.SaveResponse{Rev: state.Rev, Hash: state.Hash, Committed: true}, nil
	}
}

// wroteNothing reports whether a save was refused before it touched the page. Other failures, such as a late answer
// or a failed commit, can leave the new text on disk.
func wroteNothing(err error) bool {
	var refusal *notebookCallError
	if errors.As(err, &refusal) {
		return slices.Contains([]string{"page_changed", "page_exists", "page_too_large", "not_found", "notebook_full"}, refusal.code)
	}
	return errors.Is(err, projectsfolder.ErrPageChanged)
}

// saveLivePage answers a plain PUT of a page that has a live session. While the session holds steps
// not yet saved it is refused with page_live; otherwise the save goes through and the session imports
// the new text as a disk step.
func (h *Handler) saveLivePage(w http.ResponseWriter, r *http.Request, live *liveSession, content, baseHash, principal string) {
	live.saveMu.Lock()
	defer live.saveMu.Unlock()
	if state := live.session.State(); state.Rev != state.SavedRev {
		writeError(w, http.StatusConflict, "page_live", pageLiveMessage)
		return
	}
	pages, err := h.livePagesFor(r.Context(), live.notebook, live.page)
	if err != nil {
		writePageAnswer(w, nil, err)
		return
	}
	data, err := pages.Save(r.Context(), live.notebook, live.page, content, baseHash, h.pageCredits(principal, ""))
	if err == nil {
		live.importSaved(content)
	}
	h.writePage(w, live.notebook, data, err)
}

// restoreLivePage restores an old version of a page that has a live session, and brings the old text
// into the session, so everyone on the page sees it at once. Steps not yet saved are saved first:
// they are then in the page's History, and the restore is refused because the page changed.
func (h *Handler) restoreLivePage(w http.ResponseWriter, r *http.Request, live *liveSession, version, baseHash, principal string) {
	pages, err := h.livePagesFor(r.Context(), live.notebook, live.page)
	if err != nil {
		writePageAnswer(w, nil, err)
		return
	}
	if _, err := h.checkpointLive(r.Context(), live, false); err != nil {
		writePageAnswer(w, nil, err)
		return
	}
	live.saveMu.Lock()
	defer live.saveMu.Unlock()
	if state := live.session.State(); state.Rev != state.SavedRev {
		writePageAnswer(w, nil, projectsfolder.ErrPageChanged)
		return
	}
	data, err := pages.Restore(r.Context(), live.notebook, live.page, version, baseHash, h.pageCredits(principal, ""))
	if err == nil {
		// Best effort: text that cannot be brought in now is brought in at the next save.
		if text, _, readErr := readLivePage(r.Context(), pages, live.notebook, live.page); readErr == nil {
			live.importSaved(text)
		}
	}
	h.writePage(w, live.notebook, data, err)
}

// streaming reports whether anyone has an event stream on the page.
func (live *liveSession) streaming() bool {
	live.mu.Lock()
	defer live.mu.Unlock()
	return len(live.streams) > 0
}

// refresh brings a change made to the page's file into the session, combined with text not yet saved.
// Best effort: a change that cannot be brought in now is brought in at the next save.
func (live *liveSession) refresh(ctx context.Context, pages notebookPages) {
	live.saveMu.Lock()
	defer live.saveMu.Unlock()
	if text, hash, err := readLivePage(ctx, pages, live.notebook, live.page); err == nil && hash != live.diskHash {
		live.importSaved(text)
	}
}

// importSaved brings text just saved to the page's file into the session. The caller holds saveMu.
func (live *liveSession) importSaved(text string) {
	if _, _, err := live.session.ImportDisk(text); err != nil {
		return
	}
	live.diskHash = textHash(text)
	if state := live.session.State(); state.Hash == live.diskHash {
		_, _ = live.session.MarkSaved(state.Rev, state.Text, false, "")
	}
}

// streamLivePage sends the page's events as Server-Sent Events: the durable events after the resume
// point, a participant.join per participant, then live events, with a ping every 15 seconds, for at
// most the stream lifetime. Before each event and at each ping it asks whether the person is still signed in and
// may still open the notebook; when not, the stream ends and the person leaves the page at once. While the project
// access cannot be read, the page stays open and only pings are sent. At each ping it also asks whether the address still
// leads to this session; when not, it sends a resync and ends, because a tab that only reads would never hear of it.
func (h *Handler) streamLivePage(w http.ResponseWriter, r *http.Request, notebook, pagePath, address string, person viewer) {
	principal := person.caller.ID
	query := r.URL.Query()
	clientID, epoch := query.Get("client_id"), query.Get("epoch")
	fromSeq, err := strconv.Atoi(query.Get("from_seq"))
	if query.Get("from_seq") == "" {
		fromSeq, err = 0, nil
	}
	if ids := r.Header.Values("Last-Event-ID"); len(ids) > 1 {
		err = errors.New("more than one Last-Event-ID")
	} else if len(ids) == 1 {
		idEpoch, idSeq, found := strings.Cut(ids[0], ":")
		epoch = idEpoch
		fromSeq, err = strconv.Atoi(idSeq)
		if !found {
			err = errors.New("bad Last-Event-ID")
		}
	}
	if err != nil || fromSeq < 0 || clientID == "" || epoch == "" {
		writeLiveError(w, liveError(livepage.CodeInvalidRequest, "Send client_id, epoch and from_seq, or Last-Event-ID."))
		return
	}
	live := h.live.lookup(notebook, pagePath)
	if live == nil || !live.ownClient(clientID, principal) {
		writeLiveError(w, liveError(livepage.CodeNotFound, "Unknown client."))
		return
	}
	release, ok := h.live.slots.acquire(principal)
	if !ok {
		writeLiveError(w, liveError(livepage.CodeStreamCapacity, "Live page capacity is full."))
		return
	}
	defer release()
	// The stream counts before it subscribes, so a leave set by the client's last stream cannot
	// remove it in between.
	h.liveStreamStarted(live, clientID)
	defer h.liveStreamEnded(live, clientID)
	sub, err := live.session.Subscribe(clientID, epoch, fromSeq)
	if err != nil {
		writeLiveError(w, err)
		return
	}
	defer sub.Close()

	controller := http.NewResponseController(w)
	streamDeadline := time.Now().Add(h.live.lifetime)
	if err := setStreamWriteDeadline(controller, streamDeadline); err != nil {
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if err := controller.Flush(); err != nil {
		return
	}
	if err := clearStreamWriteDeadline(controller); err != nil {
		return
	}

	stop := make(chan struct{})
	defer close(stop)
	events := make(chan livepage.Event)
	go func() {
		defer close(events)
		for {
			event, ok := sub.Next(stop)
			if !ok {
				return
			}
			select {
			case events <- event:
			case <-stop:
				return
			}
		}
	}()
	deadline := time.NewTimer(time.Until(streamDeadline))
	defer deadline.Stop()
	ping := time.NewTicker(h.live.ping)
	defer ping.Stop()
	// waiting is an event not sent yet. The next one is taken after it, so the order stays.
	var waiting *livepage.Event
	var retry <-chan time.Time
	for {
		next := events
		if waiting != nil {
			next = nil
		}
		pinged := false
		select {
		case event, ok := <-next:
			if !ok {
				return
			}
			waiting = &event
		case <-retry:
		case <-ping.C:
			pinged = true
		case <-deadline.C:
			return
		case <-r.Context().Done():
			return
		}
		signedIn := sessionStillValid(r)
		now := person.recent()
		_, unread := now.openProjects()
		if !signedIn || unread == nil && !now.CanOpen(notebook) {
			h.leaveLivePage(live, clientID)
			return
		}
		if pinged && unread == nil && h.endMovedPage(live, address) {
			h.leaveLivePage(live, clientID)
			_ = writeLiveEvent(w, controller, streamDeadline, livepage.Event{Type: livepage.EventResync, Data: livepage.ResyncEvent{Reason: livepage.ResyncMoved, Epoch: epoch}})
			return
		}
		if pinged {
			// Someone who changed their name keeps the page open; the others see the new one from here.
			live.session.Rename(clientID, h.PersonName(principal))
			event := livepage.Event{Type: livepage.EventPing, Data: livepage.PingEvent{At: h.live.clock.Now().UTC().Format(time.RFC3339)}}
			if writeLiveEvent(w, controller, streamDeadline, event) != nil {
				return
			}
		}
		retry = nil
		if waiting == nil {
			continue
		}
		if unread != nil {
			retry = time.After(h.live.access.reuse)
			continue
		}
		if writeLiveEvent(w, controller, streamDeadline, *waiting) != nil {
			return
		}
		waiting = nil
	}
}

// leaveLivePage takes a client off the page at once, so nobody sees them there any more. The page's text stays, and is
// saved and dropped as after any other leave.
func (h *Handler) leaveLivePage(live *liveSession, clientID string) {
	live.session.Leave(clientID)
	h.live.clock.AfterFunc(liveDropAfter, func() { h.dropLiveIfIdle(live) })
}

func writeLiveEvent(w http.ResponseWriter, controller *http.ResponseController, streamDeadline time.Time, event livepage.Event) error {
	data, err := json.Marshal(event.Data)
	if err != nil {
		return err
	}
	frame := "event: " + event.Type + "\n"
	if id := event.ID(); id != "" {
		frame += "id: " + id + "\n"
	}
	return writeStreamFrame(w, controller, streamDeadline, frame+"data: "+string(data)+"\n\n")
}

func (h *Handler) liveStreamStarted(live *liveSession, clientID string) {
	live.mu.Lock()
	live.streams[clientID]++
	live.mu.Unlock()
}

// liveStreamEnded lets the client leave the page when it does not reconnect within liveLeaveAfter.
// The page is saved soon after its last stream ends, and dropped some time after the last participant
// left.
func (h *Handler) liveStreamEnded(live *liveSession, clientID string) {
	live.mu.Lock()
	if live.streams[clientID]--; live.streams[clientID] <= 0 {
		delete(live.streams, clientID)
	}
	live.mu.Unlock()
	h.live.clock.AfterFunc(liveSaveAfterLast, func() {
		if !live.streaming() {
			_, _ = h.checkpointLive(context.Background(), live, false)
		}
	})
	h.live.clock.AfterFunc(liveLeaveAfter, func() {
		live.mu.Lock()
		streaming := live.streams[clientID] > 0
		live.mu.Unlock()
		if streaming {
			return
		}
		if _, ok := live.participant(clientID); !ok {
			return
		}
		live.session.Leave(clientID)
		if len(live.session.Participants()) == 0 {
			_, _ = h.checkpointLive(context.Background(), live, false)
			h.live.clock.AfterFunc(liveDropAfter, func() { h.dropLiveIfIdle(live) })
		}
	})
}

// dropLiveIfIdle forgets a session with no participants, nothing unsaved and no undecided
// suggestions. Its kept state is deleted too unless an agent is still working on the page, whose
// result then finds the revision it started from, or the page has comments, whose passages are then
// mapped through any change made to the file meanwhile. One that still holds unsaved text is saved and
// checked again later.
func (h *Handler) dropLiveIfIdle(live *liveSession) {
	key := liveKey(live.notebook, live.page)
	// The delegations' lock comes before the live pages' lock.
	working := h.live.hasActiveDelegation(live.notebook, live.page)
	h.live.mu.Lock()
	if h.live.sessions[key] != live || len(live.session.Participants()) > 0 || live.session.HasOpenSuggestions() {
		h.live.mu.Unlock()
		return
	}
	if state := live.session.State(); state.Rev == state.SavedRev {
		delete(h.live.sessions, key)
		if h.live.store != nil && !working && !live.session.HasComments() {
			// Best effort: a state left behind is restored the next time the page is opened.
			_ = h.live.store.DeleteLivePage(live.notebook, live.page)
		}
		h.live.mu.Unlock()
		return
	}
	h.live.mu.Unlock()
	_, err := h.checkpointLive(context.Background(), live, false)
	if strings.HasPrefix(live.page, liveNotePrefix) {
		if refusedAs(err, "not_found") {
			// A removed ID cannot come back. Leave the accepted steps in the journal, not a retry loop.
			h.live.mu.Lock()
			if h.live.sessions[key] == live && len(live.session.Participants()) == 0 {
				delete(h.live.sessions, key)
			}
			h.live.mu.Unlock()
			return
		}
	} else if h.endMovedPage(live, live.page) {
		return
	}
	h.live.clock.AfterFunc(liveDropAfter, func() { h.dropLiveIfIdle(live) })
}

// liveIdempotencyKeyOf reads the Idempotency-Key header, which every live POST except presence needs.
func liveIdempotencyKeyOf(w http.ResponseWriter, r *http.Request) (string, bool) {
	values := r.Header.Values("Idempotency-Key")
	if len(values) != 1 || !liveIdempotencyKey.MatchString(values[0]) {
		writeLiveError(w, liveError(livepage.CodeInvalidRequest, "Send one Idempotency-Key of 1 to 128 characters of A-Z, a-z, 0-9, _ or -."))
		return "", false
	}
	return values[0], true
}

// decodeLiveJSON reads one JSON object with no unknown fields into destination and returns the body.
// A body over limit is step_too_large for a step and invalid_request otherwise; changes that are not
// a ChangeSet are invalid_changes.
func decodeLiveJSON(w http.ResponseWriter, r *http.Request, destination any, limit int, step bool) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(limit)))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) && step {
			writeLiveError(w, liveError(livepage.CodeStepTooLarge, "The step is larger than 128 KiB."))
		} else {
			writeLiveError(w, liveError(livepage.CodeInvalidRequest, "Request body is invalid."))
		}
		return nil, false
	}
	if !utf8.Valid(body) || validateJSONShape(body) != nil {
		writeLiveError(w, liveError(livepage.CodeInvalidRequest, "Request body is invalid."))
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		if errors.Is(err, livepage.ErrInvalidChanges) {
			writeLiveError(w, liveError(livepage.CodeInvalidChanges, err.Error()))
		} else {
			writeLiveError(w, liveError(livepage.CodeInvalidRequest, "Request body is invalid."))
		}
		return nil, false
	}
	return body, true
}

func liveError(code, message string) *livepage.Error {
	return &livepage.Error{Code: code, Message: message}
}

var liveErrorStatus = map[string]int{
	livepage.CodeInvalidRequest:      http.StatusBadRequest,
	livepage.CodeInvalidChanges:      http.StatusBadRequest,
	livepage.CodeReadOnly:            http.StatusForbidden,
	livepage.CodeNotFound:            http.StatusNotFound,
	livepage.CodeStaleRev:            http.StatusConflict,
	livepage.CodeEpochChanged:        http.StatusConflict,
	livepage.CodeResyncRequired:      http.StatusConflict,
	livepage.CodeIdempotencyConflict: http.StatusConflict,
	livepage.CodeSuggestionOutdated:  http.StatusConflict,
	livepage.CodeSuggestionResolved:  http.StatusConflict,
	livepage.CodeTargetChanged:       http.StatusConflict,
	livepage.CodeDelegationFinished:  http.StatusConflict,
	livepage.CodeNotSupported:        http.StatusNotImplemented,
	livepage.CodeForbidden:           http.StatusForbidden,
	livepage.CodeCommentLimit:        http.StatusConflict,
	livepage.CodeStepTooLarge:        http.StatusRequestEntityTooLarge,
	livepage.CodePageTooLarge:        http.StatusRequestEntityTooLarge,
	livepage.CodeRateLimited:         http.StatusTooManyRequests,
	livepage.CodeStreamCapacity:      http.StatusServiceUnavailable,
	livepage.CodeNotebookUnavailable: http.StatusServiceUnavailable,
}

// writeLiveError answers a live route's refusal: a session error with its contract body, or a page
// store error as the page routes answer it.
func writeLiveError(w http.ResponseWriter, err error) {
	var sessionErr *livepage.Error
	if !errors.As(err, &sessionErr) {
		writePageAnswer(w, nil, err)
		return
	}
	status, ok := liveErrorStatus[sessionErr.Code]
	if !ok {
		status = http.StatusInternalServerError
	}
	if sessionErr.Code == livepage.CodeRateLimited {
		w.Header().Set("Retry-After", fmt.Sprint(max(1, int(math.Ceil(sessionErr.RetryAfter.Seconds())))))
	}
	writeJSON(w, status, sessionErr.Response())
}

func writeLiveAnswer(w http.ResponseWriter, answer liveAnswer) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(answer.status)
	_, _ = w.Write(answer.body)
}
