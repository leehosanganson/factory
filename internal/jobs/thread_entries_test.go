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
	c.Body = "idle teammate"
	if note, err = s.AddComment(ctx, c); err != nil || note.JobID != "" || note.Delivery != "none" {
		t.Fatalf("teammate %+v %v", note, err)
	}
	c.Author = "alice"
	c.Body = "the task"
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
	// Named agents on PostgreSQL must be claimed by a matching Worker.
	claimNamed := func(id string) (AttemptClaim, error) {
		if pg, ok := s.(*PostgresStore); ok {
			return pg.ClaimRemoteAttemptWithHarness(ctx, id, "worker-one", "boot-one", []string{"widget"}, false, []string{"codex"}, []HarnessSelection{{Agent: "codex", Revision: 1, Provider: "local", Model: "test"}})
		}
		return s.ClaimNextAttempt()
	}
	next, err := claimNamed("claim-second")
	if err != nil || next.Job.ID != answer.JobID || next.Job.Request.Task != c.Body || next.Job.Comments == nil {
		t.Fatalf("claim %+v: %v", next, err)
	}
	notes := next.Job.Comments.Notes
	if len(notes) != 2 || notes[0].Role != "submitter" || notes[0].Body != "more" || notes[1].Role != "teammate" || notes[1].Body != "idle teammate" {
		t.Fatalf("notes %+v", notes)
	}
	entries, err = s.ThreadComments(ctx, c.ThreadID)
	if err != nil || len(entries) != 3 || entries[2].JobID != answer.JobID || entries[2].DeliveredJobID != "" {
		t.Fatalf("entries %+v: %v", entries, err)
	}
	for _, e := range entries[:2] {
		if e.Delivery != "delivered" || e.DeliveredJobID != answer.JobID || e.JobID != "" {
			t.Fatalf("delivery %+v", e)
		}
	}
	if err := s.FinishAttempt(next.Attempt, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	c.Key = "third"
	if _, err := s.AddComment(ctx, c); err != nil {
		t.Fatal(err)
	}
	third, err := claimNamed("claim-third")
	if err != nil || third.Job.Comments != nil {
		t.Fatalf("repeated comments: %+v %v", third.Job.Comments, err)
	}
	if err := s.FinishAttempt(third.Attempt, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{strings.Repeat("界", 3000), "newest"} {
		if _, err := s.AddComment(ctx, Comment{ThreadID: c.ThreadID, Author: "bob", Key: body[:3], Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	// Assigned only now, so that the notes above wait for a run instead of starting one.
	if _, err := s.AssignThreadOwnerAs(c.ThreadID, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	c.Key = "fourth"
	if _, err := s.AddComment(ctx, c); err != nil {
		t.Fatal(err)
	}
	fourth, err := claimNamed("claim-fourth")
	comments := fourth.Job.Comments
	if err != nil || comments == nil || comments.Omitted != 1 || len(comments.Notes) != 1 || comments.Notes[0].Role != "owner" || comments.Notes[0].Body != "newest" {
		t.Fatalf("capped: %+v %v", comments, err)
	}
	entries, err = s.ThreadComments(ctx, c.ThreadID)
	if err != nil || len(entries) != 7 || entries[4].Delivery != "omitted" || entries[4].DeliveredJobID != "" || entries[5].DeliveredJobID != fourth.Job.ID {
		t.Fatalf("capped delivery %d %v", len(entries), err)
	}

}
func checkSteerNotes(t *testing.T, s discussionStore) {
	ctx := t.Context()
	thread, _, err := s.AdmitThreadAs("steer-run", "alice", Request{Repository: "widget", Task: "edit"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	c := Comment{ThreadID: thread.Thread.ID, Key: "steer", Author: "alice", Body: "@codex <blue> FACTORY-ASK-test", SteerJobID: first.Job.ID, Directory: MentionDirectory{{Mention: Mention{Kind: "agent", ID: "codex"}}}, Reply: &ReplyPolicy{Repository: "widget", ReadyAgents: []string{"codex"}}}
	denied := c
	denied.Author = "bob"
	if _, err := s.AddComment(ctx, denied); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("teammate: %v", err)
	}
	note, err := s.AddComment(ctx, c)
	if err != nil || note.Kind != "steer_note" || note.Delivery != "next_run" || note.JobID != "" || note.DeliveredJobID != "" {
		t.Fatalf("posted: %+v %v", note, err)
	}
	if replies, err := s.ThreadReplies(ctx, c.ThreadID); err != nil || len(replies) != 0 {
		t.Fatalf("started replies: %+v %v", replies, err)
	}
	// Fill the next prompt. A steer note must wait, not turn into an omitted comment.
	if _, err := s.AddComment(ctx, Comment{ThreadID: c.ThreadID, Author: "bob", Key: "full", Body: strings.Repeat("界", 2730)}); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishAttempt(first.Attempt, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	stale := c
	stale.Key = "stale"
	if _, err := s.AddComment(ctx, stale); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("stale steer: %v", err)
	}
	for _, key := range []string{"full", "deliver", "after"} {
		task := Comment{ThreadID: c.ThreadID, Author: "alice", Key: key, Body: "continue", CanStart: true, Agent: "codex"}
		if _, err := s.AddComment(ctx, task); err != nil {
			t.Fatal(err)
		}
		claim := func() AttemptClaim {
			var result AttemptClaim
			var err error
			if pg, ok := s.(*PostgresStore); ok {
				result, err = pg.ClaimRemoteAttemptWithHarness(ctx, "claim-"+key, "worker-one", "boot-one", []string{"widget"}, false, []string{"codex"}, []HarnessSelection{{Agent: "codex", Revision: 1, Provider: "local", Model: "test"}})
			} else {
				result, err = s.ClaimNextAttempt()
			}
			if err != nil {
				t.Fatal(err)
			}
			return result
		}
		next := claim()
		replay, err := s.AddComment(ctx, c)
		if err != nil || replay.ID != note.ID || replay.Kind != "steer_note" {
			t.Fatalf("replay: %+v %v", replay, err)
		}
		prompt := next.Job.Comments.Prompt("task")
		switch key {
		case "full":
			if replay.Delivery != "next_run" || strings.Contains(prompt, "blue") {
				t.Fatal("lost deferred steer")
			}
		case "deliver":
			if replay.Delivery != "delivered" || replay.DeliveredJobID != next.Job.ID || strings.Count(prompt, "&lt;blue&gt;") != 1 || strings.Contains(prompt, "FACTORY-ASK-") || !strings.Contains(prompt, `author="alice" role="submitter"`) {
				t.Fatalf("delivery: %+v %q", replay, prompt)
			}
			if _, ok := s.(*PostgresStore); ok && claim().Job.Comments.Prompt("task") != prompt {
				t.Fatal("claim replay changed")
			}
		case "after":
			if next.Job.Comments != nil {
				t.Fatal("repeated steer")
			}
		}
		if err := s.FinishAttempt(next.Attempt, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
	}
}
func TestThreadCommentsMemory(t *testing.T) {
	s := testManager(t, testConfig())
	checkSteerNotes(t, s)
	checkThreadComments(t, s)
}
func TestThreadCommentsSQLite(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "comments.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	checkSteerNotes(t, store)
	checkThreadComments(t, store)
	if _, err := store.db.Exec(`DELETE FROM factory_threads`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM factory_thread_entries`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("cascade left %d comments: %v", n, err)
	}
}
func TestPostgresThreadComments(t *testing.T) {
	s := postgresTicketStore(t)
	checkSteerNotes(t, s)
	checkThreadComments(t, s)
}
