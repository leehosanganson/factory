package restapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
)

const commentsPath = livePath + "/comments"

func commentBody(epoch string, rev, from, to int, body string) string {
	data, _ := json.Marshal(livepage.CommentRequest{Epoch: epoch, Rev: rev, From: from, To: to, Body: body})
	return string(data)
}

// postComment sends one comment write that must be accepted.
func (x *liveHarness) postComment(user, path, key, body string, wantStatus int) livepage.PageComment {
	x.t.Helper()
	status, _, data := x.send(user, http.MethodPost, path, key, body)
	if status != wantStatus {
		x.t.Fatalf("POST %s as %s: %d %s, want %d", path, user, status, data, wantStatus)
	}
	var comment livepage.PageComment
	decodeStrict(x.t, data, &comment)
	return comment
}

func commentOf(t *testing.T, frame sseFrame) livepage.CommentEvent {
	t.Helper()
	if frame.event != livepage.EventComment || frame.id == "" {
		t.Fatalf("event %s id %q %s, want a comment with an id", frame.event, frame.id, frame.data)
	}
	var event livepage.CommentEvent
	decodeStrict(t, frame.data, &event)
	return event
}

func TestPageCommentRoutesReachEveryoneOnThePage(t *testing.T) {
	x := newLiveHarness(t, "Hello 😀 world\n")
	admin, alice := x.open("admin"), x.open("alice")
	if admin.Comments == nil || len(admin.Comments) != 0 {
		t.Fatalf("comments %v, want an empty list", admin.Comments)
	}
	adminStream, aliceStream := x.streamFor("admin", admin), x.streamFor("alice", alice)
	// Every change reaches both, each told which messages are their own.
	expect := func(messages int, resolved bool) {
		t.Helper()
		for user, stream := range map[string]*liveStream{"admin": adminStream, "alice": aliceStream} {
			event := commentOf(t, stream.next())
			if len(event.Comment.Messages) != messages || event.Comment.Resolved != resolved {
				t.Fatalf("%s got %+v", user, event)
			}
			for _, message := range event.Comment.Messages {
				if message.Mine != (message.Author == user) {
					t.Fatalf("%s got mine=%t for %s", user, message.Mine, message.Author)
				}
			}
		}
	}

	comment := x.postComment("alice", commentsPath, "c1", commentBody(alice.Epoch, 0, 6, 8, "Which one?"), http.StatusCreated)
	if comment.Quote != "😀" || *comment.From != 6 || *comment.To != 8 || !comment.Messages[0].Mine || comment.Messages[0].AuthorName == "" {
		t.Fatalf("comment %+v", comment)
	}
	expect(1, false)
	path := commentsPath + "/" + comment.ID
	reply := x.postComment("admin", path+"/replies", "r1", `{"body":"This one."}`, http.StatusCreated)
	if len(reply.Messages) != 2 || reply.Messages[0].Mine || !reply.Messages[1].Mine {
		t.Fatalf("reply %+v", reply)
	}
	expect(2, false)
	if resolved := x.postComment("admin", path+"/resolve", "s1", "{}", http.StatusOK); !resolved.Resolved || resolved.ResolvedByName == "" {
		t.Fatalf("resolved %+v", resolved)
	}
	expect(2, true)
	if snapshot := x.open("alice"); len(snapshot.Comments) != 1 || !snapshot.Comments[0].Resolved || !snapshot.Comments[0].Messages[0].Mine || snapshot.Comments[0].Messages[1].Mine {
		t.Fatalf("snapshot %+v", snapshot.Comments)
	}
	// Neither the resolve nor the reopen needs a body.
	if reopened := x.postComment("alice", path+"/reopen", "o1", "", http.StatusOK); reopened.Resolved || reopened.ResolvedByName != "" {
		t.Fatalf("reopened %+v", reopened)
	}
	expect(2, false)

	status, _, data := x.send("alice", http.MethodDelete, path+"/messages/"+reply.Messages[1].ID, "", "")
	wantLiveError(t, status, data, http.StatusForbidden, livepage.CodeForbidden)
	if status, _, data = x.send("admin", http.MethodDelete, path+"/messages/"+reply.Messages[1].ID, "", ""); status != http.StatusNoContent || len(data) != 0 {
		t.Fatalf("delete %d %s", status, data)
	}
	expect(1, false)
	status, _, data = x.send("admin", http.MethodDelete, path+"/messages/"+reply.Messages[1].ID, "", "")
	wantLiveError(t, status, data, http.StatusNotFound, livepage.CodeNotFound)
	if status, _, data = x.send("alice", http.MethodDelete, path+"/messages/"+reply.Messages[0].ID, "", ""); status != http.StatusNoContent {
		t.Fatalf("delete %d %s", status, data)
	}
	for _, stream := range []*liveStream{adminStream, aliceStream} {
		if frame := stream.next(); frame.event != livepage.EventCommentRemoved || string(frame.data) != `{"id":"`+comment.ID+`"}` || frame.id == "" {
			t.Fatalf("event %s %q %s", frame.event, frame.id, frame.data)
		}
	}
	status, _, data = x.send("admin", http.MethodPost, path+"/replies", "r2", `{"body":"late"}`)
	wantLiveError(t, status, data, http.StatusNotFound, livepage.CodeNotFound)
	if text, _ := x.pages.fakePages.pages["plan/pages/welcome.md"]; text != "Hello 😀 world\n" {
		t.Fatalf("a comment changed the file: %q", text)
	}
}

func TestPageCommentWritesAreIdempotent(t *testing.T) {
	x := newLiveHarness(t, "Hello world\n")
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	body := commentBody(admin.Epoch, 0, 6, 11, "x")
	comment := x.postComment("admin", commentsPath, "c1", body, http.StatusCreated)
	x.step("admin", admin, 0, "s1", `[[0,"Oh. "],12]`)
	if again := x.postComment("admin", commentsPath, "c1", body, http.StatusCreated); again.ID != comment.ID || *again.From != 10 {
		t.Fatalf("retry %+v", again)
	}
	replies := commentsPath + "/" + comment.ID + "/replies"
	x.postComment("admin", replies, "r1", `{"body":"y"}`, http.StatusCreated)
	if again := x.postComment("admin", replies, "r1", `{"body":"y"}`, http.StatusCreated); len(again.Messages) != 2 {
		t.Fatalf("reply retry %+v", again)
	}
	status, _, data := x.send("admin", http.MethodPost, replies, "r1", `{"body":"z"}`)
	wantLiveError(t, status, data, http.StatusConflict, livepage.CodeIdempotencyConflict)
	status, _, data = x.send("admin", http.MethodPost, commentsPath+"/"+comment.ID+"/resolve", "r1", `{}`)
	wantLiveError(t, status, data, http.StatusConflict, livepage.CodeIdempotencyConflict)
	// Another person's key is their own.
	x.open("alice")
	x.postComment("alice", replies, "r1", `{"body":"z"}`, http.StatusCreated)
	var events []string
	for range 4 {
		events = append(events, stream.next().event)
	}
	if got := strings.Join(events, " "); got != "comment steps comment comment" {
		t.Fatalf("events %s", got)
	}
}

func TestPageCommentRefusals(t *testing.T) {
	x := newLiveHarness(t, "Hello world\n")
	good := commentBody("e", 0, 0, 5, "x")
	status, _, data := x.send("admin", http.MethodPost, commentsPath, "k0", good)
	wantLiveError(t, status, data, http.StatusNotFound, livepage.CodeNotFound)
	admin := x.open("admin")
	// The page is open, but not by this person.
	status, _, data = x.send("alice", http.MethodPost, commentsPath, "k0", good)
	wantLiveError(t, status, data, http.StatusNotFound, livepage.CodeNotFound)
	comment := x.postComment("admin", commentsPath, "c", commentBody(admin.Epoch, 0, 0, 5, "x"), http.StatusCreated)
	replies := commentsPath + "/" + comment.ID + "/replies"
	for i, test := range []struct {
		path, key, body string
		status          int
		code            string
	}{
		{commentsPath, "", commentBody(admin.Epoch, 0, 0, 5, "x"), 400, livepage.CodeInvalidRequest},
		{commentsPath, "k", good, 409, livepage.CodeEpochChanged},
		{commentsPath, "k", commentBody(admin.Epoch, 0, 0, 50, "x"), 400, livepage.CodeInvalidRequest},
		{commentsPath, "k", commentBody(admin.Epoch, 0, 0, 5, strings.Repeat("x", 4001)), 400, livepage.CodeInvalidRequest},
		{commentsPath, "k", `{"epoch":"` + admin.Epoch + `","rev":0,"from":0,"to":5,"body":"x","quote":"no"}`, 400, livepage.CodeInvalidRequest},
		{commentsPath, "k", ``, 400, livepage.CodeInvalidRequest},
		{replies, "", `{"body":"x"}`, 400, livepage.CodeInvalidRequest},
		{replies, "k", `{"body":" "}`, 400, livepage.CodeInvalidRequest},
		{commentsPath + "/pc-none/replies", "k", `{"body":"x"}`, 404, livepage.CodeNotFound},
		{commentsPath + "/pc-none/resolve", "k", `{}`, 404, livepage.CodeNotFound},
		{commentsPath + "/" + comment.ID + "/resolve", "", `{}`, 400, livepage.CodeInvalidRequest},
		{commentsPath + "/" + comment.ID + "/resolve", "k", `{"resolved":true}`, 400, livepage.CodeInvalidRequest},
	} {
		status, _, data := x.send("admin", http.MethodPost, test.path, test.key, test.body)
		t.Log(i, string(data))
		wantLiveError(t, status, data, test.status, test.code)
	}
	for n := 1; n < livepage.MaxCommentMessages; n++ {
		x.postComment("admin", replies, fmt.Sprint("r", n), `{"body":"x"}`, http.StatusCreated)
	}
	status, _, data = x.send("admin", http.MethodPost, replies, "over", `{"body":"x"}`)
	wantLiveError(t, status, data, http.StatusConflict, livepage.CodeCommentLimit)
}

// A person who may only read sees the comments and their changes, and one who loses the right to edit
// is refused on the next write.
func TestReadersSeePageCommentsButCannotWriteThem(t *testing.T) {
	x := newLiveHarness(t, "Hello world\n")
	admin, alice := x.open("admin"), x.open("alice")
	comment := x.postComment("alice", commentsPath, "c1", commentBody(alice.Epoch, 0, 0, 5, "x"), http.StatusCreated)
	x.handler.live.canEdit = func(principal string) bool { return principal != "alice" }
	path := commentsPath + "/" + comment.ID
	for _, test := range []struct{ method, path, body string }{
		{http.MethodPost, commentsPath, commentBody(alice.Epoch, 0, 0, 5, "y")},
		{http.MethodPost, path + "/replies", `{"body":"y"}`},
		{http.MethodPost, path + "/resolve", `{}`},
		{http.MethodPost, path + "/reopen", `{}`},
		{http.MethodDelete, path + "/messages/" + comment.Messages[0].ID, ""},
	} {
		status, _, data := x.send("alice", test.method, test.path, "k", test.body)
		wantLiveError(t, status, data, http.StatusForbidden, livepage.CodeReadOnly)
	}
	reader := x.open("alice")
	if len(reader.Comments) != 1 || !reader.Comments[0].Messages[0].Mine {
		t.Fatalf("comments %+v", reader.Comments)
	}
	stream := x.streamFor("alice", reader)
	x.postComment("admin", path+"/replies", "r", `{"body":"z"}`, http.StatusCreated)
	if event := commentOf(t, stream.next()); len(event.Comment.Messages) != 2 {
		t.Fatalf("event %+v", event)
	}
	_ = admin
}

func TestPageCommentsFollowTheFileOnDisk(t *testing.T) {
	x := newLiveHarness(t, "Alpha\nBeta\n")
	admin := x.open("admin")
	beta := x.postComment("admin", commentsPath, "c1", commentBody(admin.Epoch, 0, 6, 10, "x"), http.StatusCreated)
	alpha := x.postComment("admin", commentsPath, "c2", commentBody(admin.Epoch, 0, 0, 5, "x"), http.StatusCreated)
	// The file is read again when the page is next saved.
	x.pages.setDisk("Top 😀\nBeta\n")
	x.mustStep("admin", admin, 0, "s1", `[11,[0,"End\n"]]`)
	x.save("admin", admin, "save-1")
	snapshot := x.open("admin")
	if len(snapshot.Comments) != 2 || snapshot.Comments[0].ID != beta.ID || *snapshot.Comments[0].From != 7 || snapshot.Comments[0].Detached {
		t.Fatalf("comments %+v", snapshot.Comments)
	}
	if got := snapshot.Comments[1]; got.ID != alpha.ID || !got.Detached || got.From != nil || got.Quote != "Alpha" {
		t.Fatalf("comment %+v", got)
	}
}

func sqliteLiveStore(t *testing.T, path string) *restjobs.SQLiteStore {
	t.Helper()
	store, err := restjobs.OpenSQLiteStore(path, restjobs.Config{QueueCapacity: 16, MaxConcurrentJobs: 1, MaxRecords: 50, MaxEventsPerJob: 20, MaxTaskBytes: 32 << 10})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	return store
}

// Comments survive an API restart and a page everyone left, are never written into the file, and
// follow what happened to the file while no one had the page open.
func TestPageCommentsSurviveRestartAndClosedPages(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "jobs.db")
	pages := &recordingPages{fakePages: &fakePages{pages: map[string]string{"plan/pages/welcome.md": "one two\ntwo three\n"}}}
	store := sqliteLiveStore(t, path)
	first := newStoredLiveHarness(t, store, pages, &fakeResults{})
	admin := first.open("admin")
	// The second "two", so finding it by its text alone would not do.
	comment := first.postComment("admin", commentsPath, "c1", commentBody(admin.Epoch, 0, 8, 11, "x"), http.StatusCreated)
	first.mustStep("admin", admin, 0, "s1", `[[0,"zero "],18]`)
	stopLive(first)
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}

	store = sqliteLiveStore(t, path)
	second := newStoredLiveHarness(t, store, pages, &fakeResults{})
	again := second.open("admin")
	if again.Epoch != admin.Epoch || len(again.Comments) != 1 || *again.Comments[0].From != 13 || !again.Comments[0].Messages[0].Mine {
		t.Fatalf("after the restart %+v", again.Comments)
	}
	if retried := second.postComment("admin", commentsPath, "c1", commentBody(admin.Epoch, 0, 8, 11, "x"), http.StatusCreated); retried.ID != comment.ID {
		t.Fatalf("a retry after the restart made %+v", retried)
	}
	if status, _, data := second.send("admin", http.MethodPost, livePath+"/save", "save", `{"epoch":"`+again.Epoch+`"}`); status != http.StatusOK {
		t.Fatalf("save %d %s", status, data)
	}
	drop := func(x *delegationHarness, client string) {
		t.Helper()
		live := x.handler.live.lookup("plan", "pages/welcome.md")
		if live == nil {
			t.Fatal("no session")
		}
		live.session.Leave(client)
		// The first call saves a page that took a change from disk; the second then closes it.
		x.handler.dropLiveIfIdle(live)
		x.handler.dropLiveIfIdle(live)
		if x.handler.live.lookup("plan", "pages/welcome.md") != nil {
			t.Fatal("the session is still open")
		}
	}
	drop(second, again.You.ClientID)
	if text := pages.fakePages.pages["plan/pages/welcome.md"]; text != "zero one two\ntwo three\n" {
		t.Fatalf("file %q", text)
	}
	pages.setDisk("two\nzero one two\ntwo three\n")
	reopened := second.open("admin")
	if len(reopened.Comments) != 1 || reopened.Comments[0].Detached || *reopened.Comments[0].From != 17 {
		t.Fatalf("after a change to the closed page %+v", reopened.Comments)
	}
	// Once the last comment is gone, a closed page leaves nothing behind.
	if status, _, data := second.send("admin", http.MethodDelete, commentsPath+"/"+comment.ID+"/messages/"+comment.Messages[0].ID, "", ""); status != http.StatusNoContent {
		t.Fatalf("delete %d %s", status, data)
	}
	drop(second, reopened.You.ClientID)
	if _, found, err := store.LoadLivePage("plan", "pages/welcome.md"); err != nil || found {
		t.Fatalf("kept state %t %v", found, err)
	}
	if rows, err := store.ListLivePageComments("plan", "pages/welcome.md"); err != nil || len(rows) != 0 {
		t.Fatalf("rows %s %v", rows, err)
	}
}

type failingCommentStore struct {
	*restjobs.SQLiteStore
	fail bool
}

func (s *failingCommentStore) SaveLivePageComment(notebook, page, id string, comment json.RawMessage) error {
	if s.fail {
		return errors.New("disk full")
	}
	return s.SQLiteStore.SaveLivePageComment(notebook, page, id, comment)
}

func TestPageCommentIsRefusedWhenTheStoreFails(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store := &failingCommentStore{SQLiteStore: sqliteLiveStore(t, filepath.Join(dir, "jobs.db")), fail: true}
	pages := &recordingPages{fakePages: &fakePages{pages: map[string]string{"plan/pages/welcome.md": "one two\n"}}}
	x := newStoredLiveHarness(t, store, pages, &fakeResults{})
	admin := x.open("admin")
	body := commentBody(admin.Epoch, 0, 0, 3, "x")
	status, _, data := x.send("admin", http.MethodPost, commentsPath, "c1", body)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("answer %d %s", status, data)
	}
	if got := x.open("admin"); len(got.Comments) != 0 {
		t.Fatalf("comments %+v", got.Comments)
	}
	store.fail = false
	x.postComment("admin", commentsPath, "c1", body, http.StatusCreated)
}
