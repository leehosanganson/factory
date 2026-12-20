package restjobs

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

type discussionStore interface {
	ThreadStore
	EntryStore
	ClaimNextAttempt() (AttemptClaim, error)
	FinishAttempt(AttemptHandle, Status) error
}

func checkThreadComments(t *testing.T, s discussionStore) {
	ctx := context.Background()
	ticket, _, err := s.CreateTicketAs("ticket", "alice", Ticket{Task: "Private", Repository: "widget"})
	if err != nil {
		t.Fatal(err)
	}
	c := Comment{ThreadID: ticket.Thread.ID, Author: "alice", Body: "\x00Hello\n\tthere\x7f", Key: "first", CanStart: true}
	entry, err := s.AddComment(ctx, c)
	if err != nil || entry.JobID != "" || entry.Body != "Hello\n\tthere" || entry.Delivery != "none" {
		t.Fatalf("todo comment %+v %v", entry, err)
	}
	again, err := s.AddComment(ctx, c)
	if err != nil || again.ID != entry.ID {
		t.Fatalf("replay %+v %v", again, err)
	}
	c.Body = "changed"
	if _, err := s.AddComment(ctx, c); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("key reuse %v", err)
	}
	c.Author = "bob"
	c.Body = strings.Repeat("界", 4000)
	if _, err := s.AddComment(ctx, c); err != nil {
		t.Fatal(err)
	}
	c.Body += "a"
	if _, err := s.AddComment(ctx, c); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("oversize: %v", err)
	}
	entries, err := s.ThreadComments(ctx, c.ThreadID)
	if err != nil || len(entries) != 2 || entries[0].ID != entry.ID || entries[1].Author != "bob" {
		t.Fatalf("comments: %d %v", len(entries), err)
	}
	thread, _, err := s.AdmitThreadAs("run", "alice", Request{Repository: "widget", Task: "private"})
	if err != nil {
		t.Fatal(err)
	}
	c = Comment{ThreadID: thread.Thread.ID, Key: "first", Author: "alice", Body: "more", CanStart: true}
	claim, err := s.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	note, err := s.AddComment(ctx, c)
	if err != nil || note.JobID != "" || note.Delivery != "next_run" {
		t.Fatalf("running %+v %v", note, err)
	}
	if err := s.FinishAttempt(claim.Attempt, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	c.Author = "bob"
	if note, err = s.AddComment(ctx, c); err != nil || note.JobID != "" || note.Delivery != "none" {
		t.Fatalf("teammate %+v %v", note, err)
	}
	c.Author = "alice"
	c.Key = "second"
	c.Agent = "codex"
	answer, err := s.AddComment(ctx, c)
	if err != nil || answer.JobID == "" {
		t.Fatalf("answer %+v %v", answer, err)
	}
	again, err = s.AddComment(ctx, c)
	if err != nil || again.JobID != answer.JobID {
		t.Fatalf("answer replay %+v %v", again, err)
	}
	got, err := s.GetThread(c.ThreadID)
	if err != nil || len(got.Jobs) != 2 || got.Jobs[0].ID != claim.Job.ID || got.Jobs[1].Request.Task != c.Body || got.Jobs[1].Request.Agent != "codex" {
		t.Fatalf("membership %+v %v", got, err)
	}
}
func TestThreadCommentsMemory(t *testing.T) { checkThreadComments(t, testManager(t, testConfig())) }
func TestThreadCommentsSQLite(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "comments.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	checkThreadComments(t, store)
	if _, err := store.db.Exec(`DELETE FROM factory_threads`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM factory_thread_entries`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("cascade left %d comments: %v", n, err)
	}
}
func TestPostgresThreadComments(t *testing.T) { checkThreadComments(t, postgresTicketStore(t)) }
