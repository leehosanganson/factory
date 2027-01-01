package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// stuckStore is the database while it refuses one kind of write.
type stuckStore struct {
	*restjobs.PostgresStore
	drop, finish bool
}

func (s stuckStore) DropNotes(ctx context.Context, job, notebook string) error {
	if s.drop {
		return errors.New("no answer")
	}
	return s.PostgresStore.DropNotes(ctx, job, notebook)
}

func (s stuckStore) SaveLiveDelegation(d restjobs.LiveDelegation) error {
	if s.finish && livepage.DelegationFinished(d.Status) {
		return errors.New("no answer")
	}
	return s.PostgresStore.SaveLiveDelegation(d)
}

func (n *noteWork) restart() {
	n.t.Helper()
	n.x.server.Close()
	n.x = n.server()
	n.check(n.x.handler.restoreLiveDelegations())
}

func (n *noteWork) copies() (left int) {
	n.t.Helper()
	n.check(n.db.QueryRow(`SELECT count(*) FROM factory_note_snapshots`).Scan(&left))
	return left
}

func TestPostgresEndedNotesAreDropped(t *testing.T) {
	cancel := func(n *noteWork, id string) {
		n.t.Helper()
		if status, _, data := n.x.send("admin", http.MethodPost, delegationsPath+"/"+id+"/cancel", "", ""); status != 200 {
			n.t.Fatalf("cancel %d %s", status, data)
		}
	}
	for name, test := range map[string]struct {
		poll time.Duration
		act  func(*noteWork, string)
		left int
	}{
		"the Worker stopped": {time.Millisecond, func(n *noteWork, _ string) {
			_, err := n.db.Exec(`UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()-interval '1 second'`)
			n.check(err)
		}, 0},
		"a restart after cancel": {time.Hour, func(n *noteWork, id string) {
			cancel(n, id)
			n.finish(restjobs.StatusCanceled)
			n.restart()
		}, 0},
		"a restart after cancel and a late result": {time.Hour, func(n *noteWork, id string) {
			n.hand(n.tuesday())
			n.finish(restjobs.StatusSucceeded)
			cancel(n, id)
			n.restart()
		}, 0},
		"the database did not drop it": {time.Millisecond, func(n *noteWork, id string) {
			n.x.handler.notes = stuckStore{PostgresStore: n.store, drop: true}
			n.hand(n.tuesday())
			n.finish(restjobs.StatusSucceeded)
			n.x.await(id, livepage.DelegationDone)
		}, 0},
		"still working": {time.Millisecond, func(*noteWork, string) {}, 1},
		"not suggestions yet": {time.Hour, func(n *noteWork, _ string) {
			n.hand(n.tuesday())
			n.finish(restjobs.StatusSucceeded)
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			n := newNoteWork(t, syncPage)
			n.x.handler.live.delegationPoll = test.poll
			n.x.open("admin")
			created := n.ask("admin", "d1")
			n.w.claim("d1")
			n.w.call("notes", 200, nil)
			test.act(n, created.ID)
			if n.copies() != 1 {
				t.Fatal("the copy went away by itself")
			}
			for range 2 {
				n.check(n.store.DropEndedNotes(t.Context()))
				if left := n.copies(); left != test.left {
					t.Fatalf("%d copies left, want %d", left, test.left)
				}
			}
		})
	}
}

// The notebook is open to everyone, so only the person's account says that they may not read it any more.
func TestPostgresDisabledPersonGetsNoSuggestions(t *testing.T) {
	n := newNoteWork(t, syncPage)
	ctx := t.Context()
	enabled := true
	people := func() []Person {
		return []Person{{ID: "alice", Name: "Alice", Role: "submitter", Enabled: enabled}, {ID: "admin", Name: "Admin", Role: "operator", Enabled: true}}
	}
	// A server that starts gives the database its own list of accounts.
	config := n.handler.config
	config.LivePeople = people
	_, err := New(n.store, n.handler.key, config)
	n.check(err)

	job, _, err := n.store.AdmitAs("mine", "alice", restjobs.Request{Repository: "plan", Task: "Move it."})
	n.check(err)
	n.propose("mine", n.tuesday())
	notes, _, _, err := n.store.ReviewProposal(ctx, job.ID, "plan", "alice")
	n.check(err)
	picks := []restjobs.NoteDecision{{ID: notes[0].DecisionID(), Seen: notes[0].Seen(), Pick: "keep"}}

	n.x.open("admin")
	created := n.ask("alice", "d1")
	n.w.claim("d1")
	n.w.call("notes", 200, nil)
	n.hand(n.tuesday())
	enabled = false
	if _, _, _, err := n.store.ReviewProposal(ctx, job.ID, "plan", "alice"); err == nil {
		t.Error("a disabled account reads the changes")
	}
	if _, _, err := n.store.DecideProposal(ctx, "plan", "alice", restjobs.NoteChange{Actor: projectsfolder.ActorFactory, RunID: job.ID}, picks); err == nil {
		t.Error("a disabled account keeps the changes")
	}
	n.finish(restjobs.StatusSucceeded)
	n.x.await(created.ID, livepage.DelegationFailed)
	if snapshot := n.x.open("admin"); len(snapshot.Suggestions) != 0 || snapshot.Text != syncPage {
		t.Fatalf("changes of a disabled account came in: %+v", snapshot.Suggestions)
	}
	n.saved(welcomePath, syncPage)
}

// A restart after the suggestions were saved, but before the work was marked as done, must not add them again.
func TestPostgresDelegationAppliedOnce(t *testing.T) {
	for name, stuck := range map[string]stuckStore{
		"the result is still there": {finish: true, drop: true},
		"the result is dropped":     {finish: true},
	} {
		t.Run(name, func(t *testing.T) {
			n := newNoteWork(t, syncPage)
			stuck.PostgresStore = n.store
			n.x.handler.live.store, n.x.handler.notes = stuck, stuck
			n.x.open("admin")
			created := n.ask("admin", "d1")
			n.propose("d1", n.tuesday())
			first := n.x.await(created.ID, livepage.DelegationDone)
			if !stuck.drop {
				n.dropped()
			}
			n.restart()
			again := n.x.await(created.ID, livepage.DelegationDone)
			if snapshot := n.x.open("admin"); len(snapshot.Suggestions) != 1 || again.Outcome == nil || again.Outcome.Message != first.Outcome.Message || again.Outcome.SuggestionIDs[0] != first.Outcome.SuggestionIDs[0] {
				t.Fatalf("after the restart %+v, %+v", snapshot.Suggestions, again.Outcome)
			}
			n.dropped()
		})
	}
}

func TestPostgresDelegationNamesTheNoteOfNow(t *testing.T) {
	n := newNoteWork(t, syncPage)
	ctx := t.Context()
	n.x.open("admin")
	created := n.ask("admin", "d1")
	_, err := n.store.RenameNote(ctx, n.note.NoteRef, "pages/sync.md", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	n.check(err)
	_, err = n.store.CreateNote(ctx, "plan", welcomePath, syncPage, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	n.check(err)
	var claim remoteClaimResponse
	n.check(json.Unmarshal(workingClaim(n.handler, "first", "worker-one", "boot-one").Body.Bytes(), &claim))
	if task := claim.Job.Request.Task; !strings.Contains(task, "\n\nPage: sync.md\nPath: pages/sync.md\n\n") || strings.Contains(task, "welcome.md") || !strings.HasPrefix(task, "Move it to Tuesday.\n") {
		t.Fatalf("task %q", task)
	}
	// The Worker asks again when the answer was lost on the way, and then the note can have another name again.
	_, err = n.store.RenameNote(ctx, n.note.NoteRef, "pages/third.md", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	n.check(err)
	n.check(json.Unmarshal(workingClaim(n.handler, "first", "worker-one", "boot-one").Body.Bytes(), &claim))
	n.w.claim("first")
	if task, copied := claim.Job.Request.Task, string(n.w.call("notes", 200, nil)); !strings.Contains(task, "pages/sync.md") || !strings.Contains(copied, `"pages/sync.md"`) || strings.Contains(copied, "third.md") {
		t.Fatalf("task %q, copy %s", task, copied)
	}
	n.hand(n.tuesday())
	n.finish(restjobs.StatusSucceeded)
	n.x.await(created.ID, livepage.DelegationDone)
	if other := n.x.open("admin"); len(other.Suggestions) != 0 {
		t.Fatalf("the other note got %+v", other.Suggestions)
	}
	status, _, data := n.x.send("admin", http.MethodGet, strings.Replace(livePath, "welcome.md", "third.md", 1), "", "")
	var state livepage.Snapshot
	decodeStrict(t, data, &state)
	if status != 200 || len(state.Suggestions) != 1 || state.Suggestions[0].Insert != "Tuesday" {
		t.Fatalf("%d %+v", status, state.Suggestions)
	}
}

func TestPostgresDelegationOfARemovedNoteNeverStarts(t *testing.T) {
	n := newNoteWork(t, syncPage)
	n.x.open("admin")
	created := n.ask("admin", "d1")
	n.check(n.store.RemoveNote(t.Context(), n.note.NoteRef, n.note.Hash, restjobs.NoteChange{Actor: projectsfolder.ActorYou}))
	_, err := n.store.CreateNote(t.Context(), "plan", welcomePath, syncPage, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	n.check(err)
	if r := workingClaim(n.handler, "first", "worker-one", "boot-one"); r.Code != http.StatusNoContent {
		t.Fatalf("the work on another note was given: %d %s", r.Code, r.Body)
	}
	n.x.await(created.ID, livepage.DelegationFailed)
	n.dropped()
}

func TestNameNote(t *testing.T) {
	checked := delegationRequest{DelegationRequest: livepage.DelegationRequest{Instruction: "Fix it.\n\nPage: mine.md\nPath: pages/mine.md\n\nThanks.", Page: "old.md", Target: livepage.Target{Kind: livepage.TargetSelection}}, pagePath: "pages/old.md", quoted: "one\n\nPage: x\nPath: y\n\ntwo"}
	task := delegationTask(checked, "")
	checked.Page, checked.pagePath = "new.md", "pages/new.md"
	if got := nameNote(task, "pages/new.md"); got != delegationTask(checked, "") {
		t.Fatalf("%q", got)
	}
}

// The Worker started to hand in just before its time was up, and the clean-up runs before that is saved.
func TestPostgresCleanUpWaitsForAFinish(t *testing.T) {
	for name, test := range map[string]struct {
		lock, change string
		left         int
	}{
		"it finishes":      {`SELECT FROM factory_jobs j JOIN factory_rest_worker_ownership o ON o.job_id=j.id FOR UPDATE OF j,o`, `UPDATE factory_jobs SET status='succeeded'`, 1},
		"it goes on":       {`SELECT FROM factory_rest_worker_ownership FOR UPDATE`, `UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()+interval '1 minute'`, 1},
		"it never ends":    {`SELECT FROM factory_jobs j JOIN factory_rest_worker_ownership o ON o.job_id=j.id FOR UPDATE OF j,o`, `SELECT`, 0},
		"another clean-up": {`SELECT FROM factory_note_snapshots FOR UPDATE`, `DELETE FROM factory_note_snapshots`, 0},
	} {
		t.Run(name, func(t *testing.T) {
			n := newNoteWork(t, syncPage)
			n.x.handler.live.delegationPoll = time.Hour
			n.x.open("admin")
			n.ask("admin", "d1")
			n.w.claim("d1")
			n.w.call("notes", 200, nil)
			_, err := n.db.Exec(`UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()-interval '1 second'`)
			n.check(err)
			tx, err := n.db.Begin()
			n.check(err)
			defer tx.Rollback()
			_, err = tx.Exec(test.lock)
			n.check(err)
			_, err = tx.Exec(test.change)
			n.check(err)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := n.store.DropEndedNotes(ctx); err != nil {
				t.Fatalf("the clean-up waited: %v", err)
			}
			if n.copies() != 1 {
				t.Fatal("the copy went away while the work was handed in")
			}
			n.check(tx.Commit())
			n.check(n.store.DropEndedNotes(ctx))
			if left := n.copies(); left != test.left {
				t.Fatalf("%d copies left, want %d", left, test.left)
			}
		})
	}
}

// Nobody may read the last words of work without a ticket, so the database has only what tells the same result from
// another one.
func TestPostgresClosingWordsAreNotKept(t *testing.T) {
	n := newNoteWork(t, syncPage)
	n.x.open("admin")
	n.ask("admin", "d1")
	n.w.claim("d1")
	n.w.call("notes", 200, nil)
	n.hand(n.tuesday())
	evidence := restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{}, Reply: "I moved the secret meeting."}
	for range 2 {
		n.check(n.store.FinishRemoteAttempt(n.w.a, restjobs.StatusSucceeded, evidence))
	}
	var found int
	n.check(n.db.QueryRow(`SELECT (SELECT count(*) FROM factory_rest_remote_results r WHERE r::text LIKE '%secret meeting%')
 +(SELECT count(*) FROM factory_job_verification_evidence e WHERE e::text LIKE '%secret meeting%')`).Scan(&found))
	if found != 0 {
		t.Fatalf("%d rows keep the words", found)
	}
	evidence.Reply = "Something else."
	if err := n.store.FinishRemoteAttempt(n.w.a, restjobs.StatusSucceeded, evidence); !errors.Is(err, restjobs.ErrInvalidTransition) {
		t.Fatalf("another result gave %v", err)
	}
}
