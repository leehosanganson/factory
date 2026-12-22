package livepage

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func commentWrite(key string) CommentWrite { return CommentWrite{Key: key, Request: "request " + key} }

// addComment comments on the first copy of quote in the page's current text.
func addComment(t *testing.T, session *Session, clientID, quote, body string) PageComment {
	t.Helper()
	state := session.State()
	index := strings.Index(state.Text, quote)
	if index < 0 {
		t.Fatalf("%q is not in %q", quote, state.Text)
	}
	from := utf16Len(state.Text[:index])
	comment, err := session.CreateComment(clientID, CommentRequest{Epoch: state.Epoch, Rev: state.Rev, From: from, To: from + utf16Len(quote), Body: body}, commentWrite("new "+quote+body))
	if err != nil {
		t.Fatal(err)
	}
	if comment.Quote != quote {
		t.Fatalf("quote %q, want %q", comment.Quote, quote)
	}
	return comment
}

// commentedText is the text under a comment now, or "(detached)".
func commentedText(t *testing.T, session *Session, id string) string {
	t.Helper()
	session.mu.Lock()
	defer session.mu.Unlock()
	c := session.comment(id)
	if c == nil {
		t.Fatalf("no comment %s", id)
	}
	comment := c.page()
	if comment.Detached {
		if comment.From != nil || comment.To != nil {
			t.Fatalf("detached with positions %+v", comment)
		}
		return "(detached)"
	}
	return textBetween(session.text, *comment.From, *comment.To)
}

func textBetween(text string, from, to int) string {
	changes := ChangeSet{}
	if from > 0 {
		changes = append(changes, ChangeSection{Delete: from, Replace: true})
	}
	changes = append(changes, ChangeSection{Keep: to - from})
	if rest := utf16Len(text) - to; rest > 0 {
		changes = append(changes, ChangeSection{Delete: rest, Replace: true})
	}
	out, err := changes.Apply(text)
	if err != nil {
		panic(err)
	}
	return out
}

func commentEvents(events []Event) []CommentEvent {
	var out []CommentEvent
	for _, event := range events {
		if data, ok := event.Data.(CommentEvent); ok {
			out = append(out, data)
		}
	}
	return out
}

func subscribe(t *testing.T, session *Session, snapshot Snapshot) *Subscription {
	t.Helper()
	sub, err := session.Subscribe(snapshot.You.ClientID, snapshot.Epoch, session.State().Seq)
	if err != nil {
		t.Fatal(err)
	}
	drain(sub)
	return sub
}

func TestCommentThreadReachesEveryoneWithTheirOwnMine(t *testing.T) {
	session, clock := newTestSession("Hello 😀 world")
	ana1, ben1 := open(t, session, ana, true), open(t, session, ben, true)
	before := session.State().Seq
	anaSub, benSub := subscribe(t, session, ana1), subscribe(t, session, ben1)

	comment := addComment(t, session, ana1.You.ClientID, "😀 wor", "  Why\u0007?  ")
	if *comment.From != 6 || *comment.To != 12 || len(comment.Messages) != 1 || comment.Messages[0].Body != "Why?" || comment.Messages[0].Author != ana.ID || comment.Messages[0].AuthorName != "Ana" || !comment.Messages[0].Mine {
		t.Fatalf("comment %+v", comment)
	}
	reply, err := session.ReplyComment(ben1.You.ClientID, comment.ID, "Because", commentWrite("r"))
	if err != nil || len(reply.Messages) != 2 || reply.Messages[0].Mine || !reply.Messages[1].Mine {
		t.Fatalf("reply %+v %v", reply, err)
	}
	for name, sub := range map[string]*Subscription{ana.ID: anaSub, ben.ID: benSub} {
		events := commentEvents(drain(sub))
		if len(events) != 2 || len(events[1].Comment.Messages) != 2 {
			t.Fatalf("%s got %+v", name, events)
		}
		for _, message := range events[1].Comment.Messages {
			if message.Mine != (message.Author == name) {
				t.Fatalf("%s got mine=%t on a message by %s", name, message.Mine, message.Author)
			}
		}
	}
	// A stream that resumes replays the comment events for its own person.
	resumed, err := session.Subscribe(ben1.You.ClientID, "e1", before)
	if err != nil {
		t.Fatal(err)
	}
	if events := commentEvents(drain(resumed)); len(events) != 2 || events[0].Comment.Messages[0].Mine || !events[1].Comment.Messages[1].Mine {
		t.Fatalf("resumed %+v", events)
	}

	resolved, err := session.ResolveComment(ben1.You.ClientID, comment.ID, true, commentWrite("x"))
	if err != nil || !resolved.Resolved || resolved.ResolvedByName != "Ben" {
		t.Fatalf("resolved %+v %v", resolved, err)
	}
	seq := session.State().Seq
	if again, err := session.ResolveComment(ana1.You.ClientID, comment.ID, true, commentWrite("y")); err != nil || again.ResolvedByName != "Ben" || session.State().Seq != seq {
		t.Fatalf("resolved again %+v %v", again, err)
	}
	snapshot := open(t, session, cy, true)
	if len(snapshot.Comments) != 1 || !snapshot.Comments[0].Resolved || snapshot.Comments[0].Messages[0].Mine {
		t.Fatalf("snapshot %+v", snapshot.Comments)
	}
	clock.Advance(time.Minute)
	if reopened, err := session.ResolveComment(ana1.You.ClientID, comment.ID, false, commentWrite("z")); err != nil || reopened.Resolved || reopened.ResolvedByName != "" {
		t.Fatalf("reopened %+v %v", reopened, err)
	}
}

func TestDeletingCommentMessages(t *testing.T) {
	session, _ := newTestSession("Hello world")
	ana1, ben1 := open(t, session, ana, true), open(t, session, ben, true)
	comment := addComment(t, session, ana1.You.ClientID, "world", "one")
	reply, err := session.ReplyComment(ben1.You.ClientID, comment.ID, "two", commentWrite("r"))
	if err != nil {
		t.Fatal(err)
	}
	first, second := reply.Messages[0].ID, reply.Messages[1].ID
	wantCode(t, session.DeleteCommentMessage(ben1.You.ClientID, comment.ID, first), CodeForbidden)
	wantCode(t, session.DeleteCommentMessage(ana1.You.ClientID, comment.ID, second), CodeForbidden)
	wantCode(t, session.DeleteCommentMessage(ana1.You.ClientID, comment.ID, "cm-none"), CodeNotFound)
	sub := subscribe(t, session, ana1)
	if err := session.DeleteCommentMessage(ben1.You.ClientID, comment.ID, second); err != nil {
		t.Fatal(err)
	}
	if events := commentEvents(drain(sub)); len(events) != 1 || len(events[0].Comment.Messages) != 1 {
		t.Fatalf("events %+v", events)
	}
	if err := session.DeleteCommentMessage(ana1.You.ClientID, comment.ID, first); err != nil {
		t.Fatal(err)
	}
	if events := drain(sub); len(events) != 1 || events[0].Type != EventCommentRemoved || events[0].Data.(CommentRemovedEvent).ID != comment.ID || events[0].ID() == "" {
		t.Fatalf("events %+v", events)
	}
	if session.HasComments() {
		t.Fatal("the comment is still there")
	}
	_, err = session.ReplyComment(ben1.You.ClientID, comment.ID, "late", commentWrite("late"))
	wantCode(t, err, CodeNotFound)
	// A late retry of the request that made the deleted comment does not make it again.
	_, err = session.CreateComment(ana1.You.ClientID, CommentRequest{Epoch: "e1", From: 6, To: 11, Body: "one"}, commentWrite("new worldone"))
	wantCode(t, err, CodeNotFound)
}

func TestCommentRefusals(t *testing.T) {
	session, _ := newTestSession("a😀b text")
	ana1 := open(t, session, ana, true)
	reader := open(t, session, ben, false)
	valid := CommentRequest{Epoch: "e1", From: 0, To: 4, Body: "x"}
	for name, test := range map[string]struct {
		client string
		edit   func(*CommentRequest)
		code   string
	}{
		"other epoch":    {ana1.You.ClientID, func(r *CommentRequest) { r.Epoch = "e0" }, CodeEpochChanged},
		"unknown client": {"c-none", func(*CommentRequest) {}, CodeNotFound},
		"reader":         {reader.You.ClientID, func(*CommentRequest) {}, CodeReadOnly},
		"empty range":    {ana1.You.ClientID, func(r *CommentRequest) { r.To = 0 }, CodeInvalidRequest},
		"negative":       {ana1.You.ClientID, func(r *CommentRequest) { r.From = -1 }, CodeInvalidRequest},
		"past the end":   {ana1.You.ClientID, func(r *CommentRequest) { r.To = 10 }, CodeInvalidRequest},
		"splits a pair":  {ana1.You.ClientID, func(r *CommentRequest) { r.To = 2 }, CodeInvalidRequest},
		"later rev":      {ana1.You.ClientID, func(r *CommentRequest) { r.Rev = 1 }, CodeInvalidRequest},
		"blank":          {ana1.You.ClientID, func(r *CommentRequest) { r.Body = " \n\u0000 " }, CodeInvalidRequest},
		"too long":       {ana1.You.ClientID, func(r *CommentRequest) { r.Body = strings.Repeat("é", MaxCommentBody+1) }, CodeInvalidRequest},
	} {
		request := valid
		test.edit(&request)
		_, err := session.CreateComment(test.client, request, commentWrite(name))
		if ErrorCode(err) != test.code {
			t.Errorf("%s: %v, want %s", name, err, test.code)
		}
	}
	if session.HasComments() {
		t.Fatal("a refused comment was kept")
	}
	valid.Body = strings.Repeat("😀", MaxCommentBody)
	if _, err := session.CreateComment(ana1.You.ClientID, valid, commentWrite("longest")); err != nil {
		t.Fatal(err)
	}
}

func TestCommentLimits(t *testing.T) {
	session, _ := newTestSession("text")
	ana1 := open(t, session, ana, true)
	create := func(n int) (PageComment, error) {
		return session.CreateComment(ana1.You.ClientID, CommentRequest{Epoch: "e1", From: 0, To: 4, Body: "x"}, commentWrite(fmt.Sprint(n)))
	}
	var first PageComment
	for n := range MaxOpenComments {
		comment, err := create(n)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			first = comment
		}
	}
	_, err := create(MaxOpenComments)
	wantCode(t, err, CodeCommentLimit)
	if _, err := session.ResolveComment(ana1.You.ClientID, first.ID, true, commentWrite("resolve")); err != nil {
		t.Fatal(err)
	}
	if _, err := create(MaxOpenComments); err != nil {
		t.Fatal(err)
	}
	_, err = session.ResolveComment(ana1.You.ClientID, first.ID, false, commentWrite("reopen"))
	wantCode(t, err, CodeCommentLimit)
	for n := 1; n < MaxCommentMessages; n++ {
		if _, err := session.ReplyComment(ana1.You.ClientID, first.ID, "y", commentWrite(fmt.Sprint("r", n))); err != nil {
			t.Fatal(err)
		}
	}
	_, err = session.ReplyComment(ana1.You.ClientID, first.ID, "y", commentWrite("over"))
	wantCode(t, err, CodeCommentLimit)
}

func TestLongQuoteIsCutBetweenCharacters(t *testing.T) {
	text := "a" + strings.Repeat("😀", 400)
	session, _ := newTestSession(text)
	ana1 := open(t, session, ana, true)
	comment, err := session.CreateComment(ana1.You.ClientID, CommentRequest{Epoch: "e1", From: 0, To: 801, Body: "x"}, commentWrite("k"))
	if err != nil {
		t.Fatal(err)
	}
	if comment.Quote != "a"+strings.Repeat("😀", 249) || *comment.To != 801 {
		t.Fatalf("quote of %d units, to %d", utf16Len(comment.Quote), *comment.To)
	}
}

func TestCommentRetriesChangeNothing(t *testing.T) {
	session, clock := newTestSession("Hello world")
	ana1 := open(t, session, ana, true)
	request := CommentRequest{Epoch: "e1", From: 6, To: 11, Body: "x"}
	first, err := session.CreateComment(ana1.You.ClientID, request, commentWrite("k"))
	if err != nil {
		t.Fatal(err)
	}
	mustStep(t, session, ana1.You.ClientID, 0, "a1", `[[0,"Oh. "],11]`)
	// Retries sent at once, from several connections, all get the one comment, where it is now.
	var wait sync.WaitGroup
	for range 8 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			again, err := session.CreateComment(ana1.You.ClientID, request, commentWrite("k"))
			if err != nil || again.ID != first.ID || *again.From != 10 {
				t.Errorf("retry %+v %v", again, err)
			}
		}()
	}
	wait.Wait()
	for range 2 {
		if reply, err := session.ReplyComment(ana1.You.ClientID, first.ID, "y", commentWrite("r")); err != nil || len(reply.Messages) != 2 {
			t.Fatalf("reply %+v %v", reply, err)
		}
	}
	_, err = session.ReplyComment(ana1.You.ClientID, first.ID, "z", CommentWrite{Key: "r", Request: "another"})
	wantCode(t, err, CodeIdempotencyConflict)
	clock.Advance(IdempotencyTTL + time.Second)
	ana2 := open(t, session, ana, true)
	if reply, err := session.ReplyComment(ana2.You.ClientID, first.ID, "z", CommentWrite{Key: "r", Request: "another"}); err != nil || len(reply.Messages) != 3 {
		t.Fatalf("a key past its time %+v %v", reply, err)
	}
}

func TestCommentsMapThroughSteps(t *testing.T) {
	const text = "one two three"
	for name, test := range map[string]struct{ changes, want string }{
		"before":               {`[[0,"zero "],13]`, "two"},
		"after":                {`[13,[0," four"]]`, "two"},
		"typed at its start":   {`[4,[0,"x"],9]`, "two"},
		"typed at its end":     {`[7,[0,"x"],6]`, "two"},
		"typed inside":         {`[5,[0,"X"],8]`, "tXwo"},
		"astral before":        {`[[3,"😀"],10]`, "two"},
		"end deleted":          {`[6,[7]]`, "tw"},
		"start deleted":        {`[2,[3],8]`, "wo"},
		"deleted":              {`[4,[4],5]`, "(detached)"},
		"deleted with context": {`[[13]]`, "(detached)"},
		"typed over":           {`[4,[3,"2"],6]`, "2"},
	} {
		t.Run(name, func(t *testing.T) {
			session, _ := newTestSession(text)
			ana1 := open(t, session, ana, true)
			comment := addComment(t, session, ana1.You.ClientID, "two", "x")
			sub := subscribe(t, session, ana1)
			mustStep(t, session, ana1.You.ClientID, 0, "a1", test.changes)
			if got := commentedText(t, session, comment.ID); got != test.want {
				t.Fatalf("commented text %q, want %q", got, test.want)
			}
			events := commentEvents(drain(sub))
			if test.want != "(detached)" {
				if len(events) != 0 {
					t.Fatalf("events %+v, want clients to map it themselves", events)
				}
				return
			}
			if len(events) != 1 || !events[0].Comment.Detached || events[0].Rev != 1 || events[0].Comment.Quote != "two" || events[0].Comment.From != nil {
				t.Fatalf("events %+v", events)
			}
			// A detached thread is kept and can still be answered and resolved.
			if _, err := session.ReplyComment(ana1.You.ClientID, comment.ID, "y", commentWrite("r")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCommentSentAgainstAnOlderRevision(t *testing.T) {
	session, _ := newTestSession("one two three")
	ana1, ben1 := open(t, session, ana, true), open(t, session, ben, true)
	mustStep(t, session, ana1.You.ClientID, 0, "a1", `[[0,"😀 "],13]`)
	mustStep(t, session, ana1.You.ClientID, 1, "a2", `[11,[5]]`)
	comment, err := session.CreateComment(ben1.You.ClientID, CommentRequest{Epoch: "e1", Rev: 0, From: 4, To: 7, Body: "x"}, commentWrite("k"))
	if err != nil || comment.Quote != "two" || *comment.From != 7 {
		t.Fatalf("comment %+v %v", comment, err)
	}
	_, err = session.CreateComment(ben1.You.ClientID, CommentRequest{Epoch: "e1", Rev: 0, From: 8, To: 13, Body: "x"}, commentWrite("gone"))
	wantCode(t, err, CodeTargetChanged)
	_, err = session.CreateComment(ben1.You.ClientID, CommentRequest{Epoch: "e1", Rev: 0, From: 8, To: 14, Body: "x"}, commentWrite("outside"))
	wantCode(t, err, CodeInvalidRequest)
	session.mu.Lock()
	session.log, session.logSizes = session.log[1:], session.logSizes[1:]
	session.mu.Unlock()
	_, err = session.CreateComment(ben1.You.ClientID, CommentRequest{Epoch: "e1", Rev: 0, From: 4, To: 7, Body: "x"}, commentWrite("old"))
	wantCode(t, err, CodeResyncRequired)
}

func TestKeptAndDroppedSuggestionsDoNotLoseComments(t *testing.T) {
	const text = "Intro. The sync is on Monday. End."
	for name, test := range map[string]struct {
		quote, replaced, insert string
		keep                    bool
		want                    string
		event                   bool
	}{
		"dropped":                    {"The sync is on Monday.", "The sync is on Monday.", "It moved.", false, "The sync is on Monday.", false},
		"same passage kept":          {"The sync is on Monday.", "The sync is on Monday.", "It moved.", true, "It moved.", false},
		"words kept inside":          {"sync", "The sync is on Monday.", "Our weekly sync moved.", true, "sync", true},
		"words gone":                 {"Monday", "The sync is on Monday.", "It moved.", true, "It moved.", true},
		"end of the passage":         {"on Monday", "Monday", "Tuesday", true, "on Tuesday", false},
		"start of the passage":       {"The sync is", "The", "Our weekly", true, "Our weekly sync is", false},
		"inside the passage":         {"The sync is on", "sync", "call", true, "The call is on", false},
		"overlaps the end":           {"Intro. The", "The sync", "Our call", true, "Intro. Our call", true},
		"deleted by the suggestion":  {"sync", "The sync is on Monday. ", "", true, "(detached)", true},
		"partly deleted":             {"The sync is on Monday", "Monday", "", true, "The sync is on ", false},
		"beside the kept suggestion": {"End.", "The sync is on Monday.", "It moved.", true, "End.", false},
	} {
		t.Run(name, func(t *testing.T) {
			journal := newMemJournal()
			session := newJournaledSession(text, journal)
			ana1 := open(t, session, ana, true)
			comment := addComment(t, session, ana1.You.ClientID, test.quote, "x")
			at := strings.Index(text, test.replaced)
			suggestion := addSuggestion(t, session, 0, at, at+len(test.replaced), test.insert)
			sub := subscribe(t, session, ana1)
			var err error
			if test.keep {
				// Keep only the step, so the restored page replays it.
				session.mu.Lock()
				session.journal = stepOnlyJournal{journal}
				session.mu.Unlock()
				_, err = session.Keep("e1", ana1.You.ClientID, suggestion.ID)
			} else {
				_, err = session.Drop("e1", ana1.You.ClientID, suggestion.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := commentedText(t, session, comment.ID); got != test.want {
				t.Fatalf("commented text %q, want %q", got, test.want)
			}
			if events := commentEvents(drain(sub)); (len(events) == 1) != test.event {
				t.Fatalf("events %+v, want one: %t", events, test.event)
			}
			if got := commentedText(t, journal.restore(t), comment.ID); got != test.want {
				t.Fatalf("after a restart %q, want %q", got, test.want)
			}
		})
	}
}

func TestCommentsFollowAChangeOnDisk(t *testing.T) {
	for name, test := range map[string]struct {
		before, quote string
		copy          int // which copy of quote is commented on
		after, want   string
		at            int // where the passage must be in after, when it is attached
	}{
		"text added before":           {"# Plan\n\nSync on Monday.\n", "Sync", 0, "# The plan\n\nSync on Monday.\n", "Sync", 12},
		"text added after":            {"Sync on Monday.\n", "Sync", 0, "Sync on Monday.\nMore.\n", "Sync", 0},
		"edited inside":               {"Sync on Monday at 10.\n", "Sync on Monday at 10.", 0, "Sync on Friday at 10.\n", "Sync on Friday at 10.", 0},
		"moved":                       {"Alpha\nBeta\nGamma\n", "Alpha", 0, "Beta\nGamma\nAlpha\n", "Alpha", 11},
		"moved behind an emoji":       {"Alpha\nBeta\n", "Beta", 0, "😀Beta\nAlpha\n", "Beta", 2},
		"rewritten":                   {"Alpha\nBeta\n", "Beta", 0, "Something else\n", "(detached)", 0},
		"file emptied":                {"Alpha\nBeta\n", "Beta", 0, "", "(detached)", 0},
		"second copy, text before":    {"- x\n- a\n- x\n", "x", 1, "Top\n- x\n- a\n- x\n", "x", 14},
		"copy added elsewhere":        {"x\nMiddle\n", "x", 0, "x\nMiddle\nAlso x\n", "x", 0},
		"moved and copied":            {"Alpha\nBeta\nGamma\n", "Alpha", 0, "Beta\nAlpha\nGamma\nAlpha\n", "(detached)", 0},
		"moved from between copies":   {"x\nBeta\nx\nGamma\n", "x", 1, "Beta\nx\nGamma!\n", "(detached)", 0},
		"one of two copies removed":   {"foo\nfoo\n", "foo", 0, "foo\n", "(detached)", 0},
		"a copy added beside it":      {"foo\n", "foo", 0, "foo\nfoo\n", "(detached)", 0},
		"between two repeated copies": {"a\nfoo\nb\nfoo\n", "foo", 1, "a\nfoo\nb\n", "(detached)", 0},
	} {
		t.Run(name, func(t *testing.T) {
			journal := newMemJournal()
			session := newJournaledSession(test.before, journal)
			ana1 := open(t, session, ana, true)
			from := strings.Index(test.before, test.quote)
			for range test.copy {
				from += 1 + strings.Index(test.before[from+1:], test.quote)
			}
			comment, err := session.CreateComment(ana1.You.ClientID, CommentRequest{Epoch: "e1", From: from, To: from + len(test.quote), Body: "x"}, commentWrite("k"))
			if err != nil {
				t.Fatal(err)
			}
			sub := subscribe(t, session, ana1)
			// The state after the import cannot be kept, so the restored page replays the step.
			session.mu.Lock()
			session.journal = stepOnlyJournal{journal}
			session.mu.Unlock()
			if _, changed, err := session.ImportDisk(test.after); err != nil || !changed {
				t.Fatalf("import %t %v", changed, err)
			}
			for name, session := range map[string]*Session{"live": session, "restored": journal.restore(t)} {
				if got := commentedText(t, session, comment.ID); got != test.want {
					t.Fatalf("%s: commented text %q, want %q", name, got, test.want)
				}
				if test.want == "(detached)" {
					continue
				}
				if got := *open(t, session, ben, true).Comments[0].From; got != test.at {
					t.Fatalf("%s: at %d, want %d", name, got, test.at)
				}
			}
			if events := commentEvents(drain(sub)); test.want == "(detached)" && (len(events) != 1 || !events[0].Comment.Detached) {
				t.Fatalf("events %+v", events)
			}
		})
	}
}

func TestDiskChangeKeepsUnsavedStepsAndTheirComments(t *testing.T) {
	session, _ := newTestSession("One\nTwo\nThree\n")
	ana1 := open(t, session, ana, true)
	mustStep(t, session, ana1.You.ClientID, 0, "a1", `[8,[0,"New "],6]`)
	comment := addComment(t, session, ana1.You.ClientID, "New Three", "x")
	if _, _, err := session.ImportDisk("Zero\nOne\nTwo\nThree\n"); err != nil {
		t.Fatal(err)
	}
	if got := commentedText(t, session, comment.ID); got != "New Three" {
		t.Fatalf("commented text %q in %q", got, session.State().Text)
	}
}

func TestCommentsSurviveARestart(t *testing.T) {
	journal := newMemJournal()
	session := newJournaledSession("one two three", journal)
	ana1, ben1 := open(t, session, ana, true), open(t, session, ben, true)
	mustStep(t, session, ana1.You.ClientID, 0, "a1", `[[0,"x "],13]`)
	early := addComment(t, session, ana1.You.ClientID, "one", "early")
	mustStep(t, session, ana1.You.ClientID, 1, "a2", `[[0,"y "],15]`)
	late := addComment(t, session, ana1.You.ClientID, "two", "late")
	gone := addComment(t, session, ana1.You.ClientID, "three", "gone")
	removed := addComment(t, session, ana1.You.ClientID, "x", "removed")
	mustStep(t, session, ana1.You.ClientID, 2, "a3", `[[0,"z "],12,[5]]`)
	if _, err := session.ReplyComment(ben1.You.ClientID, early.ID, "reply", commentWrite("r")); err != nil {
		t.Fatal(err)
	}
	mustStep(t, session, ana1.You.ClientID, 3, "a4", `[[0,"w "],14]`)
	if err := session.DeleteCommentMessage(ana1.You.ClientID, removed.ID, removed.Messages[0].ID); err != nil {
		t.Fatal(err)
	}

	restored := journal.restore(t)
	snapshot := open(t, restored, ben, true)
	if len(snapshot.Comments) != 3 || snapshot.Comments[0].ID != early.ID || snapshot.Comments[2].ID != gone.ID || !snapshot.Comments[0].Messages[1].Mine {
		t.Fatalf("comments %+v", snapshot.Comments)
	}
	for id, want := range map[string]string{early.ID: "one", late.ID: "two", gone.ID: "(detached)"} {
		if got := commentedText(t, restored, id); got != want {
			t.Fatalf("%s: %q, want %q", id, got, want)
		}
	}
	// A reply sent again after the restart is not added twice.
	if reply, err := restored.ReplyComment(snapshot.You.ClientID, early.ID, "reply", commentWrite("r")); err != nil || len(reply.Messages) != 2 {
		t.Fatalf("retry %+v %v", reply, err)
	}
	// Comments keep mapping, and a second restart from a state that holds them does too.
	restored.mu.Lock()
	_ = restored.saveState()
	restored.mu.Unlock()
	mustStep(t, restored, snapshot.You.ClientID, 4, "b1", `[[0,"v "],16]`)
	if got := commentedText(t, journal.restore(t), late.ID); got != "two" {
		t.Fatalf("after a second restart %q", got)
	}
}

func TestCommentIsRefusedWhenItCannotBeKept(t *testing.T) {
	journal := newMemJournal()
	session := newJournaledSession("one two", journal)
	ana1 := open(t, session, ana, true)
	comment := addComment(t, session, ana1.You.ClientID, "two", "x")
	journal.failComments = true
	before := session.State().Seq
	write := commentWrite("w")
	_, err := session.CreateComment(ana1.You.ClientID, CommentRequest{Epoch: "e1", From: 0, To: 3, Body: "y"}, write)
	wantCode(t, err, CodeNotebookUnavailable)
	_, err = session.ReplyComment(ana1.You.ClientID, comment.ID, "y", commentWrite("r"))
	wantCode(t, err, CodeNotebookUnavailable)
	_, err = session.ResolveComment(ana1.You.ClientID, comment.ID, true, commentWrite("s"))
	wantCode(t, err, CodeNotebookUnavailable)
	wantCode(t, session.DeleteCommentMessage(ana1.You.ClientID, comment.ID, comment.Messages[0].ID), CodeNotebookUnavailable)
	snapshot := open(t, session, ana, true)
	if session.State().Seq != before || len(snapshot.Comments) != 1 || snapshot.Comments[0].Resolved || len(snapshot.Comments[0].Messages) != 1 {
		t.Fatalf("a refused write changed the page: %+v", snapshot.Comments)
	}
	// The same request goes through once the store is back.
	journal.failComments = false
	if _, err := session.CreateComment(ana1.You.ClientID, CommentRequest{Epoch: "e1", From: 0, To: 3, Body: "y"}, write); err != nil {
		t.Fatal(err)
	}
}

// Without the kept page state, a comment is placed only where its text is the one copy it was.
func TestCommentsAreFoundAgainInARebuiltSession(t *testing.T) {
	journal := newMemJournal()
	session := newJournaledSession("Alpha beta. Gamma, gamma. "+strings.Repeat("long ", 1000), journal)
	ana1 := open(t, session, ana, true)
	found := addComment(t, session, ana1.You.ClientID, "beta", "x")
	repeats := addComment(t, session, ana1.You.ClientID, "amma", "x")
	copied := addComment(t, session, ana1.You.ClientID, "Alpha", "x")
	missing := addComment(t, session, ana1.You.ClientID, "Gamma,", "x")
	long := addComment(t, session, ana1.You.ClientID, "gamma. ", "x")
	rebuilt := NewSession(Options{Epoch: "e1", Text: "Alpha Alpha. 😀 beta. gamma. \n", Clock: newManualClock(), Comments: journal.keptComments(t)})
	for id, want := range map[string]string{found.ID: "beta", repeats.ID: "(detached)", copied.ID: "(detached)", missing.ID: "(detached)", long.ID: "gamma. "} {
		if got := commentedText(t, rebuilt, id); got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	if comments := open(t, rebuilt, ana, true).Comments; len(comments) != 5 || *comments[0].From != 16 {
		t.Fatalf("comments %+v", comments)
	}
}

// People type and comment at once. Every client that maps each comment itself, as the contract says,
// ends with the ranges the server has, and a restart gives the same.
func TestConcurrentTypingWithComments(t *testing.T) {
	journal := newMemJournal()
	session := NewSession(Options{Epoch: "e1", Text: "The quick brown fox 😀 jumps.", NewID: counterID(""), Journal: journal})
	watcher := open(t, session, cy, true)
	comments := map[string]PageComment{}
	sub, err := session.Subscribe(watcher.You.ClientID, "e1", watcher.Seq)
	if err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	for n, user := range []User{ana, ben} {
		snapshot := open(t, session, user, true)
		wait.Add(1)
		go func() {
			defer wait.Done()
			for i := range 30 {
				for {
					state := session.State()
					length := utf16Len(state.Text)
					at := []int{0, 4, 10, 19, length}[(i+n)%5]
					changes := ChangeSet{{Keep: at}, {Replace: true, Insert: []string{user.Name}}, {Keep: length - at}}
					_, err := session.Step(StepsRequest{Epoch: "e1", BaseRev: state.Rev, ClientID: snapshot.You.ClientID, StepID: fmt.Sprint("s", i), Changes: changes})
					if ErrorCode(err) == CodeStaleRev {
						continue
					}
					if err != nil && ErrorCode(err) != CodeInvalidChanges {
						t.Error(err)
					}
					break
				}
				if i%6 == 0 {
					state := session.State()
					if _, err := session.CreateComment(snapshot.You.ClientID, CommentRequest{Epoch: "e1", Rev: state.Rev, From: 4, To: 9, Body: "x"}, commentWrite(fmt.Sprint(user.ID, i))); err != nil && ErrorCode(err) != CodeInvalidRequest {
						t.Error(err)
					}
				}
			}
		}()
	}
	wait.Wait()
	for _, event := range drain(sub) {
		switch data := event.Data.(type) {
		case StepsEvent:
			for id, comment := range comments {
				if comment.Detached {
					continue
				}
				from, to := mapRange(data.Steps[0].Changes, *comment.From, *comment.To)
				comment.From, comment.To = &from, &to
				comments[id] = comment
			}
		case CommentEvent:
			comments[data.Comment.ID] = data.Comment
		}
	}
	final, restored := open(t, session, cy, true), open(t, journal.restore(t), cy, true)
	if len(final.Comments) == 0 || len(final.Comments) != len(comments) || len(restored.Comments) != len(comments) {
		t.Fatalf("%d comments on the page, %d restored, %d mapped by a client", len(final.Comments), len(restored.Comments), len(comments))
	}
	place := func(comments []PageComment) []string {
		var out []string
		for _, comment := range comments {
			if comment.Detached {
				out = append(out, comment.ID+" detached")
				continue
			}
			out = append(out, fmt.Sprint(comment.ID, *comment.From, *comment.To))
		}
		slices.Sort(out)
		return out
	}
	var mapped []PageComment
	for _, comment := range comments {
		mapped = append(mapped, comment)
	}
	if want, got := place(final.Comments), place(mapped); !slices.Equal(want, got) {
		t.Fatalf("a client has %v, the server %v", got, want)
	}
	if want, got := place(final.Comments), place(restored.Comments); !slices.Equal(want, got) {
		t.Fatalf("restored %v, want %v", got, want)
	}
}
