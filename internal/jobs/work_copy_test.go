package restjobs

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSQLiteCopyExpiry(t *testing.T) {
	s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "copy.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer s.CloseStore()
	testCopyExpiry(t, s, s.sqlFiles)
}
func TestPostgresCopyExpiry(t *testing.T) {
	s := postgresTicketStore(t)
	testCopyExpiry(t, s, s.sqlFiles)
}
func testCopyExpiry(t *testing.T, s interface {
	ThreadStore
	replyContractStore
}, f sqlFiles) {
	ctx := t.Context()
	for _, key := range []string{"private", "ordinary", "reply"} {
		ticket, _, err := s.AdmitThreadAs("copy-"+key, "alice", Request{Repository: "widget", Task: key})
		if err != nil {
			t.Fatal(err)
		}
		id := ticket.Jobs[0].ID
		thread := ticket.Thread.ID
		latest := id
		if key == "reply" {
			if _, err := s.AddComment(ctx, Comment{ThreadID: thread, Key: "reply", Author: "bob", Body: "@codex", Directory: MentionDirectory{{Mention: Mention{Kind: "agent", ID: "codex"}}}, Reply: &ReplyPolicy{Repository: "widget", ReadyAgents: []string{"codex"}}}); err != nil {
				t.Fatal(err)
			}
			rows, err := s.ThreadReplies(ctx, thread)
			if err != nil || len(rows) != 1 {
				t.Fatal(rows, err)
			}
			id = rows[0].JobID
		}
		if err = f.BeginFile(ctx, JobFile{Key: key, JobID: id, Name: "work.zip", Size: 1, MediaType: "application/zip", SHA256: strings.Repeat("a", 64)}); err != nil {
			t.Fatal(err)
		}
		if err = f.PublishFile(ctx, key); err != nil {
			t.Fatal(err)
		}
		if key != "ordinary" {
			if err = f.RecordCopy(ctx, id, WorkCopy{Base: strings.Repeat("a", 40), Commit: strings.Repeat("b", 40), LeftOut: 1}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err = s.FinishKeptThreadAs(thread, "alice", false, latest, latest); err != nil {
			t.Fatal(err)
		}
		check := func(cutoff time.Time, want bool) {
			t.Helper()
			if err := f.ExpireCopies(ctx, cutoff); err != nil {
				t.Fatal(err)
			}
			ready, err := f.ReadyFiles(ctx, []string{id})
			if err != nil || (len(ready) == 1) != want {
				t.Fatal(key, ready, err)
			}
		}
		check(time.Now().Add(-time.Hour), true)
		if _, err = s.ReopenKeptThreadAs(thread, "alice", false, latest); err != nil {
			t.Fatal(err)
		}
		check(time.Now().Add(time.Hour), true)
		cut := time.Now()
		time.Sleep(time.Millisecond * 3)
		if _, err = s.FinishKeptThreadAs(thread, "alice", false, latest, latest); err != nil {
			t.Fatal(err)
		}
		check(cut, true)
		check(time.Now().Add(time.Hour), key == "ordinary")
	}
}
