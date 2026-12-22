package livepage

import (
	"cmp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Page comment limits from the contract.
const (
	MaxOpenComments    = 200
	MaxCommentMessages = 100
	MaxCommentBody     = 4000 // characters
	MaxCommentQuote    = 500  // UTF-16 code units

	// maxKeptPassage caps the commented text a kept comment holds, in UTF-16 code units, to find the
	// passage again without the kept page state. A longer passage detaches then.
	maxKeptPassage = 4000
)

// KeptComment is a page comment as the Journal keeps it, apart from the page's state so it outlives
// the session. Its range is the one it had at Rev of Epoch.
type KeptComment struct {
	// Order sorts a page's comments, oldest first.
	Order   int         `json:"order"`
	Comment PageComment `json:"comment"`
	Epoch   string      `json:"epoch"`
	Rev     int         `json:"rev"`
	// Passage is the text between from and to at Rev, empty when it is longer than maxKeptPassage.
	// Unique is true when the page held it once.
	Passage string `json:"passage,omitempty"`
	Unique  bool   `json:"unique,omitempty"`
	// Writes are the recent requests that changed the comment, so a retry after a restart is known.
	Writes []CommentWrite `json:"writes,omitempty"`
}

// CommentWrite identifies one request that changes a comment: a person's idempotency key and the
// hash of the request.
type CommentWrite struct {
	Key     string    `json:"key"`
	Request string    `json:"request"`
	At      time.Time `json:"at"`
}

// CommentAnchor is where a comment was at a kept state's revision.
type CommentAnchor struct {
	ID       string `json:"id"`
	From     int    `json:"from"`
	To       int    `json:"to"`
	Detached bool   `json:"detached,omitempty"`
}

// comment is a comment on the page. Its wire form holds no positions; from and to are at the
// session's revision while it is not detached. A comment is replaced, never changed in place, so a
// write the journal refuses leaves it as it was.
type comment struct {
	order    int
	from, to int
	wire     PageComment
	writes   []CommentWrite
}

// commentAnswer remembers which comment a request wrote, also after the comment is deleted.
type commentAnswer struct {
	request string
	id      string
	at      time.Time
}

// page is the comment as clients see it, without mine, which each receiver gets for itself.
func (c *comment) page() PageComment {
	out := c.wire
	out.From, out.To = nil, nil
	if !out.Detached {
		from, to := c.from, c.to
		out.From, out.To = &from, &to
	}
	out.Messages = slices.Clone(out.Messages)
	return out
}

func (c *comment) clone() *comment {
	copied := *c
	copied.wire.Messages = slices.Clone(c.wire.Messages)
	copied.writes = slices.Clone(c.writes)
	return &copied
}

// forUser is the comment as userID receives it.
func (c PageComment) forUser(userID string) PageComment {
	c.Messages = slices.Clone(c.Messages)
	for i := range c.Messages {
		c.Messages[i].Mine = c.Messages[i].Author == userID
	}
	return c
}

// forUser is the event as userID receives it: a comment says which messages are theirs.
func (e Event) forUser(userID string) Event {
	if data, ok := e.Data.(CommentEvent); ok {
		data.Comment = data.Comment.forUser(userID)
		e.Data = data
	}
	return e
}

func (s *Session) emitComment(c *comment) {
	s.emit(EventComment, func(int) any { return CommentEvent{Rev: s.rev, Comment: c.page()} })
}

// HasComments reports whether the page holds comments, open or resolved.
func (s *Session) HasComments() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.comments) > 0
}

func (s *Session) comment(id string) *comment {
	for _, c := range s.comments {
		if c.wire.ID == id {
			return c
		}
	}
	return nil
}

func unknownComment() *Error { return newError(CodeNotFound, "This comment is no longer on the page.") }

// CreateComment starts a comment thread on from..to, positions at rev, for the client's person.
func (s *Session) CreateComment(clientID string, req CommentRequest, write CommentWrite) (PageComment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	client, err := s.editor(req.Epoch, clientID)
	if err != nil {
		return PageComment{}, err
	}
	user := client.participant.User
	if answer, found, err := s.commentWritten(write, user.ID); found || err != nil {
		return answer, err
	}
	body, err := commentBody(req.Body)
	if err != nil {
		return PageComment{}, err
	}
	if req.Rev < 0 || req.Rev > s.rev {
		return PageComment{}, newError(CodeInvalidRequest, "rev is not a revision of this page.")
	}
	if req.Rev < s.logBase() {
		return PageComment{}, revError(CodeResyncRequired, "The page moved on too far; open it again.", s.epoch, s.rev)
	}
	doc := utf16.Encode([]rune(s.text))
	steps, length := s.log[req.Rev-s.logBase():], len(doc)
	if len(steps) > 0 {
		length = steps[0].Changes.Length()
	}
	if req.From < 0 || req.From >= req.To || req.To > length {
		return PageComment{}, newError(CodeInvalidRequest, "Select some text on the page to comment on.")
	}
	from, to := req.From, req.To
	for _, step := range steps {
		if from, to = mapRange(step.Changes, from, to); from == to {
			return PageComment{}, newError(CodeTargetChanged, "The text you selected was deleted.")
		}
	}
	if splitsPair(doc, from) || splitsPair(doc, to) {
		return PageComment{}, newError(CodeInvalidRequest, "The selection splits a surrogate pair.")
	}
	if s.openComments() >= MaxOpenComments {
		return PageComment{}, newError(CodeCommentLimit, "This page has 200 open comments. Resolve one first.")
	}
	order := 1
	if last := len(s.comments) - 1; last >= 0 {
		order = s.comments[last].order + 1
	}
	now := s.timestamp()
	created := &comment{order: order, from: from, to: to, wire: PageComment{
		ID:        "pc-" + s.newID(),
		Quote:     commentQuote(doc[from:to]),
		CreatedAt: now,
		Messages:  []CommentMessage{s.newMessage(user, body, now)},
	}}
	// A comment's range is kept with the page's state, and mapped through the steps kept after it.
	if s.journal != nil && (!s.kept || s.keptStale) && s.saveState() != nil {
		return PageComment{}, storeUnavailable()
	}
	return s.writeComment(created, write, user.ID)
}

// ReplyComment adds a message to a comment thread.
func (s *Session) ReplyComment(clientID, id, body string, write CommentWrite) (PageComment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	client, err := s.editor(s.epoch, clientID)
	if err != nil {
		return PageComment{}, err
	}
	user := client.participant.User
	if answer, found, err := s.commentWritten(write, user.ID); found || err != nil {
		return answer, err
	}
	if body, err = commentBody(body); err != nil {
		return PageComment{}, err
	}
	current := s.comment(id)
	if current == nil {
		return PageComment{}, unknownComment()
	}
	if len(current.wire.Messages) >= MaxCommentMessages {
		return PageComment{}, newError(CodeCommentLimit, "This comment has 100 messages. Start a new one.")
	}
	next := current.clone()
	next.wire.Messages = append(next.wire.Messages, s.newMessage(user, body, s.timestamp()))
	return s.writeComment(next, write, user.ID)
}

// ResolveComment resolves or reopens a comment thread. One that already is answers as it is.
func (s *Session) ResolveComment(clientID, id string, resolved bool, write CommentWrite) (PageComment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	client, err := s.editor(s.epoch, clientID)
	if err != nil {
		return PageComment{}, err
	}
	user := client.participant.User
	if answer, found, err := s.commentWritten(write, user.ID); found || err != nil {
		return answer, err
	}
	current := s.comment(id)
	if current == nil {
		return PageComment{}, unknownComment()
	}
	if current.wire.Resolved == resolved {
		return current.page().forUser(user.ID), nil
	}
	if !resolved && s.openComments() >= MaxOpenComments {
		return PageComment{}, newError(CodeCommentLimit, "This page has 200 open comments. Resolve one first.")
	}
	next := current.clone()
	next.wire.Resolved, next.wire.ResolvedByName = resolved, ""
	if resolved {
		next.wire.ResolvedByName = user.Name
	}
	return s.writeComment(next, write, user.ID)
}

// DeleteCommentMessage deletes one of the person's own messages. Deleting the first message deletes
// the comment.
func (s *Session) DeleteCommentMessage(clientID, id, messageID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	client, err := s.editor(s.epoch, clientID)
	if err != nil {
		return err
	}
	current := s.comment(id)
	if current == nil {
		return unknownComment()
	}
	index := slices.IndexFunc(current.wire.Messages, func(m CommentMessage) bool { return m.ID == messageID })
	if index < 0 {
		return newError(CodeNotFound, "This message is no longer on the page.")
	}
	if current.wire.Messages[index].Author != client.participant.User.ID {
		return newError(CodeForbidden, "You can delete only your own messages.")
	}
	if index > 0 {
		next := current.clone()
		next.wire.Messages = slices.Delete(next.wire.Messages, index, index+1)
		_, err := s.writeComment(next, CommentWrite{}, "")
		return err
	}
	if s.journal != nil && s.journal.DeleteComment(id) != nil {
		return storeUnavailable()
	}
	s.comments = slices.DeleteFunc(s.comments, func(c *comment) bool { return c == current })
	s.emit(EventCommentRemoved, func(int) any { return CommentRemovedEvent{ID: id} })
	return nil
}

func (s *Session) newMessage(user User, body, at string) CommentMessage {
	return CommentMessage{ID: "cm-" + s.newID(), Author: user.ID, AuthorName: user.Name, Body: body, CreatedAt: at}
}

func (s *Session) openComments() int {
	open := 0
	for _, c := range s.comments {
		if !c.wire.Resolved {
			open++
		}
	}
	return open
}

// commentWritten answers a retry of a request that already changed a comment, with the comment as it
// is now. The same key with another request is refused.
func (s *Session) commentWritten(write CommentWrite, userID string) (PageComment, bool, error) {
	now := s.clock.Now()
	for key, answer := range s.commentWrites {
		if now.Sub(answer.at) > IdempotencyTTL {
			delete(s.commentWrites, key)
		}
	}
	answer, ok := s.commentWrites[write.Key]
	if !ok || write.Key == "" {
		return PageComment{}, false, nil
	}
	if answer.request != write.Request {
		return PageComment{}, true, newError(CodeIdempotencyConflict, "This key was used for a different request.")
	}
	c := s.comment(answer.id)
	if c == nil {
		return PageComment{}, true, unknownComment()
	}
	return c.page().forUser(userID), true, nil
}

// writeComment keeps next, then puts it on the page and tells everyone. Nothing changes when the
// journal cannot keep it.
func (s *Session) writeComment(next *comment, write CommentWrite, userID string) (PageComment, error) {
	now := s.clock.Now()
	next.writes = slices.DeleteFunc(next.writes, func(w CommentWrite) bool { return now.Sub(w.At) > IdempotencyTTL })
	if write.Key != "" {
		write.At = now
		next.writes = append(next.writes, write)
	}
	if s.journal != nil && s.journal.SaveComment(s.keptComment(next)) != nil {
		return PageComment{}, storeUnavailable()
	}
	if write.Key != "" {
		s.commentWrites[write.Key] = commentAnswer{request: write.Request, id: next.wire.ID, at: now}
	}
	if index := slices.IndexFunc(s.comments, func(c *comment) bool { return c.wire.ID == next.wire.ID }); index >= 0 {
		s.comments[index] = next
	} else {
		s.comments = append(s.comments, next)
	}
	s.emitComment(next)
	return next.page().forUser(userID), nil
}

func (s *Session) keptComment(c *comment) KeptComment {
	kept := KeptComment{Order: c.order, Comment: c.page(), Epoch: s.epoch, Rev: s.rev, Writes: c.writes}
	if !c.wire.Detached && c.to-c.from <= maxKeptPassage {
		doc := utf16.Encode([]rune(s.text))
		passage := doc[c.from:c.to]
		_, copies := findPassage(doc, passage)
		kept.Passage, kept.Unique = string(utf16.Decode(passage)), copies == 1
	}
	return kept
}

// commentBody cleans a message as a ticket comment is cleaned and refuses one that is empty or too long.
func commentBody(body string) (string, error) {
	body = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, body))
	if body == "" || !utf8.ValidString(body) || utf8.RuneCountInString(body) > MaxCommentBody {
		return "", newError(CodeInvalidRequest, "A comment must be 1 to 4,000 characters.")
	}
	return body, nil
}

func commentQuote(passage []uint16) string {
	if len(passage) > MaxCommentQuote {
		end := MaxCommentQuote
		if splitsPair(passage, end) {
			end--
		}
		passage = passage[:end]
	}
	return string(utf16.Decode(passage))
}

// loadComments puts the kept comments on the page. On a session resumed from a kept state, a comment
// takes its range from the state's anchors, and one kept after the state waits in the returned map
// until the replay reaches its revision. Any other comment is looked for by its text.
func (s *Session) loadComments(kept []KeptComment, resumed bool, anchors []CommentAnchor) map[int][]*comment {
	kept = slices.Clone(kept)
	slices.SortStableFunc(kept, func(a, b KeptComment) int {
		return cmp.Or(cmp.Compare(a.Order, b.Order), strings.Compare(a.Comment.ID, b.Comment.ID))
	})
	doc := utf16.Encode([]rune(s.text))
	later := map[int][]*comment{}
	for _, row := range kept {
		c := &comment{order: row.Order, wire: row.Comment, writes: row.Writes}
		c.wire.From, c.wire.To = nil, nil
		if row.Comment.From != nil && row.Comment.To != nil {
			c.from, c.to = *row.Comment.From, *row.Comment.To
		} else {
			c.wire.Detached = true
		}
		index := slices.IndexFunc(anchors, func(a CommentAnchor) bool { return a.ID == row.Comment.ID })
		switch {
		case index >= 0:
			anchor := anchors[index]
			c.from, c.to, c.wire.Detached = anchor.From, anchor.To, anchor.Detached
			c.checkRange(len(doc))
		case resumed && row.Epoch == s.epoch && row.Rev > s.rev:
			later[row.Rev] = append(later[row.Rev], c)
		case resumed && row.Epoch == s.epoch && row.Rev == s.rev:
			c.checkRange(len(doc))
		case !c.wire.Detached:
			passage := utf16.Encode([]rune(row.Passage))
			at, copies := findPassage(doc, passage)
			if row.Unique && copies == 1 {
				c.from, c.to = at, at+len(passage)
			} else {
				c.wire.Detached = true
			}
		}
		s.comments = append(s.comments, c)
		for _, write := range row.Writes {
			s.commentWrites[write.Key] = commentAnswer{request: write.Request, id: c.wire.ID, at: write.At}
		}
	}
	return later
}

// checkRange detaches a comment whose kept range is not one of the page.
func (c *comment) checkRange(length int) {
	if c.from < 0 || c.from >= c.to || c.to > length {
		c.wire.Detached = true
	}
}

func (s *Session) commentAnchors() []CommentAnchor {
	anchors := make([]CommentAnchor, 0, len(s.comments))
	for _, c := range s.comments {
		anchor := CommentAnchor{ID: c.wire.ID, From: c.from, To: c.to, Detached: c.wire.Detached}
		if anchor.Detached {
			anchor.From, anchor.To = 0, 0
		}
		anchors = append(anchors, anchor)
	}
	return anchors
}

// mapComments maps the comments through an accepted step that turned before into the session's text,
// leaving out those the replay has not reached. A comment that did not move as mapRange moves it, or
// that detached, is sent to everyone. It depends only on the step and the text, so replaying the kept
// steps gives the same ranges.
func (s *Session) mapComments(before string, step Step) {
	var move func(from, to int) (int, int)
	for i, current := range s.comments {
		if current.wire.Detached || slices.Contains(s.waiting, current) {
			continue
		}
		if move == nil {
			move = commentMover(before, s.text, step)
		}
		plainFrom, plainTo := mapRange(step.Changes, current.from, current.to)
		from, to := move(current.from, current.to)
		next := *current
		next.from, next.to, next.wire.Detached = from, to, from >= to
		s.comments[i] = &next
		if next.wire.Detached || from != plainFrom || to != plainTo {
			s.emitComment(&next)
		}
	}
}

// commentMover returns how a step moves a comment's range; an empty result detaches the comment.
func commentMover(before, after string, step Step) func(from, to int) (int, int) {
	switch {
	case step.SuggestionID != "":
		return suggestionMover(before, step.Changes)
	case step.Author == DiskUser:
		return diskMover(before, after, step.Changes)
	}
	return func(from, to int) (int, int) { return mapRange(step.Changes, from, to) }
}

// suggestionMover maps a comment through a kept suggestion. A comment that overlaps the replaced text
// covers the replacement, or the same words in it when both texts hold them once, so keeping an
// agent's change does not lose the comments on what it changed.
func suggestionMover(before string, changes ChangeSet) func(from, to int) (int, int) {
	start := 0
	var replaced ChangeSection
	for _, section := range changes {
		if section.Replace {
			replaced = section
			break
		}
		start += section.Keep
	}
	end := start + replaced.Delete
	inserted := utf16.Encode([]rune(strings.Join(replaced.Insert, "\n")))
	doc := utf16.Encode([]rune(before))
	return func(from, to int) (int, int) {
		if max(from, start) >= min(to, end) {
			return mapRange(changes, from, to)
		}
		if from >= start && to <= end {
			_, copies := findPassage(doc[start:end], doc[from:to])
			if at, kept := findPassage(inserted, doc[from:to]); copies == 1 && kept == 1 {
				return start + at, start + at + to - from
			}
		}
		newTo := start + len(inserted)
		if to > end {
			newTo += to - end
		}
		return min(from, start), newTo
	}
}

// diskMover maps a comment through a change found on disk, which is known only by the text before and
// after it. When the passage lies outside the change, or the change lies strictly inside the passage,
// its place is certain. Otherwise it is attached only where its text is the one copy in both texts.
// A change next to repeated text can be read in two ways ("a a" after losing an "a"), and when the two
// disagree about a passage its place is not certain either.
func diskMover(before, after string, changes ChangeSet) func(from, to int) (int, int) {
	a, b := utf16.Encode([]rune(before)), utf16.Encode([]rune(after))
	early, late := diffSpan(a, b, false), diffSpan(a, b, true)
	return func(from, to int) (int, int) {
		newFrom, newTo := mapRange(changes, from, to)
		earlyFrom, earlyTo, earlyOK := early.move(from, to)
		lateFrom, lateTo, lateOK := late.move(from, to)
		if earlyOK && lateOK && earlyFrom == lateFrom && earlyTo == lateTo && newFrom == earlyFrom && newTo == earlyTo {
			return newFrom, newTo
		}
		passage := a[from:to]
		if _, copies := findPassage(a, passage); copies != 1 {
			return 0, 0
		}
		at, copies := findPassage(b, passage)
		if copies != 1 {
			return 0, 0
		}
		return at, at + len(passage)
	}
}

// span is a change that replaces removed units at start with added ones.
type span struct{ start, removed, added int }

// diffSpan is the change from a to b as one span, as early in the text as it can be read, or as late.
func diffSpan(a, b []uint16, late bool) span {
	limit := min(len(a), len(b))
	prefix, suffix := 0, 0
	countPrefix := func() {
		for prefix < limit-suffix && a[prefix] == b[prefix] {
			prefix++
		}
	}
	countSuffix := func() {
		for suffix < limit-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
			suffix++
		}
	}
	if late {
		countPrefix()
		countSuffix()
	} else {
		countSuffix()
		countPrefix()
	}
	return span{start: prefix, removed: len(a) - prefix - suffix, added: len(b) - prefix - suffix}
}

// move maps a range the span leaves whole, or changes strictly inside.
func (c span) move(from, to int) (int, int, bool) {
	end, grow := c.start+c.removed, c.added-c.removed
	switch {
	case to <= c.start:
		return from, to, true
	case from >= end:
		return from + grow, to + grow, true
	case from < c.start && end < to:
		return from, to + grow, true
	}
	return 0, 0, false
}

// findPassage returns where passage first is in doc and how many copies there are, counting at most
// two. Copies may overlap.
func findPassage(doc, passage []uint16) (int, int) {
	at, copies := 0, 0
	if len(passage) == 0 {
		return 0, 0
	}
	for i := 0; i+len(passage) <= len(doc); i++ {
		if doc[i] == passage[0] && slices.Equal(doc[i:i+len(passage)], passage) {
			if copies++; copies == 2 {
				break
			}
			at = i
		}
	}
	return at, copies
}
