package restjobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/postgrestest"
)

type replyContractStore interface {
	Store
	discussionStore
	NotificationStore
	ThreadReplies(context.Context, string) ([]ThreadReply, error)
}

func TestAgentRepliesMemory(t *testing.T) {
	runReplyContract(t, func(c Config) replyContractStore { m := testManager(t, c); t.Cleanup(m.Close); return m })
}
func TestAgentRepliesSQLite(t *testing.T) {
	runReplyContract(t, func(c Config) replyContractStore {
		s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "reply.db"), c)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.CloseStore() })
		return s
	})
}
func TestPostgresAgentReplies(t *testing.T) {
	runReplyContract(t, func(c Config) replyContractStore { return postgresTicketStoreWithConfig(t, c) })
}

func runReplyContract(t *testing.T, open func(Config) replyContractStore) {
	ctx := context.Background()
	cfg := testConfig()
	cfg.MaxRecords = 64
	cfg.QueueCapacity = 40
	cfg.JobTimeout = 5 * time.Minute
	s := open(cfg)
	c := Comment{Author: "bob", Reply: &ReplyPolicy{Repository: "widget", ReadyAgents: []string{"codex", "pi", "other"}, Names: map[string]string{"bob": "Bob\nBuilder"}}, Directory: MentionDirectory{
		{Mention: Mention{Kind: "person", ID: "alice", Name: "Alice"}},
		{Mention: Mention{Kind: "person", ID: "bob", Name: "Bob"}},
		{Mention: Mention{Kind: "agent", ID: "codex", Name: "Alex"}},
		{Mention: Mention{Kind: "agent", ID: "pi", Name: "Pat"}},
		{Mention: Mention{Kind: "agent", ID: "other", Name: "Other"}},
	}}
	ticket := func(key string) ThreadSnapshot {
		t.Helper()
		th, _, err := s.CreateTicketAs(key, "alice", Ticket{Repository: "widget", Task: "Public title\nSecret specification"})
		if err != nil {
			t.Fatal(err)
		}
		c.ThreadID = th.Thread.ID
		return th
	}
	add := func(key, body string) ThreadEntry {
		t.Helper()
		c.Key, c.Body = key, body
		e, err := s.AddComment(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	rows := func(n int) []ThreadReply {
		t.Helper()
		r, err := s.ThreadReplies(ctx, c.ThreadID)
		if err != nil || len(r) != n {
			t.Fatalf("want %d replies, got %+v: %v", n, r, err)
		}
		return r
	}
	inbox := func(owner string) []ThreadNotification {
		t.Helper()
		page, err := s.ListNotificationsForPrincipal(ctx, owner, OpenProjects{All: true}, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		return page.Notifications
	}
	asked := func(count int) {
		t.Helper()
		if n := inbox("bob"); len(n) != 1 || n[0].Status != NotificationComment || n[0].ThreadID != c.ThreadID || n[0].Count != count {
			t.Fatalf("asker inbox: want %d, got %+v", count, n)
		}
	}
	skip := func(e ThreadEntry, agent, reason string) {
		t.Helper()
		if !reflect.DeepEqual(e.SkippedReplies, []SkippedReply{{agent, reason}}) {
			t.Fatalf("want %s %s, got %+v", agent, reason, e)
		}
	}
	claim := func(key string) AttemptClaim {
		t.Helper()
		var a AttemptClaim
		var err error
		if pg, ok := s.(*PostgresStore); ok {
			a, err = pg.ClaimRemoteAttemptWithHarness(ctx, key, "worker-one", "boot-one", []string{"widget"}, false, []string{"codex"}, []HarnessSelection{{Agent: "codex", Revision: 1, Provider: "local", Model: "test"}})
		} else {
			a, err = s.ClaimNextAttempt()
		}
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	finish := func(a AttemptClaim, status Status, e VerificationEvidence) error {
		if pg, ok := s.(*PostgresStore); ok {
			return pg.FinishRemoteAttempt(a.Attempt, status, e)
		}
		if err := s.RecordVerificationEvidenceForAttempt(a.Attempt, e); err != nil {
			return err
		}
		return s.FinishAttempt(a.Attempt, status)
	}
	age := func(id string, d time.Duration) {
		t.Helper()
		at := time.Now().UTC().Add(-d)
		var err error
		switch st := s.(type) {
		case *LocalManager:
			st.mu.Lock()
			st.jobs[id].snapshot.CreatedAt = at
			st.mu.Unlock()
		case *SQLiteStore:
			_, err = st.db.Exec("UPDATE factory_agent_replies SET created_at=$1 WHERE job_id=$2", at.Format(replyStamp), id)
		case *PostgresStore:
			_, err = st.db.Exec("UPDATE factory_agent_replies SET created_at=$1 WHERE job_id=$2", at.Format(replyStamp), id)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	th := ticket("ticket")
	add("person", "@alice <note> FACTORY-ASK-secret")
	policy := c.Reply
	c.Reply = nil
	add("disabled", "@codex")
	c.Reply = policy
	rows(0)
	first := add("trigger", "@codex <ask> FACTORY-ASK-question")
	if again := add(c.Key, c.Body); again.ID != first.ID {
		t.Fatal("replayed comment changed")
	}
	r := rows(1)[0]
	if r.TriggerEntryID != first.ID || r.Agent != "codex" || r.RequestedBy != "bob" || r.State != ReplyPending || r.Status != StatusQueued || !r.At.Equal(r.CreatedAt) {
		t.Fatalf("queued %+v", r)
	}
	skip(add("pending", "@codex"), "codex", "pending")
	skip(add("pending-again", "@codex"), "codex", "pending")
	age(r.JobID, 11*time.Minute)
	if rows(1)[0].State != ReplyFailed {
		t.Fatal("old queued reply pending")
	}
	age(r.JobID, 0)
	a := claim("claim-first")
	if a.Job.ID != r.JobID || a.Job.Comments != nil || a.Job.Request.Agent != "codex" || a.Job.Request.Repository != "widget" || !sameReply(a.Job.Request.Reply, &r.ReplyRef) {
		t.Fatalf("bad claim %+v", a)
	}
	if _, _, err := s.AdmitAs("forged", "bob", a.Job.Request); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("forged reply: %v", err)
	}
	task := a.Job.Request.Task
	// The ticket itself is added when a Worker takes the reply, for the person who asked.
	if strings.Contains(task, "Secret") || strings.Contains(task, "Public title") || strings.Contains(task, "FACTORY-ASK-") || !strings.Contains(task, `author="Bob Builder" role="person"`) || strings.Contains(task, `author="bob"`) || !strings.Contains(task, "&lt;note&gt;") || !strings.HasSuffix(task, "&lt;ask&gt;  question</comment>") {
		t.Fatalf("unsafe prompt %q", task)
	}
	entries, err := s.ThreadComments(ctx, c.ThreadID)
	if err != nil || len(entries) != 5 {
		t.Fatalf("comments: %+v %v", entries, err)
	}
	for _, e := range entries {
		if e.Delivery != "none" || e.DeliveredJobID != "" || e.JobID != "" {
			t.Fatalf("claimed a note: %+v", e)
		}
	}
	got, err := s.GetThread(c.ThreadID)
	if err != nil || len(got.Jobs) != 0 || got.Thread.Status != th.Thread.Status {
		t.Fatalf("thread changed %+v: %v", got, err)
	}
	page, err := s.ListJobs(ctx, 0, 0, 10)
	if err != nil || len(page.Jobs) > 0 {
		t.Fatalf("listed reply %+v %v", page, err)
	}
	if running := rows(1)[0]; running.Status != StatusRunning || running.State != ReplyPending {
		t.Fatalf("running %+v", running)
	}
	// It can have waited ten minutes before it started.
	age(r.JobID, 16*time.Minute)
	if rows(1)[0].State != ReplyPending {
		t.Fatal("a running reply that waited in the queue is not pending")
	}
	age(r.JobID, 18*time.Minute)
	if rows(1)[0].State != ReplyFailed {
		t.Fatal("old running reply pending")
	}
	age(r.JobID, 0)
	for _, bad := range []VerificationEvidence{{Changes: []ChangedFile{{Path: "README.md", Added: 1}}}, {AwaitingAnswer: &AwaitingAnswer{Question: "Why?"}}, {Notes: []RunNote{{Folder: "plan", File: "costs.md", Title: "Costs"}}}} {
		if err := finish(a, StatusSucceeded, bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid evidence: %v", err)
		}
	}
	outcome := ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 1, URL: "https://github.com/acme/widget/pull/1", Branch: "factory/job/" + r.JobID, Commit: "abcdef0", State: "open"}
	if err := s.RecordProviderOutcomeForAttempt(a.Attempt, outcome); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("publication: %v", err)
	}
	if pg, ok := s.(*PostgresStore); ok {
		if err := pg.FinishRemotePublicationAttempt(a.Attempt, StatusSucceeded, VerificationEvidence{}, RemotePublicationResult{Outcome: &outcome}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("remote publication: %v", err)
		}
	}
	// A comment that already notified the asker shares the group with the reply.
	c.Author = "alice"
	add("to-bob", "@bob see this")
	c.Author = "bob"
	asked(1)
	submitterInbox := inbox("alice")
	if err := finish(a, StatusSucceeded, VerificationEvidence{Reply: "Previous <answer>"}); err != nil {
		t.Fatal(err)
	}
	done := rows(1)[0]
	if done.State != ReplyDone || done.Text != "Previous <answer>" {
		t.Fatalf("done %+v", done)
	}
	if job, err := s.Get(done.JobID); err != nil || !done.At.Equal(job.UpdatedAt) || !done.At.After(first.CreatedAt) {
		t.Fatalf("reply time %+v, job %+v: %v", done, job, err)
	}
	asked(2)
	if len(inbox("codex")) != 0 || !reflect.DeepEqual(inbox("alice"), submitterInbox) {
		t.Fatal("only the asker hears about a reply")
	}
	add("next", "@codex again")
	a = claim("claim-next")
	if !strings.Contains(a.Job.Request.Task, "role=\"agent\"") || !strings.Contains(a.Job.Request.Task, "Previous &lt;answer&gt;") {
		t.Fatalf("prior reply missing: %s", a.Job.Request.Task)
	}
	if err := finish(a, StatusSucceeded, VerificationEvidence{}); err != nil {
		t.Fatal(err)
	}
	if rows(2)[1].State != ReplyFailed {
		t.Fatal("empty success")
	}
	asked(3)
	add("fail", "@codex")
	a = claim("claim-fail")
	if err := finish(a, StatusFailed, VerificationEvidence{}); err != nil {
		t.Fatal(err)
	}
	if rows(3)[2].State != ReplyFailed {
		t.Fatal("failure missing")
	}
	asked(4)
	skip(add("many", "@codex @pi @other"), "other", "comment_limit")
	rows(5)
	skip(add("ticket-limit", "@other"), "other", "ticket_limit")
	if _, err := s.Cancel(rows(5)[3].JobID); err != nil {
		t.Fatal(err)
	}
	if rows(5)[3].State != ReplyFailed {
		t.Fatal("cancellation missing")
	}
	asked(5)
	age(r.JobID, 61*time.Minute)
	add("after-hour", "@other")
	rows(6)
	for i := 0; i < 5; i++ {
		ticket(fmt.Sprintf("more-%d", i))
		add("two", "@codex @pi")
		add("one", "@other")
		rows(3)
	}
	ticket("person-limit")
	skip(add("limit", "@codex"), "codex", "person_limit")
	rows(0)
	c.Author = "alice"
	add("independent", "@codex")
	rows(1)

	// A send-back is a member Job, not an invitation for another response.
	s = open(cfg)
	thread, _, err := s.AdmitThreadAs("request", "alice", Request{Repository: "widget", Task: "Title\nprivate task"})
	if err != nil {
		t.Fatal(err)
	}
	initial, err := s.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishAttempt(initial.Attempt, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	c.ThreadID = thread.Thread.ID
	c.CanStart = true
	if started := add("send-back", "@codex fix this"); started.JobID == "" {
		t.Fatal("missing member Job")
	}
	rows(0)
	c.Author = "bob"
	add("question", "@codex where?")
	job, err := s.Get(rows(1)[0].JobID)
	if err != nil || strings.Contains(job.Request.Task, "private task") {
		t.Fatalf("member task leaked: %+v %v", job, err)
	}

	cfg.MaxRecords, cfg.QueueCapacity, cfg.MaxConcurrentJobs = 1, 1, 1
	s = open(cfg)
	ticket("full")
	if _, memory := s.(*LocalManager); memory {
		skip(add("full", "@codex"), "codex", "registry_full")
		rows(0)
	} else {
		add("full", "@codex") // Only the memory store limits retained records.
		rows(1)
	}
	cfg.MaxRecords = 8
	s = open(cfg)
	ticket("busy")
	add("first", "@codex @pi")
	skip(add("busy", "@other"), "other", "queue_full")
	if notes, err := s.ThreadComments(ctx, c.ThreadID); err != nil || len(notes) != 2 {
		t.Fatalf("capacity lost comment: %+v %v", notes, err)
	}
}

func TestLocalManagerSatisfiesStoreContract(t *testing.T) {
	runStoreContract(t, func(t *testing.T) Store {
		t.Helper()
		store, err := NewManager(testConfig())
		if err != nil {
			t.Fatal(err)
		}
		return store
	})
}

func forceAttemptLeaseExpired(t *testing.T, store Store, id string) {
	t.Helper()
	past := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	switch typed := store.(type) {
	case *LocalManager:
		typed.mu.Lock()
		typed.jobs[id].leaseUntil = time.Now().UTC().Add(-time.Minute)
		typed.mu.Unlock()
	case *SQLiteStore:
		if _, err := typed.db.Exec(`UPDATE factory_worker_ownership SET lease_until=? WHERE job_id=?`, past, id); err != nil {
			t.Fatal(err)
		}
	case *PostgresStore:
		if _, err := typed.db.Exec(`UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()-interval '1 minute' WHERE job_id=$1`, id); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unsupported test store %T", store)
	}
}

func setListTestCreatedAt(t *testing.T, store Store, ids ...string) {
	t.Helper()
	const tied = "2026-10-10T12:00:00Z"
	switch typed := store.(type) {
	case *LocalManager:
		typed.mu.Lock()
		for _, id := range ids {
			entry := typed.jobs[id]
			entry.snapshot.CreatedAt = time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
		}
		typed.mu.Unlock()
	case *SQLiteStore:
		for _, id := range ids {
			if _, err := typed.db.Exec(`UPDATE factory_jobs SET created_at=? WHERE id=?`, tied, id); err != nil {
				t.Fatal(err)
			}
		}
	case *PostgresStore:
		for _, id := range ids {
			if _, err := typed.db.Exec(`UPDATE factory_jobs SET created_at=$1 WHERE id=$2`, tied, id); err != nil {
				t.Fatal(err)
			}
		}
	default:
		t.Fatalf("unsupported test store %T", store)
	}
}

func runStoreContract(t *testing.T, newStore func(*testing.T) Store) {
	t.Run("live steps are bounded and fenced without moving the job", func(t *testing.T) {
		store := newStore(t)
		if _, _, err := store.Admit("live-steps", Request{Repository: "widget", Task: "show steps"}); err != nil {
			t.Fatal(err)
		}
		claim, err := store.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		before, err := store.Get(claim.Job.ID)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		step := Step{Code: "unknown", At: now}
		if err := store.RecordStepForAttempt(claim.Attempt, step); !errors.Is(err, ErrInvalidInput) {
			t.Fatal(err)
		}
		for i := 0; i < 22; i++ {
			step = Step{Code: []string{"testing", "reading"}[i%2], At: now.Add(time.Duration(i) * time.Second)}
			if err := store.RecordStepForAttempt(claim.Attempt, step); err != nil {
				t.Fatal(err)
			}
		}
		step.At = step.At.Add(time.Second)
		if err := store.RecordStepForAttempt(claim.Attempt, step); err != nil {
			t.Fatal(err)
		}
		stale := claim.Attempt
		stale.Generation++
		if err := store.RecordStepForAttempt(stale, step); !errors.Is(err, ErrStaleAttempt) {
			t.Fatal(err)
		}
		after, err := store.Get(claim.Job.ID)
		if err != nil || !after.UpdatedAt.Equal(before.UpdatedAt) || len(after.Steps) != 20 || after.Steps[19] != step || !after.Steps[0].At.Equal(now.Add(2*time.Second)) {
			t.Fatalf("steps %v, updated %v -> %v, error %v", after.Steps, before.UpdatedAt, after.UpdatedAt, err)
		}
	})
	t.Helper()
	t.Run("job downloads replace atomically and expire only after retirement", func(t *testing.T) {
		s := newStore(t)
		if db, ok := s.(interface{ CloseStore() error }); ok {
			defer db.CloseStore()
		} else {
			defer s.Close()
		}
		ctx := t.Context()
		files := s.(FileRegistry)
		job, _, err := s.AdmitAs("file-job", "alice", Request{Repository: "widget", Task: "download"})
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{job.ID, "other"}
		check := func(key string) {
			t.Helper()
			got, err := files.ReadyFiles(ctx, ids)
			f := got[job.ID]
			if err != nil || f.Key != key || key != "" && (len(got) != 1 || f.Name != "result.zip" || f.MediaType != "application/zip" || f.Size != 42 || f.SHA256 != strings.Repeat("a", 64) || f.CreatedAt.IsZero() || f.CreatedAt.Location() != time.UTC || f.ChangedAt.Before(f.CreatedAt)) {
				t.Fatalf("unexpected files: %+v %v", got, err)
			}
		}
		add := func(key string) {
			t.Helper()
			if err := files.BeginFile(ctx, JobFile{Key: key, JobID: job.ID, Name: "result.zip", MediaType: "application/zip", Size: 42, SHA256: strings.Repeat("a", 64)}); err != nil {
				t.Fatal(err)
			}
		}
		first, second, pending := strings.Repeat("1", 32), strings.Repeat("2", 32), strings.Repeat("3", 32)
		add(first)
		check("")
		if err := files.PublishFile(ctx, first); err != nil {
			t.Fatal(err)
		}
		add(second)
		check(first)
		if err := files.PublishFile(ctx, second); err != nil {
			t.Fatal(err)
		}
		check(second)
		add(pending)
		if keys, err := files.ExpiredFiles(ctx, time.Now().Add(-time.Hour)); err != nil || len(keys) != 0 {
			t.Fatal(keys, err)
		}
		cutoff := time.Now().Add(time.Hour)
		keys, err := files.ExpiredFiles(ctx, cutoff)
		if err != nil || len(keys) != 2 {
			t.Fatal(keys, err)
		}
		if files.PublishFile(ctx, pending) == nil {
			t.Fatal("published a file during cleanup")
		}
		check(second)
		for _, key := range keys {
			for range 2 {
				if err := files.ForgetFile(ctx, key); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := files.DeleteFile(ctx, second); err != nil {
			t.Fatal(err)
		}
		check("")
		if keys, err := files.ExpiredFiles(ctx, cutoff); err != nil || len(keys) != 1 || keys[0] != second {
			t.Fatal(keys, err)
		}
	})
	t.Run("requested agent persists, is validated, and is part of idempotent replay", func(t *testing.T) {
		store := newStore(t)
		defer func() {
			switch typed := store.(type) {
			case *SQLiteStore:
				_ = typed.CloseStore()
			case *PostgresStore:
				_ = typed.CloseStore()
			default:
				store.Close()
			}
		}()
		admitted, _, err := store.AdmitAs("request-agent-codex", "alice", Request{Repository: "widget", Task: "use codex", Agent: "codex"})
		if err != nil {
			t.Fatal(err)
		}
		stored, err := store.Get(admitted.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Request.Agent != "codex" {
			t.Fatalf("stored agent = %q, want codex", stored.Request.Agent)
		}
		for _, bad := range []string{"has space", "-leading", "../escape", strings.Repeat("a", 65)} {
			if _, _, err := store.AdmitAs("request-agent-bad-"+bad[:1], "alice", Request{Repository: "widget", Task: "bad agent", Agent: bad}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("agent %q error = %v, want ErrInvalidInput", bad, err)
			}
		}
		if _, _, err := store.AdmitAs("request-agent-codex", "alice", Request{Repository: "widget", Task: "use codex", Agent: "claude"}); !errors.Is(err, ErrIdempotencyConflict) {
			t.Fatalf("replay with a different agent error = %v, want ErrIdempotencyConflict", err)
		}
		replay, replayed, err := store.AdmitAs("request-agent-codex", "alice", Request{Repository: "widget", Task: "use codex", Agent: "codex"})
		if err != nil || !replayed || replay.ID != admitted.ID {
			t.Fatalf("same agent replay = %+v replayed=%v err=%v", replay, replayed, err)
		}
	})
	t.Run("public admission rejects the reserved schedule namespace", func(t *testing.T) {
		store := newStore(t)
		defer func() {
			switch typed := store.(type) {
			case *SQLiteStore:
				_ = typed.CloseStore()
			case *PostgresStore:
				_ = typed.CloseStore()
			default:
				store.Close()
			}
		}()
		const reservedKey = "schedule:spoofed:1:2026-01-01T00:00:00Z"
		request := Request{Repository: "widget", Task: "spoof schedule run"}
		if _, _, err := store.AdmitAs(reservedKey, "alice", request); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("standalone Job admission error=%v, want ErrInvalidInput", err)
		}
		threadStore, ok := store.(ThreadStore)
		if !ok {
			t.Fatalf("Store %T does not implement ThreadStore", store)
		}
		if _, _, err := threadStore.AdmitThreadAs(reservedKey, "alice", request); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("Thread admission error=%v, want ErrInvalidInput", err)
		}
		thread, _, err := threadStore.AdmitThreadAs("regular-thread-key", "alice", request)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := threadStore.AdmitThreadJobAs(thread.Thread.ID, reservedKey, "alice", request); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("Thread Job admission error=%v, want ErrInvalidInput", err)
		}
	})
	t.Run("Thread listing is bounded, admission-ordered, and redacted", func(t *testing.T) {
		store := newStore(t)
		threadStore := store.(ThreadStore)
		first, _, err := threadStore.AdmitThreadAs("list-first", "alice", Request{Repository: "widget", Task: "private first task"})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.AdmitAs("between", "bob", Request{Repository: "widget", Task: "standalone work"}); err != nil {
			t.Fatal(err)
		}
		second, _, err := threadStore.AdmitThreadAs("list-second", "bob", Request{Repository: "widget", Task: "private second task"})
		if err != nil {
			t.Fatal(err)
		}
		page, err := threadStore.ListThreads(context.Background(), 0, 0, 1)
		if err != nil || len(page.Threads) != 1 || !page.HasMore || page.Threads[0].ID != second.Thread.ID || page.NextSequence == 0 || page.SnapshotSequence == 0 {
			t.Fatalf("first Thread page=(%+v,%v), want newest admitted Thread and continuation", page, err)
		}
		if _, _, err := threadStore.AdmitThreadAs("list-later", "alice", Request{Repository: "widget", Task: "later task"}); err != nil {
			t.Fatal(err)
		}
		older, err := threadStore.ListThreads(context.Background(), page.NextSequence, page.SnapshotSequence, 1)
		if err != nil || len(older.Threads) != 1 || older.HasMore || older.Threads[0].ID != first.Thread.ID {
			t.Fatalf("continuation=(%+v,%v), want stable older Thread only", older, err)
		}
		owned, err := threadStore.ListThreadsForPrincipal(context.Background(), "alice", OpenProjects{All: true}, 0, 0, 10)
		if err != nil || len(owned.Threads) != 2 || owned.Threads[0].ID == second.Thread.ID || owned.Threads[1].ID == second.Thread.ID {
			t.Fatalf("owner-filtered Thread list=(%+v,%v), want alice's Threads and no bob Thread", owned, err)
		}
		titles := map[string]string{}
		for _, summary := range owned.Threads {
			titles[summary.ID] = summary.Title
		}
		if titles[first.Thread.ID] != "private first task" || len(titles) != 2 {
			t.Fatalf("owner-filtered titles=%v, want alice's first task as the internal title", titles)
		}
		encoded, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		ownedEncoded, err := json.Marshal(owned)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(ownedEncoded), "private first task") {
			t.Errorf("owner-filtered Thread summary serialized its title: %s", ownedEncoded)
		}
		for _, forbidden := range []string{"private", `"submitted_by"`, `"job_ids"`, `"task"`, `"provider"`, `"worker"`, `"progress"`} {
			if strings.Contains(string(encoded), forbidden) {
				t.Errorf("Thread summary exposed %q: %s", forbidden, encoded)
			}
		}
	})

	t.Run("Thread listing carries a one-line question only while the Thread waits for the answer", func(t *testing.T) {
		store := newStore(t)
		threads := store.(ThreadStore)
		ctx := context.Background()
		listed := func(id string) ThreadSummary {
			t.Helper()
			page, err := threads.ListThreadsForPrincipal(ctx, "alice", OpenProjects{All: true}, 0, 0, 10)
			if err != nil {
				t.Fatal(err)
			}
			if encoded, err := json.Marshal(page); err != nil || strings.Contains(string(encoded), "Keep the") {
				t.Fatalf("Thread summary serialized its question: %s %v", encoded, err)
			}
			for _, summary := range page.Threads {
				if summary.ID == id {
					return summary
				}
			}
			t.Fatalf("Thread %s is not listed", id)
			return ThreadSummary{}
		}
		finish := func(question *AwaitingAnswer) {
			t.Helper()
			claim, err := store.ClaimNextAttempt()
			if err != nil {
				t.Fatal(err)
			}
			if err := store.RecordVerificationEvidenceForAttempt(claim.Attempt, VerificationEvidence{Limitations: []string{LimitationAgentNotVerdict}, AwaitingAnswer: question}); err != nil {
				t.Fatal(err)
			}
			if err := store.FinishAttempt(claim.Attempt, StatusSucceeded); err != nil {
				t.Fatal(err)
			}
		}
		request := Request{Repository: "widget", Task: "parser task"}
		thread, _, err := threads.AdmitThreadAs("question-list", "alice", request)
		if err != nil {
			t.Fatal(err)
		}
		id := thread.Thread.ID
		if got := listed(id); got.Question != "" {
			t.Fatalf("queued question = %q, want none", got.Question)
		}
		finish(&AwaitingAnswer{Question: "Keep the   old grammar?"})
		if got := listed(id); got.Status != ThreadStatusNeedsAnswer || got.Question != "Keep the old grammar?" {
			t.Fatalf("waiting summary = %s %q", got.Status, got.Question)
		}
		if _, _, _, err := threads.AdmitThreadJobAs(id, "question-answer", "alice", request); err != nil {
			t.Fatal(err)
		}
		if got := listed(id); got.Question != "" {
			t.Fatalf("answered question = %q, want none", got.Question)
		}
		finish(&AwaitingAnswer{Question: "Keep the " + strings.Repeat("é", 400)})
		if got, want := listed(id).Question, "Keep the "+strings.Repeat("é", ThreadQuestionMaxRunes-10)+"…"; got != want {
			t.Fatalf("replaced question = %q, want %q", got, want)
		}
		if _, err := threads.CompleteThreadAs(id, "alice", false); err != nil {
			t.Fatal(err)
		}
		if got := listed(id); got.Question != "" {
			t.Fatalf("closed question = %q, want none", got.Question)
		}
	})

	t.Run("Thread project listing and lookup are limited to the given projects", func(t *testing.T) {
		store := newStore(t)
		threadStore, ok := store.(ThreadStore)
		if !ok {
			t.Fatal("store does not implement ThreadStore")
		}
		ctx := context.Background()
		widget, _, err := threadStore.AdmitThreadAs("project-widget", "alice", Request{Repository: "widget", Task: "widget task"})
		if err != nil {
			t.Fatal(err)
		}
		retired, _, err := threadStore.AdmitThreadAs("project-retired", "bob", Request{Repository: "retired", Task: "retired task"})
		if err != nil {
			t.Fatal(err)
		}
		page, err := threadStore.ListThreadsForRepositories(ctx, []string{"widget"}, OpenProjects{All: true}, 0, 0, 10)
		if err != nil || len(page.Threads) != 1 || page.Threads[0].ID != widget.Thread.ID || page.Threads[0].Repository != "widget" || page.HasMore {
			t.Fatalf("project listing=(%+v,%v), want only the widget Thread", page, err)
		}
		if empty, err := threadStore.ListThreadsForRepositories(ctx, nil, OpenProjects{All: true}, 0, 0, 10); err != nil || len(empty.Threads) != 0 {
			t.Fatalf("empty project set listing=(%+v,%v), want no Threads", empty, err)
		}
		both, err := threadStore.ListThreadsForRepositories(ctx, []string{"widget", "retired"}, OpenProjects{All: true}, 0, 0, 10)
		if err != nil || len(both.Threads) != 2 {
			t.Fatalf("two-project listing=(%+v,%v), want both Threads", both, err)
		}
		if _, err := threadStore.GetThreadForRepositories(widget.Thread.ID, []string{"widget"}); err != nil {
			t.Fatalf("project lookup: %v", err)
		}
		if _, err := threadStore.GetThreadForRepositories(retired.Thread.ID, []string{"widget"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("outside-project lookup error=%v, want ErrNotFound", err)
		}
		if _, err := threadStore.GetThreadForRepositories(widget.Thread.ID, nil); !errors.Is(err, ErrNotFound) {
			t.Fatalf("empty project set lookup error=%v, want ErrNotFound", err)
		}
		if owned, err := threadStore.ListThreadsForPrincipal(ctx, "alice", OpenProjects{All: true}, 0, 0, 10); err != nil || len(owned.Threads) != 1 {
			t.Fatalf("owner listing=(%+v,%v), want alice's own Thread only", owned, err)
		}
	})

	t.Run("Thread member admission is ordered, idempotent, and owner-scoped", func(t *testing.T) {
		store := newStore(t)
		threadStore, ok := store.(ThreadStore)
		if !ok {
			t.Fatalf("Store %T does not implement ThreadStore", store)
		}

		created, replay, err := threadStore.AdmitThreadAs("thread-contract", "alice", Request{Repository: "widget", Task: "initial work"})
		if err != nil || replay {
			t.Fatalf("initial Thread admission=(%+v,%t,%v), want a new Thread", created, replay, err)
		}
		_, first, replay, err := threadStore.AdmitThreadJobAs(created.Thread.ID, "member-one", "alice", Request{Repository: "widget", Task: "first follow-up"})
		if err != nil || replay {
			t.Fatalf("first member admission=(%+v,%t,%v), want a new member", first, replay, err)
		}
		_, second, replay, err := threadStore.AdmitThreadJobAs(created.Thread.ID, "member-two", "alice", Request{Repository: "widget", Task: "second follow-up"})
		if err != nil || replay {
			t.Fatalf("second member admission=(%+v,%t,%v), want a new member", second, replay, err)
		}

		snapshot, replayed, replay, err := threadStore.AdmitThreadJobAs(created.Thread.ID, "member-one", "alice", Request{Repository: "widget", Task: "first follow-up"})
		if err != nil || !replay || replayed.ID != first.ID {
			t.Fatalf("same-key member replay=(%+v,%t,%v), want existing first member", replayed, replay, err)
		}
		wantIDs := []string{created.Jobs[0].ID, first.ID, second.ID}
		if len(snapshot.Thread.JobIDs) != len(wantIDs) || len(snapshot.Jobs) != len(wantIDs) {
			t.Fatalf("Thread membership after replay=(%+v,%+v), want %d ordered members", snapshot.Thread.JobIDs, snapshot.Jobs, len(wantIDs))
		}
		for i, wantID := range wantIDs {
			if snapshot.Thread.JobIDs[i] != wantID || snapshot.Jobs[i].ID != wantID {
				t.Fatalf("Thread member at position %d: job_ids=%q Jobs=%q, want %q", i, snapshot.Thread.JobIDs[i], snapshot.Jobs[i].ID, wantID)
			}
		}

		if _, _, _, err := threadStore.AdmitThreadJobAs(created.Thread.ID, "foreign-member", "bob", Request{Repository: "widget", Task: "foreign follow-up"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("foreign member admission error=%v, want ErrNotFound", err)
		}
		if _, err := threadStore.CompleteThreadAs(created.Thread.ID, "alice", false); err != nil {
			t.Fatalf("complete Thread: %v", err)
		}
		if _, _, _, err := threadStore.AdmitThreadJobAs(created.Thread.ID, "after-completion", "alice", Request{Repository: "widget", Task: "late follow-up"}); !errors.Is(err, ErrThreadClosed) {
			t.Fatalf("new member after completion error=%v, want ErrThreadClosed", err)
		}
	})
	t.Run("expired attempt leases block renewal and finishing without reclaiming work", func(t *testing.T) {
		store := newStore(t)
		job, _, err := store.Admit("expired-attempt", Request{Repository: "widget", Task: "expired worker cannot revive lease"})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := store.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		forceAttemptLeaseExpired(t, store, job.ID)
		if err := store.HeartbeatAttempt(claim.Attempt); !errors.Is(err, ErrStaleAttempt) {
			t.Fatalf("expired heartbeat = %v, want ErrStaleAttempt", err)
		}
		if err := store.FinishAttempt(claim.Attempt, StatusFailed); !errors.Is(err, ErrStaleAttempt) {
			t.Fatalf("expired finish = %v, want ErrStaleAttempt", err)
		}
		got, err := store.Get(job.ID)
		if err != nil || got.Status != StatusRunning {
			t.Fatalf("job after expired attempt = (%+v, %v), want running", got, err)
		}
		if _, err := store.ClaimNextAttempt(); !errors.Is(err, ErrNoQueuedJobs) {
			t.Fatalf("claim after expiry = %v, want ErrNoQueuedJobs", err)
		}
	})
	t.Run("unfenced compatibility claims preserve legacy mutation APIs", func(t *testing.T) {
		store := newStore(t)
		job, _, err := store.Admit("legacy-claim", Request{Repository: "widget", Task: "single-process admin compatibility"})
		if err != nil {
			t.Fatal(err)
		}
		claimed, err := store.ClaimNext()
		if err != nil || claimed.ID != job.ID {
			t.Fatalf("legacy ClaimNext() = (%+v, %v)", claimed, err)
		}
		if err := store.RecordVerificationEvidence(job.ID, VerificationEvidence{Limitations: []string{LimitationAgentNotVerdict}}); err != nil {
			t.Fatalf("legacy evidence mutation: %v", err)
		}
		if err := store.Finish(job.ID, StatusSucceeded); err != nil {
			t.Fatalf("legacy finish mutation: %v", err)
		}
	})
	t.Run("legacy mutations cannot bypass expired attempt ownership", func(t *testing.T) {
		store := newStore(t)
		job, _, err := store.Admit("legacy-after-attempt", Request{Repository: "widget", Task: "admin compatibility cannot mutate worker claim"})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := store.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		forceAttemptLeaseExpired(t, store, job.ID)
		outcome := ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 1, URL: "https://github.com/acme/widget/pull/1", Branch: "factory/job/" + job.ID, Commit: "abcdef0", State: "open"}
		evidence := VerificationEvidence{Limitations: []string{LimitationAgentNotVerdict}}
		for name, mutate := range map[string]func() error{
			"finish":                func() error { return store.Finish(job.ID, StatusFailed) },
			"provider outcome":      func() error { return store.RecordProviderOutcome(job.ID, outcome) },
			"verification evidence": func() error { return store.RecordVerificationEvidence(job.ID, evidence) },
			"event":                 func() error { return store.AddEvent(job.ID, "late", "unscoped compatibility mutation") },
		} {
			if err := mutate(); !errors.Is(err, ErrStaleAttempt) && !errors.Is(err, ErrInvalidTransition) {
				t.Errorf("unscoped %s mutation error = %v, want fenced rejection", name, err)
			}
		}
		got, err := store.Get(job.ID)
		if err != nil || got.Status != StatusRunning || got.Provider != nil || got.Verification != nil {
			t.Fatalf("job after rejected unscoped mutations = (%+v, %v)", got, err)
		}
		for name, mutate := range map[string]func() error{
			"provider outcome":      func() error { return store.RecordProviderOutcomeForAttempt(claim.Attempt, outcome) },
			"verification evidence": func() error { return store.RecordVerificationEvidenceForAttempt(claim.Attempt, evidence) },
			"event":                 func() error { return store.AddEventForAttempt(claim.Attempt, "late_attempt", "expired attempt") },
			"finish":                func() error { return store.FinishAttempt(claim.Attempt, StatusFailed) },
		} {
			if err := mutate(); !errors.Is(err, ErrStaleAttempt) {
				t.Errorf("expired attempt %s mutation = %v, want ErrStaleAttempt", name, err)
			}
		}
	})
	t.Run("attempt handles fence worker mutations after terminalization", func(t *testing.T) {
		store := newStore(t)
		job, _, err := store.Admit("fenced-attempt", Request{Repository: "widget", Task: "fence stale worker"})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := store.ClaimNextAttempt()
		if err != nil || claim.Job.ID != job.ID || !validAttemptHandle(claim.Attempt) {
			t.Fatalf("ClaimNextAttempt() = (%+v, %v)", claim, err)
		}
		if claim.Attempt.Generation != 1 {
			t.Fatalf("first generation = %d, want 1", claim.Attempt.Generation)
		}
		if err := store.HeartbeatAttempt(claim.Attempt); err != nil {
			t.Fatalf("heartbeat: %v", err)
		}
		if err := store.AddEventForAttempt(claim.Attempt, "worker", "owned mutation"); err != nil {
			t.Fatalf("fenced event: %v", err)
		}
		if err := store.RecordVerificationEvidenceForAttempt(claim.Attempt, VerificationEvidence{Limitations: []string{LimitationAgentNotVerdict}}); err != nil {
			t.Fatalf("fenced evidence: %v", err)
		}
		providerAttempt := ProviderAttempt{Generation: claim.Attempt.Generation, Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + job.ID, Commit: "abcdef0"}
		mismatchedGeneration := providerAttempt
		mismatchedGeneration.Generation++
		if err := store.RecordProviderAttemptForAttempt(claim.Attempt, mismatchedGeneration); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("mismatched provider generation = %v, want ErrInvalidInput", err)
		}
		if err := store.RecordProviderAttemptForAttempt(claim.Attempt, providerAttempt); err != nil {
			t.Fatalf("fenced provider attempt: %v", err)
		}
		if persisted, ok := store.(interface {
			ProviderAttempt(string) (ProviderAttempt, error)
		}); ok {
			got, err := persisted.ProviderAttempt(job.ID)
			if err != nil || got.Generation != claim.Attempt.Generation {
				t.Fatalf("persisted provider generation = %d, %v; want %d", got.Generation, err, claim.Attempt.Generation)
			}
		}
		if err := store.MarkProviderAttemptUncertainForAttempt(claim.Attempt); err != nil {
			t.Fatalf("fenced uncertain attempt: %v", err)
		}
		outcome := ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 1, URL: "https://github.com/acme/widget/pull/1", Branch: providerAttempt.Branch, Commit: providerAttempt.Commit, State: "open"}
		if err := store.RecordProviderOutcomeForAttempt(claim.Attempt, outcome); err != nil {
			t.Fatalf("fenced provider outcome: %v", err)
		}
		if err := store.FinishAttempt(claim.Attempt, StatusFailed); err != nil {
			t.Fatalf("fenced finish: %v", err)
		}
		for name, mutate := range map[string]func() error{
			"heartbeat": func() error { return store.HeartbeatAttempt(claim.Attempt) },
			"event":     func() error { return store.AddEventForAttempt(claim.Attempt, "late", "stale") },
			"provider attempt": func() error {
				return store.RecordProviderAttemptForAttempt(claim.Attempt, ProviderAttempt{Generation: claim.Attempt.Generation, Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + job.ID, Commit: "abcdef0"})
			},
			"uncertain provider attempt": func() error { return store.MarkProviderAttemptUncertainForAttempt(claim.Attempt) },
			"provider outcome": func() error {
				return store.RecordProviderOutcomeForAttempt(claim.Attempt, ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 1, URL: "https://github.com/acme/widget/pull/1", Branch: "factory/job/" + job.ID, Commit: "abcdef0", State: "open"})
			},
			"verification": func() error { return store.RecordVerificationEvidenceForAttempt(claim.Attempt, VerificationEvidence{}) },
			"finish":       func() error { return store.FinishAttempt(claim.Attempt, StatusCanceled) },
		} {
			if err := mutate(); !errors.Is(err, ErrStaleAttempt) {
				t.Errorf("stale %s mutation error = %v, want ErrStaleAttempt", name, err)
			}
		}
	})
	t.Run("bounded listing has stable admission order and snapshot boundary", func(t *testing.T) {
		store := newStore(t)
		first, _, err := store.Admit("list-first", Request{Repository: "widget", Task: "private first task"})
		if err != nil {
			t.Fatal(err)
		}
		second, _, err := store.Admit("list-second", Request{Repository: "widget", Task: "private second task"})
		if err != nil {
			t.Fatal(err)
		}
		setListTestCreatedAt(t, store, first.ID, second.ID)
		if _, err := store.ClaimNext(); err != nil {
			t.Fatal(err)
		}
		if err := store.Finish(first.ID, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		if _, err := store.ClaimNext(); err != nil {
			t.Fatal(err)
		}
		page, err := store.ListJobs(context.Background(), 0, 0, 1)
		if err != nil || len(page.Jobs) != 1 || page.Jobs[0].ID != first.ID || !page.HasMore || page.SnapshotSequence == 0 || page.NextSequence == 0 {
			t.Fatalf("first list page = (%+v, %v), want first admitted job and continuation", page, err)
		}
		startConcurrent := make(chan struct{})
		listed := make(chan struct {
			page JobPage
			err  error
		}, 1)
		concurrentAdmission := make(chan error, 1)
		go func() {
			<-startConcurrent
			result, err := store.ListJobs(context.Background(), page.NextSequence, page.SnapshotSequence, 1)
			listed <- struct {
				page JobPage
				err  error
			}{page: result, err: err}
		}()
		go func() {
			<-startConcurrent
			_, _, err := store.Admit("list-fourth", Request{Repository: "widget", Task: "concurrent admission"})
			concurrentAdmission <- err
		}()
		close(startConcurrent)
		nextResult := <-listed
		if err := <-concurrentAdmission; err != nil {
			t.Fatal(err)
		}
		next := nextResult.page
		third, _, err := store.Admit("list-fresh", Request{Repository: "widget", Task: "fresh snapshot"})
		if err != nil {
			t.Fatal(err)
		}
		if nextResult.err != nil || len(next.Jobs) != 1 || next.Jobs[0].ID != second.ID || next.Jobs[0].Status != StatusRunning || next.HasMore {
			t.Fatalf("continuation page = (%+v, %v), want second admitted job only", next, nextResult.err)
		}
		encoded, err := json.Marshal(next.Jobs[0])
		if err != nil || strings.Contains(string(encoded), "private second task") || strings.Contains(string(encoded), "request") {
			t.Fatalf("listed summary exposed request payload: %s err=%v", encoded, err)
		}
		all, err := store.ListJobs(context.Background(), 0, 0, 10)
		if err != nil || len(all.Jobs) != 4 || all.Jobs[3].ID != third.ID {
			t.Fatalf("fresh list = (%+v, %v), want concurrent admission on fresh snapshot", all, err)
		}
	})

	t.Run("stream state is atomic, context-aware, and preserves bounded history", func(t *testing.T) {
		store := newStore(t)
		job, _, err := store.Admit("stream-state", Request{Repository: "widget", Task: "private"})
		if err != nil {
			t.Fatal(err)
		}
		snapshot, history, err := store.EventStreamState(context.Background(), job.ID)
		if err != nil || snapshot.Status != StatusQueued || history.JobID != job.ID || len(history.Events) != 1 || history.LatestSequence != 1 {
			t.Fatalf("initial stream state=(%+v,%+v,%v)", snapshot, history, err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, _, err := store.EventStreamState(ctx, job.ID); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled stream state error=%v, want context.Canceled", err)
		}
	})

	t.Run("history cursor is monotonic across bounded retention", func(t *testing.T) {
		store := newStore(t)
		job, _, err := store.Admit("event-cursor", Request{Repository: "widget", Task: "private task"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.ClaimNext(); err != nil {
			t.Fatal(err)
		}
		if err := store.Finish(job.ID, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		history, err := store.History(job.ID)
		if err != nil || len(history.Events) == 0 {
			t.Fatalf("retained history = (%+v, %v)", history, err)
		}
		encoded, err := json.Marshal(history)
		if err != nil || strings.Contains(string(encoded), "latest_sequence") || strings.Contains(string(encoded), `"sequence"`) {
			t.Fatalf("internal cursors changed the public history JSON: %s err=%v", encoded, err)
		}
		for index, event := range history.Events {
			if event.Sequence == 0 || (index > 0 && event.Sequence <= history.Events[index-1].Sequence) {
				t.Fatalf("event sequence at index %d = %d, history=%+v", index, event.Sequence, history.Events)
			}
		}
		if history.LatestSequence < history.Events[len(history.Events)-1].Sequence {
			t.Fatalf("latest event cursor %d precedes retained events %+v", history.LatestSequence, history.Events)
		}
	})

	t.Run("empty listing and terminal retention", func(t *testing.T) {
		store := newStore(t)
		empty, err := store.ListJobs(context.Background(), 0, 0, 2)
		if err != nil || len(empty.Jobs) != 0 || empty.HasMore || empty.SnapshotSequence != 0 {
			t.Fatalf("empty list = (%+v, %v), want an empty page", empty, err)
		}
		job, _, err := store.Admit("list-terminal", Request{Repository: "widget", Task: "terminal"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.ClaimNext(); err != nil {
			t.Fatal(err)
		}
		if err := store.Finish(job.ID, StatusFailed); err != nil {
			t.Fatal(err)
		}
		listed, err := store.ListJobs(context.Background(), 0, 0, 2)
		if err != nil || len(listed.Jobs) != 1 || listed.Jobs[0].ID != job.ID || listed.Jobs[0].Status != StatusFailed {
			t.Fatalf("terminal list = (%+v, %v), want retained failed job", listed, err)
		}
	})

	t.Run("invalid pagination and canceled context are rejected", func(t *testing.T) {
		store := newStore(t)
		for _, tc := range []struct {
			after, snapshot uint64
			limit           int
		}{
			{limit: 0}, {limit: -1}, {after: 2, snapshot: 1, limit: 1}, {snapshot: ^uint64(0), limit: 1},
		} {
			if _, err := store.ListJobs(context.Background(), tc.after, tc.snapshot, tc.limit); !errors.Is(err, ErrInvalidInput) {
				t.Errorf("ListJobs(%d,%d,%d) error = %v, want ErrInvalidInput", tc.after, tc.snapshot, tc.limit, err)
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := store.ListJobs(ctx, 0, 0, 1); !errors.Is(err, context.Canceled) {
			t.Errorf("ListJobs(canceled) error = %v, want context.Canceled", err)
		}
	})

	t.Run("admission replay and conflict", func(t *testing.T) {
		store := newStore(t)
		first, replay, err := store.Admit("contract-key", Request{Repository: "widget", Task: "task"})
		if err != nil || replay || first.Submitter != legacySharedPrincipalID {
			t.Fatalf("initial admission = (%+v, %v, %v), want a new job", first, replay, err)
		}
		again, replay, err := store.Admit("contract-key", Request{Repository: "widget", Task: "task"})
		if err != nil || !replay || again.ID != first.ID || again.Submitter != first.Submitter {
			t.Fatalf("identical admission = (%+v, %v, %v), want same job and immutable attribution", again, replay, err)
		}
		encoded, err := json.Marshal(again)
		if err != nil || !strings.Contains(string(encoded), `"submitted_by":"legacy-shared"`) {
			t.Fatalf("snapshot omitted persisted submitter attribution: %s err=%v", encoded, err)
		}
		if _, _, err := store.Admit("contract-key", Request{Repository: "widget", Task: "different"}); !errors.Is(err, ErrIdempotencyConflict) {
			t.Fatalf("changed payload error = %v, want ErrIdempotencyConflict", err)
		}
	})

	t.Run("principal-scoped idempotency and globally unique provenance", func(t *testing.T) {
		store := newStore(t)
		request := Request{Repository: "widget", Task: "same idempotency key from separate principals"}
		first, replay, err := store.AdmitAs("shared-key", "alice", request)
		if err != nil || replay || first.Submitter != "alice" {
			t.Fatalf("first principal admission=(%+v,%t,%v)", first, replay, err)
		}
		first.Submitter = "caller-mutated"
		again, replay, err := store.AdmitAs("shared-key", "alice", request)
		if err != nil || !replay || again.ID != first.ID || again.Submitter != "alice" {
			t.Fatalf("same-principal replay=(%+v,%t,%v)", again, replay, err)
		}
		second, replay, err := store.AdmitAs("shared-key", "bob", request)
		if err != nil || replay || second.ID == first.ID || second.Submitter != "bob" {
			t.Fatalf("cross-principal key reuse=(%+v,%t,%v), want independent admission", second, replay, err)
		}
		if _, err := store.GetForPrincipal(first.ID, "bob"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("cross-principal get error=%v, want ErrNotFound", err)
		}
		if owned, err := store.GetForPrincipal(first.ID, "alice"); err != nil || owned.Submitter != "alice" {
			t.Fatalf("owner get=(%+v,%v)", owned, err)
		}
		provenance := provenanceRequest("identical request")
		provJob, replay, err := store.AdmitAs("prov-key-1", "alice", provenance)
		if err != nil || replay {
			t.Fatalf("first provenance admission=(%+v,%t,%v)", provJob, replay, err)
		}
		attached, replay, err := store.AdmitAs("prov-key-2", "alice", provenance)
		if err != nil || !replay || attached.ID != provJob.ID {
			t.Fatalf("same-principal provenance replay=(%+v,%t,%v)", attached, replay, err)
		}
		other := provenanceRequest("unrelated payload must not affect cross-principal conflict")
		if _, _, err := store.AdmitAs("other-principal-provenance", "charlie", other); !errors.Is(err, ErrProvenanceConflict) {
			t.Fatalf("cross-principal provenance error=%v, want ErrProvenanceConflict regardless of payload", err)
		}
	})

	t.Run("principal list filters before applying page limit", func(t *testing.T) {
		store := newStore(t)
		first, _, err := store.AdmitAs("owner-a-1", "alice", Request{Repository: "widget", Task: "first"})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.AdmitAs("owner-b", "bob", Request{Repository: "widget", Task: "hidden"}); err != nil {
			t.Fatal(err)
		}
		second, _, err := store.AdmitAs("owner-a-2", "alice", Request{Repository: "widget", Task: "second"})
		if err != nil {
			t.Fatal(err)
		}
		page, err := store.ListForPrincipal(context.Background(), "alice", OpenProjects{All: true}, 0, 0, 1)
		if err != nil || len(page.Jobs) != 1 || page.Jobs[0].ID != first.ID || !page.HasMore {
			t.Fatalf("first owner page=(%+v,%v)", page, err)
		}
		next, err := store.ListForPrincipal(context.Background(), "alice", OpenProjects{All: true}, page.NextSequence, page.SnapshotSequence, 1)
		if err != nil || len(next.Jobs) != 1 || next.Jobs[0].ID != second.ID || next.HasMore {
			t.Fatalf("second owner page=(%+v,%v)", next, err)
		}
	})

	t.Run("listed summaries carry the submitter and task title as unserialized projection inputs", func(t *testing.T) {
		store := newStore(t)
		job, _, err := store.AdmitAs("summary-title", "alice", Request{Repository: "widget", Task: "\n  Fix the login page  \nprivate detail"})
		if err != nil {
			t.Fatal(err)
		}
		page, err := store.ListJobs(context.Background(), 0, 0, 1)
		if err != nil || len(page.Jobs) != 1 || page.Jobs[0].ID != job.ID || page.Jobs[0].Submitter != "alice" || page.Jobs[0].Title != "Fix the login page" {
			t.Fatalf("list page = (%+v, %v), want submitter and title", page, err)
		}
		owned, err := store.ListForPrincipal(context.Background(), "alice", OpenProjects{All: true}, 0, 0, 1)
		if err != nil || len(owned.Jobs) != 1 || owned.Jobs[0].Title != "Fix the login page" {
			t.Fatalf("owner page = (%+v, %v), want title", owned, err)
		}
		encoded, err := json.Marshal(page)
		if err != nil || strings.Contains(string(encoded), "alice") || strings.Contains(string(encoded), "login") {
			t.Fatalf("summary serialized projection inputs: %s err=%v", encoded, err)
		}
	})

	t.Run("provenance deduplicates independently of idempotency keys", func(t *testing.T) {
		store := newStore(t)
		request := provenanceRequest("same complete task")
		first, replay, err := store.Admit("provenance-key-one", request)
		if err != nil || replay {
			t.Fatalf("first provenance admission=(%+v,%t,%v)", first, replay, err)
		}
		second, replay, err := store.Admit("provenance-key-two", request)
		if err != nil || !replay || second.ID != first.ID {
			t.Fatalf("second key for same provenance=(%+v,%t,%v), want same job", second, replay, err)
		}
		changed := request
		changed.Task = "changed task"
		if _, _, err := store.Admit("provenance-key-three", changed); !errors.Is(err, ErrProvenanceConflict) {
			t.Fatalf("different task on same provenance error=%v, want provenance conflict", err)
		}
		without := Request{Repository: request.Repository, Task: request.Task, Issue: request.Issue}
		if _, _, err := store.Admit("provenance-key-one", without); !errors.Is(err, ErrIdempotencyConflict) {
			t.Fatalf("omitted provenance reusing provenance idempotency key error=%v", err)
		}
		if _, _, err := store.Admit("ordinary-key", without); err != nil {
			t.Fatalf("legacy request without provenance was rejected: %v", err)
		}
		changedVersion := request
		provenance := *request.IssueProvenance
		provenance.Version = strings.Repeat("b", 64)
		changedVersion.IssueProvenance = &provenance
		third, replay, err := store.Admit("provenance-version-two", changedVersion)
		if err != nil || replay || third.ID == first.ID {
			t.Fatalf("new provenance version=(%+v,%t,%v), want new job", third, replay, err)
		}
	})

	t.Run("concurrent identical admissions share one job", func(t *testing.T) {
		store := newStore(t)
		const callers = 16
		type result struct {
			job    Snapshot
			replay bool
			err    error
		}
		start := make(chan struct{})
		results := make(chan result, callers)
		var wg sync.WaitGroup
		for i := 0; i < callers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				job, replay, err := store.Admit("shared-key", Request{Repository: "widget", Task: "same task"})
				results <- result{job: job, replay: replay, err: err}
			}()
		}
		close(start)
		wg.Wait()
		close(results)

		var jobID string
		newAdmissions := 0
		for result := range results {
			if result.err != nil {
				t.Errorf("concurrent Admit() error: %v", result.err)
				continue
			}
			if jobID == "" {
				jobID = result.job.ID
			}
			if result.job.ID != jobID {
				t.Errorf("concurrent admissions returned IDs %q and %q", jobID, result.job.ID)
			}
			if !result.replay {
				newAdmissions++
			}
		}
		if jobID == "" {
			t.Fatal("no concurrent admission returned a job")
		}
		if newAdmissions != 1 {
			t.Errorf("new admissions = %d, want exactly one", newAdmissions)
		}
		if retained, err := store.Get(jobID); err != nil || retained.ID != jobID {
			t.Fatalf("retained concurrently admitted job = (%+v, %v), want %q", retained, err, jobID)
		}
		if _, _, err := store.Admit("shared-key", Request{Repository: "widget", Task: "different"}); !errors.Is(err, ErrIdempotencyConflict) {
			t.Errorf("changed-payload replay error = %v, want conflict", err)
		}
	})

	t.Run("lifecycle and history", func(t *testing.T) {
		store := newStore(t)
		job, _, err := store.Admit("lifecycle-key", Request{Repository: "widget", Task: "task"})
		if err != nil {
			t.Fatal(err)
		}
		claimed, err := store.ClaimNext()
		if err != nil || claimed.ID != job.ID || claimed.Status != StatusRunning {
			t.Fatalf("claim = (%+v, %v), want running job %q", claimed, err, job.ID)
		}
		if err := store.AddEvent(job.ID, "verification", "tests passed"); err != nil {
			t.Fatal(err)
		}
		verification := VerificationEvidence{
			Checks:      []VerificationCheck{{Name: "check-01", Outcome: "passed"}},
			Limitations: []string{LimitationAgentNotVerdict},
		}
		if err := store.RecordVerificationEvidence(job.ID, verification); err != nil {
			t.Fatal(err)
		}
		if err := store.Finish(job.ID, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		got, err := store.Get(job.ID)
		if err != nil || got.Status != StatusSucceeded || got.Verification == nil || len(got.Verification.Checks) != 1 || got.Verification.Checks[0] != verification.Checks[0] || len(got.Verification.Limitations) != 1 || got.Verification.Limitations[0] != LimitationAgentNotVerdict {
			t.Fatalf("Get() = (%+v, %v), want succeeded job with durable verification evidence", got, err)
		}
		history, err := store.History(job.ID)
		if err != nil || len(history.Events) != 4 || history.Events[2].Type != "verification" || history.Events[3].Type != string(StatusSucceeded) {
			t.Fatalf("History() = (%+v, %v), want queued/running/verification/succeeded events", history, err)
		}
		report, err := store.Recover(context.Background())
		if err != nil || len(report.Terminal) != 1 || report.Terminal[0].ID != job.ID || len(report.Resume) != 0 || len(report.NeedsOperator) != 0 {
			t.Fatalf("Recover() = (%+v, %v), want terminal job retained without replay", report, err)
		}
	})

	t.Run("named checks and the no-project-checks limitation round-trip", func(t *testing.T) {
		store := newStore(t)
		job, _, err := store.Admit("named-checks-key", Request{Repository: "widget", Task: "task"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.ClaimNext(); err != nil {
			t.Fatal(err)
		}
		want := VerificationEvidence{
			Checks:      []VerificationCheck{{Name: VerificationCheckTests, Outcome: VerificationPassed}, {Name: VerificationCheckBuild, Outcome: VerificationFailed}},
			Limitations: []string{LimitationNoProjectChecksFound},
		}
		if err := store.RecordVerificationEvidence(job.ID, want); err != nil {
			t.Fatal(err)
		}
		if err := store.Finish(job.ID, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		got, err := store.Get(job.ID)
		if err != nil || got.Verification == nil || !reflect.DeepEqual(got.Verification.Checks, want.Checks) || !reflect.DeepEqual(got.Verification.Limitations, want.Limitations) {
			t.Fatalf("Get() verification = (%+v, %v), want named checks and limitation %+v", got.Verification, err, want)
		}
	})

	t.Run("claim and queued cancellation are atomic against each other", func(t *testing.T) {
		store := newStore(t)
		job, _, err := store.Admit("claim-cancel-race", Request{Repository: "widget", Task: "claim and cancellation must have one winner"})
		if err != nil {
			t.Fatal(err)
		}

		start := make(chan struct{})
		ready := make(chan struct{}, 2)
		claims := make(chan struct {
			job Snapshot
			err error
		}, 1)
		cancellations := make(chan struct {
			job Snapshot
			err error
		}, 1)
		go func() {
			ready <- struct{}{}
			<-start
			claimed, err := store.ClaimNext()
			claims <- struct {
				job Snapshot
				err error
			}{claimed, err}
		}()
		go func() {
			ready <- struct{}{}
			<-start
			canceled, err := store.Cancel(job.ID)
			cancellations <- struct {
				job Snapshot
				err error
			}{canceled, err}
		}()
		<-ready
		<-ready
		close(start)

		claim := <-claims
		cancellation := <-cancellations
		if claim.err == nil {
			if claim.job.ID != job.ID || claim.job.Status != StatusRunning {
				t.Fatalf("successful claim = (%+v, %v), want the running job %q", claim.job, claim.err, job.ID)
			}
			if cancellation.err != nil || cancellation.job.Status != StatusRunning || !cancellation.job.CancellationRequested {
				t.Fatalf("cancel after claim = (%+v, %v), want running with cancellation requested", cancellation.job, cancellation.err)
			}
		} else if errors.Is(claim.err, ErrNoQueuedJobs) {
			if cancellation.err != nil || cancellation.job.Status != StatusCanceled {
				t.Fatalf("cancel before claim = (%+v, %v), want canceled", cancellation.job, cancellation.err)
			}
		} else {
			t.Fatalf("claim error = %v, want successful claim or ErrNoQueuedJobs", claim.err)
		}

		got, err := store.Get(job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if claim.err == nil {
			if got.Status != StatusRunning || !got.CancellationRequested {
				t.Fatalf("job after claim/cancel race = %+v, want running with cancellation requested", got)
			}
		} else if got.Status != StatusCanceled || got.CancellationRequested {
			t.Fatalf("job after cancel/claim race = %+v, want canceled without a claim", got)
		}
		if _, err := store.ClaimNext(); !errors.Is(err, ErrNoQueuedJobs) {
			t.Fatalf("second claim after race = %v, want ErrNoQueuedJobs", err)
		}
		history, err := store.History(job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if claim.err == nil {
			if len(history.Events) != 3 || history.Events[1].Type != string(StatusRunning) || history.Events[2].Type != "cancel_requested" {
				t.Fatalf("claimed job history = %+v, want queued/running/cancel_requested without terminal event", history.Events)
			}
		} else if len(history.Events) != 2 || history.Events[1].Type != string(StatusCanceled) {
			t.Fatalf("canceled job history = %+v, want queued/canceled without a running event", history.Events)
		}
	})

	t.Run("cancel queued work without claiming it", func(t *testing.T) {
		store := newStore(t)
		job, _, err := store.Admit("cancel-queued", Request{Repository: "widget", Task: "task"})
		if err != nil {
			t.Fatal(err)
		}
		canceled, err := store.Cancel(job.ID)
		if err != nil || canceled.Status != StatusCanceled {
			t.Fatalf("Cancel() = (%+v, %v), want canceled queued job", canceled, err)
		}
		if _, err := store.ClaimNext(); !errors.Is(err, ErrNoQueuedJobs) {
			t.Fatalf("ClaimNext() after queued cancellation = %v, want ErrNoQueuedJobs", err)
		}
		history, err := store.History(job.ID)
		if err != nil || len(history.Events) != 2 || history.Events[1].Type != string(StatusCanceled) {
			t.Fatalf("canceled queued history = (%+v, %v), want queued/canceled", history, err)
		}
		if _, err := store.Cancel(job.ID); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("repeated terminal Cancel() = %v, want ErrInvalidTransition", err)
		}
	})

	t.Run("request running cancellation without terminalizing early", func(t *testing.T) {
		store := newStore(t)
		job, _, err := store.Admit("cancel-running", Request{Repository: "widget", Task: "task"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.ClaimNext(); err != nil {
			t.Fatal(err)
		}
		requested, err := store.Cancel(job.ID)
		if err != nil || requested.Status != StatusRunning || !requested.CancellationRequested {
			t.Fatalf("Cancel() = (%+v, %v), want running with cancellation requested", requested, err)
		}
		repeated, err := store.Cancel(job.ID)
		if err != nil || repeated.Status != StatusRunning || !repeated.CancellationRequested {
			t.Fatalf("repeated Cancel() = (%+v, %v), want same pending request", repeated, err)
		}
		history, err := store.History(job.ID)
		if err != nil || len(history.Events) != 3 || history.Events[2].Type != "cancel_requested" {
			t.Fatalf("pending cancellation history = (%+v, %v), want one cancel_requested event", history, err)
		}
		if err := store.Finish(job.ID, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		finished, err := store.Get(job.ID)
		if err != nil || finished.Status != StatusSucceeded || finished.CancellationRequested {
			t.Fatalf("finished cancellation = (%+v, %v), want executor-selected terminal state", finished, err)
		}
		history, err = store.History(job.ID)
		if err != nil || len(history.Events) != 4 || history.Events[3].Type != string(StatusSucceeded) {
			t.Fatalf("finished cancellation history = (%+v, %v), want terminal event after request", history, err)
		}
	})

	t.Run("close cancels queued work", func(t *testing.T) {
		store := newStore(t)
		job, _, err := store.Admit("queued-key", Request{Repository: "widget", Task: "task"})
		if err != nil {
			t.Fatal(err)
		}
		store.Close()
		got, err := store.Get(job.ID)
		if err != nil || got.Status != StatusCanceled {
			t.Fatalf("Get() after Close() = (%+v, %v), want canceled", got, err)
		}
		if _, err := store.WaitClaim(context.Background()); !errors.Is(err, ErrManagerClosed) {
			t.Fatalf("WaitClaim() after Close() = %v, want ErrManagerClosed", err)
		}
	})
}

func TestRecoveryDispositionRequiresOperatorForRunningJobs(t *testing.T) {
	tests := []struct {
		status Status
		want   RecoveryDisposition
	}{
		{StatusQueued, RecoveryResume},
		{StatusRunning, RecoveryNeedsOperator},
		{StatusSucceeded, RecoveryRetainTerminal},
		{StatusFailed, RecoveryRetainTerminal},
		{StatusCanceled, RecoveryRetainTerminal},
		{Status("unknown"), RecoveryNeedsOperator},
	}
	for _, test := range tests {
		t.Run(string(test.status), func(t *testing.T) {
			if got := RecoveryDispositionFor(test.status); got != test.want {
				t.Fatalf("RecoveryDispositionFor(%q) = %q, want %q", test.status, got, test.want)
			}
		})
	}
}

func TestLocalStoreRecoveryReportsQueuedAsResumableAndRunningAsUncertain(t *testing.T) {
	store, err := NewManager(Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 4})
	if err != nil {
		t.Fatal(err)
	}
	queued, _, err := store.Admit("queued", Request{Repository: "widget", Task: "queued"})
	if err != nil {
		t.Fatal(err)
	}
	running, _, err := store.Admit("running", Request{Repository: "widget", Task: "running"})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimNext()
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != queued.ID {
		t.Fatalf("first claimed job = %q, want FIFO queued job %q", claimed.ID, queued.ID)
	}
	report, err := store.Recover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Resume) != 1 || report.Resume[0].ID != running.ID {
		t.Fatalf("resumable jobs = %+v, want queued job %q", report.Resume, running.ID)
	}
	if len(report.NeedsOperator) != 1 || report.NeedsOperator[0].ID != claimed.ID {
		t.Fatalf("operator-recovery jobs = %+v, want claimed job %q", report.NeedsOperator, claimed.ID)
	}
}

func TestLocalManagerOperationalSummaryIsBoundedAndAggregated(t *testing.T) {
	store, err := NewManager(Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 3, MaxEventsPerJob: 4})
	if err != nil {
		t.Fatal(err)
	}
	first, _, err := store.Admit("summary-1", Request{Repository: "widget", Task: "secret task one"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	second, _, err := store.Admit("summary-2", Request{Repository: "widget", Task: "secret task two"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.OperationalSummary(context.Background())
	if err != nil || before.RetainedRecords != 2 || before.RecordLimit != 3 || before.QueueCapacity != 1 || before.Queued != 1 || before.Running != 1 || !before.QueueSaturated {
		t.Fatalf("summary with active and queued jobs = (%+v, %v)", before, err)
	}
	//lint:ignore SA1012 tests the nil-context guard
	if _, err := store.OperationalSummary(nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("OperationalSummary(nil) error = %v, want ErrInvalidInput", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.OperationalSummary(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("OperationalSummary(canceled context) error = %v, want context.Canceled", err)
	}
	if err := store.Finish(first.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(second.ID, StatusFailed); err != nil {
		t.Fatal(err)
	}
	third, _, err := store.Admit("summary-3", Request{Repository: "widget", Task: "secret task three"})
	if err != nil {
		t.Fatal(err)
	}
	summary, err := store.OperationalSummary(context.Background())
	if err != nil || summary.RetainedRecords != 3 || summary.Queued != 1 || summary.Running != 0 || summary.Succeeded != 1 || summary.Failed != 1 || summary.Canceled != 0 || !summary.QueueSaturated {
		t.Fatalf("terminal/queued summary = (%+v, %v)", summary, err)
	}
	store.Close()
	afterClose, err := store.OperationalSummary(context.Background())
	if err != nil || afterClose.Canceled != 1 || afterClose.QueueSaturated {
		t.Fatalf("summary after queued cancellation = (%+v, %v), third=%s", afterClose, err, third.ID)
	}
}

func TestStoreRecoveryHonorsCanceledContext(t *testing.T) {
	store, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Admit("cancel-recovery", Request{Repository: "widget", Task: "task"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.Recover(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Recover() error = %v, want context.Canceled", err)
	}
}

func TestWaitClaimUsesWorkerOwnershipLimit(t *testing.T) {
	store, err := NewManager(Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 4})
	if err != nil {
		t.Fatal(err)
	}
	first, _, err := store.Admit("first", Request{Repository: "widget", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := store.Admit("second", Request{Repository: "widget", Task: "second"})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.WaitClaim(context.Background())
	if err != nil || claimed.ID != first.ID {
		t.Fatalf("first claim = (%+v, %v), want %q", claimed, err, first.ID)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := store.WaitClaim(ctx)
		result <- err
	}()
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("claim while worker is owned = %v, want context cancellation", err)
	}
	if err := store.Finish(first.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	claimed, err = store.WaitClaim(context.Background())
	if err != nil || claimed.ID != second.ID {
		t.Fatalf("claim after ownership released = (%+v, %v), want %q", claimed, err, second.ID)
	}
}

func TestRunModelMemory(t *testing.T) {
	m := testManager(t, testConfig())
	t.Cleanup(m.Close)
	runModelContract(t, m)
}
func TestRunModelSQLite(t *testing.T) {
	s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "model.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.CloseStore() })
	runModelContract(t, s)
	path := s.dbPath
	if err := s.CloseStore(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.CloseStore()
	checkRunTotals(t, reopened)
	if _, err := reopened.db.Exec(`UPDATE factory_job_verification_evidence SET evidence_json=json_set(evidence_json,'$.run.usage.input',-1) WHERE job_id=(SELECT job_id FROM factory_job_verification_evidence LIMIT 1)`); err != nil {
		t.Fatal(err)
	}
	totals, err := reopened.Usage(t.Context(), OpenProjects{All: true}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err == nil || len(totals.ByProject)+len(totals.ByAgent) != 0 {
		t.Fatalf("invalid stored usage: %+v %v", totals, err)
	}
}
func TestPostgresRunModel(t *testing.T) {
	s := postgresTicketStore(t)
	runModelContract(t, s)
	schema := currentTestSchema(t, s.db)
	if err := s.CloseStore(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewPostgresStore(postgresDBForSchema(t, postgrestest.URL(t), schema), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.CloseStore()
	checkRunTotals(t, reopened)
}

// runModelContract changes the chosen model while a claimed run is still working.
func runModelContract(t *testing.T, s ThreadStore) {
	claim := func(key, agent, model string) AttemptClaim {
		t.Helper()
		selection := HarnessSelection{Agent: agent, Revision: 1, Provider: "openai", Model: model}
		var a AttemptClaim
		var err error
		switch st := s.(type) {
		case *PostgresStore:
			a, err = st.ClaimRemoteAttemptWithHarness(context.Background(), key, "worker-"+key, "boot-"+key, []string{"widget"}, false, []string{agent}, []HarnessSelection{selection})
		case *LocalManager:
			st.config.LocalHarness = selection
			a, err = s.ClaimNextAttempt()
		case *SQLiteStore:
			st.config.LocalHarness = selection
			a, err = s.ClaimNextAttempt()
		}
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	finish := func(a AttemptClaim, model string) {
		t.Helper()
		evidence := VerificationEvidence{Run: a.ProcessAttempt().ProcessRun()}
		evidence.Run.Usage = &ModelUsage{Model: "actual", Input: new(int64(12)), Cached: new(int64(0))}
		var err error
		if pg, ok := s.(*PostgresStore); ok {
			err = pg.FinishRemoteAttempt(a.Attempt, StatusSucceeded, evidence)
		} else if err = s.RecordVerificationEvidenceForAttempt(a.Attempt, evidence); err == nil {
			err = s.FinishAttempt(a.Attempt, StatusSucceeded)
		}
		if err != nil {
			t.Fatal(err)
		}
		job, err := s.Get(a.Job.ID)
		if err != nil || job.Verification == nil || job.Verification.Run == nil || !reflect.DeepEqual(*job.Verification.Run, RunSummary{Service: "openai", Model: model, Isolation: IsolationProcess, Usage: evidence.Run.Usage}) {
			t.Fatalf("run evidence = %+v err=%v, want model %s", job.Verification, err, model)
		}
	}
	for _, key := range []string{"model-first", "model-second"} {
		if _, _, err := s.Admit(key, Request{Repository: "widget", Task: "work"}); err != nil {
			t.Fatal(err)
		}
	}
	first := claim("model-first", "codex", "model-one")
	second := claim("model-second", "codex", "model-two")
	finish(first, "model-one")
	finish(second, "model-two")
	checkRunTotals(t, s)
	totals, err := s.Usage(context.Background(), OpenProjects{All: true}, first.Job.CreatedAt, second.Job.CreatedAt)
	if err != nil || totals.ByProject["widget"].Runs != 1 {
		t.Fatalf("half-open range: %+v %v", totals, err)
	}
	// A later job in another project must hide even the completed first run.
	mixed, _, err := s.AdmitThreadAs("mixed", "alice", Request{Repository: "widget", Task: "first", Agent: "pi"})
	if err != nil {
		t.Fatal(err)
	}
	finish(claim("mixed", "pi", "model-three"), "model-three")
	if _, _, _, err := s.AdmitThreadJobAs(mixed.Thread.ID, "follow", "alice", Request{Repository: "secret", Task: "follow"}); err != nil {
		t.Fatal(err)
	}
	totals, err = s.Usage(t.Context(), OpenProjects{All: true}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err != nil || totals.ByAgent["pi"].Runs != 1 || totals.ByProject["widget"].Runs != 3 {
		t.Fatalf("full view: %+v %v", totals, err)
	}
	checkRunTotals(t, s)
}

func checkRunTotals(t *testing.T, s Store) {
	t.Helper()
	from, to := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	totals, err := s.Usage(context.Background(), OpenProjects{Aliases: []string{"widget"}}, from, to)
	g := totals.ByProject["widget"]
	if err != nil || g.Runs != 2 || g.Reported != 2 || g.Input == nil || *g.Input != 24 || g.Cached == nil || *g.Cached != 0 || g.Output != nil || len(totals.ByAgent) != 1 {
		t.Fatalf("usage: %+v %v", totals, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := s.Usage(ctx, OpenProjects{All: true}, from, to); !errors.Is(err, context.Canceled) || len(got.ByProject)+len(got.ByAgent) != 0 {
		t.Fatalf("canceled: %+v %v", got, err)
	}
	empty, err := s.Usage(context.Background(), OpenProjects{}, from, to)
	if err != nil || len(empty.ByAgent)+len(empty.ByProject) != 0 {
		t.Fatalf("no access: %+v %v", empty, err)
	}
}
