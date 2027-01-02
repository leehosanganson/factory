package restjobs

import (
	"path/filepath"
	"testing"
)

func TestProofTypes(t *testing.T) {
	for data, want := range map[string]string{"GIF87a": "image/gif", "\xff\xd8\xff": "image/jpeg", "RIFF....WEBPVP8 ": "image/webp", "\x1a\x45\xdf\xa3\x42\x82\x84webm": "video/webm", "\x00\x00\x00\x10ftypmp42....": "video/mp4", "<html>": "", "<svg/>": ""} {
		if got := ProofType([]byte(data)); got != want {
			t.Errorf("%q: got %q, want %q", data, got, want)
		}
	}
}

func TestPostgresProofStores(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		m, err := NewManager(testConfig())
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		testProofStore(t, m)
	})
	t.Run("sqlite", func(t *testing.T) {
		name := filepath.Join(privateSQLiteDir(t), "proof.db")
		open := func() *SQLiteStore {
			s, err := OpenSQLiteStore(name, testConfig())
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		s := open()
		id := testProofStore(t, s)
		s.CloseStore()
		s = open()
		defer s.CloseStore()
		if files, err := s.Proofs(t.Context(), id); err != nil || len(files[id]) != 2 {
			t.Fatal(files, err)
		}
	})
	t.Run("postgres", func(t *testing.T) { testProofStore(t, postgresTicketStore(t)) })
}
func testProofStore(t *testing.T, s interface {
	ProofStore
	ThreadStore
	FileRegistry
	ClaimNextAttempt() (AttemptClaim, error)
	FinishAttempt(AttemptHandle, Status) error
}) string {
	ctx := t.Context()
	var first string
	for _, who := range []string{"alice", "bob"} {
		ticket, _, err := s.AdmitThreadAs("proof-"+who, who, Request{Repository: "widget", Task: who})
		if err != nil {
			t.Fatal(err)
		}
		id := ticket.Jobs[0].ID
		claim, err := s.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if err = s.FinishAttempt(claim.Attempt, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		if first == "" {
			first = id
		}
		zip := JobFile{JobID: id, Key: id, Name: "change.zip", MediaType: "application/zip", SHA256: "abc"}
		if err := s.BeginFile(ctx, zip); err != nil {
			t.Fatal(err)
		}
		if err := s.PublishFile(ctx, id); err != nil {
			t.Fatal(err)
		}
		files := []ProofFile{{Proof: Proof{Name: "one.png", Caption: who, MediaType: "image/png"}, Data: []byte(who)}, {Proof: Proof{Name: "bad", Reason: "wrong type"}}}
		if err = s.SaveProof(ctx, claim.Attempt, files[:1]); err != nil {
			t.Fatal(err)
		}
		// Explicitly put the same job back on the queue, not a new ticket round.
		switch store := s.(type) {
		case *LocalManager:
			store.mu.Lock()
			store.jobs[id].snapshot.Status = StatusQueued
			store.queue = append(store.queue, id)
			store.mu.Unlock()
		case *SQLiteStore:
			_, err = store.db.Exec("UPDATE factory_jobs SET status='queued' WHERE id=$1", id)
		case *PostgresStore:
			_, err = store.db.Exec("UPDATE factory_jobs SET status='queued' WHERE id=$1", id)
		}
		if err != nil {
			t.Fatal(err)
		}
		next, err := s.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if err = s.FinishAttempt(next.Attempt, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		if err = s.SaveProof(ctx, claim.Attempt, files[:1]); err == nil {
			t.Error("accepted stale claim")
		}
		if err := s.SaveProof(ctx, next.Attempt, files); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveProof(ctx, next.Attempt, files[1:]); err != nil {
			t.Fatal(err)
		}
		list, err := s.Proofs(ctx, id)
		if err != nil || len(list[id]) != 2 || list[id][0].Key == "" || list[id][1].Reason == "" {
			t.Fatal(list, err)
		}
		data, err := s.ProofData(ctx, id, list[id][0].Key)
		if err != nil || string(data) != who {
			t.Fatal(string(data), err)
		}
		if id != first {
			if _, err := s.ProofData(ctx, first, list[id][0].Key); err == nil {
				t.Fatal("cross-ticket read")
			}
		}
		ready, err := s.ReadyFiles(ctx, []string{id})
		if err != nil || ready[id].Key != id {
			t.Fatal(ready, err)
		}
	}
	return first
}
