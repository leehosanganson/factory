package restjobs

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/secretscan"
)

func initialDelivery(t *testing.T) (*PostgresStore, AttemptClaim, string) {
	s := postgresTicketStore(t)
	ctx := context.Background()
	ticket, _, err := s.AdmitThreadAs("publication-retry", "alice", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.ClaimRemoteAttempt(ctx, "policy-claim", "remote-worker", "remote-boot", []string{"widget"}, false)
	if err != nil {
		t.Fatal(err)
	}

	p := RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}
	if _, err = s.BindRemotePublicationPolicy(a.Attempt, p); err != nil {
		t.Fatal(err)
	}
	commit := strings.Repeat("a", 40)
	if err = s.RecordDeliveryIntent(a.Attempt, commit, []byte(`{"title":"exact"}`)); err != nil {
		t.Fatal(err)
	}
	return s, a, ticket.Thread.ID
}

func TestPostgresAutomaticCorrectionCheck(t *testing.T) {
	s, first, thread := initialDelivery(t)
	ctx := t.Context()
	out := testDelivery(first.Job.ID)
	must(t, s.FinishRemotePublicationAttempt(first.Attempt, StatusSucceeded, VerificationEvidence{}, RemotePublicationResult{Outcome: &out}))
	_, _, _, err := s.AdmitThreadJobAs(thread, "correct", "alice", Request{Repository: "widget", Task: "correct"})
	must(t, err)
	worker := first.Attempt.WorkerID
	a, err := s.ClaimRemoteAttempt(ctx, "correction", worker, "boot", []string{"widget"}, false)
	must(t, err)
	_, err = s.BindRemotePublicationPolicy(a.Attempt, RemotePublicationPolicy{Provider: "github", Repository: out.Repository, BaseBranch: "main"})
	must(t, err)
	out.Commit = strings.Repeat("b", 40)
	must(t, s.RecordDeliveryIntent(a.Attempt, out.Commit, []byte(`{}`)))
	must(t, s.FinishRemotePublicationAttempt(a.Attempt, StatusFailed, VerificationEvidence{Failure: FailurePublish}, RemotePublicationResult{Uncertain: true}))
	_, err = s.db.Exec(`UPDATE factory_deliveries SET changed_at=now()-interval '6 seconds'`)
	must(t, err)
	if d, err := s.TakeWorkerDelivery(ctx, worker, "old", true, false); err != nil || d != nil {
		t.Fatal("older worker took the correction", err)
	}
	d, err := s.TakeDelivery(ctx, worker, "new")
	if err != nil || d == nil || !d.Check || d.Policy.Branch != out.Branch || d.Policy.PullNumber != out.Number || d.Commit != out.Commit {
		t.Fatal("did not check the same pull request and new commit", err)
	}
	must(t, s.ResolveDelivery(ctx, d.JobID, worker, "new", d.OwnerToken, d.Version, &out, false))
	updated, err := s.GetThread(thread)
	if err != nil || updated.Jobs[1].Status != StatusSucceeded || updated.Thread.CompletedAt != nil {
		t.Fatal("expected a confirmed correction on an open ticket", err)
	}
}

func TestPostgresMovedCorrectionCheck(t *testing.T) {
	w := newFilesWorld(t)
	s, ctx := w.store, t.Context()
	thread, first := w.ticket("widget")
	w.want("one", first)
	original := w.claims[first].Attempt
	out := testDelivery(first)
	policy := RemotePublicationPolicy{Provider: "github", Repository: out.Repository, BaseBranch: "main"}
	_, err := s.BindRemotePublicationPolicy(original, policy)
	must(t, err, s.RecordRemotePublicationCommit(original, out.Commit))
	must(t, s.FinishRemotePublicationAttempt(original, StatusSucceeded, VerificationEvidence{}, RemotePublicationResult{Outcome: &out}))
	correct := Request{Repository: "widget", Agent: "writer", Task: "correct"}
	_, _, _, err = s.AdmitThreadJobAs(thread, w.key(), "alice", correct)
	must(t, err)
	folders := FolderEligibility{MovedAgents: []string{"writer"}, ReviewDestinations: map[string]RemotePublicationPolicy{"widget": policy}}
	claim, err := s.ClaimRemoteAttemptWithFolders(ctx, w.key(), "two", "boot", []string{"widget"}, folders, true, folders.MovedAgents, []HarnessSelection{{Agent: "writer", SessionRevision: 2}})
	must(t, err)
	if err := s.FinishRemoteAttempt(claim.Attempt, StatusFailed, VerificationEvidence{Failure: FailureDescriptionPermission}); err == nil {
		t.Fatal("accepted a refused description edit before a send")
	}
	out.Commit = strings.Repeat("b", 40)
	must(t, s.RecordDeliveryIntent(claim.Attempt, out.Commit, []byte(`{}`)))
	must(t, s.FinishRemotePublicationAttempt(claim.Attempt, StatusFailed, VerificationEvidence{Failure: FailurePublish}, RemotePublicationResult{Uncertain: true}))
	_, err = s.db.Exec(`UPDATE factory_deliveries SET changed_at=now()-interval '6 seconds'`)
	must(t, err)
	if d, err := s.TakeDelivery(ctx, "one", "boot"); err != nil || d != nil {
		t.Fatal("original Worker took the moved check", err)
	}
	d, err := s.TakeDelivery(ctx, "two", "boot")
	if err != nil || d == nil || !d.Check || !d.Policy.Moved || d.Commit != out.Commit || d.Policy.Branch != out.Branch || d.Policy.PullNumber != out.Number {
		t.Fatal("missing automatic check for the moved correction", err)
	}
	if _, _, _, err := s.AdmitThreadJobAs(thread, w.key(), "alice", correct); err != ErrDeliveryBusy {
		t.Fatal("expected active check to block another correction", err)
	}
	must(t, s.ResolveDelivery(ctx, d.JobID, "two", "boot", d.OwnerToken, d.Version, &out, false))
	next := w.next(thread, "widget")
	w.files(next, false, "two")
	if local, err := s.LocalFilesWorker(next, false, policy); err != nil || local != "" {
		t.Fatal("confirmed correction could not move again", local, err)
	}
}

func TestPostgresAutomaticDeliveryChecks(t *testing.T) {
	for _, end := range []string{"confirmed", "no answer", "lost acknowledgement", "absent", "manual"} {
		t.Run(end, func(t *testing.T) {
			s, a, _ := initialDelivery(t)
			ctx, id, worker := t.Context(), a.Job.ID, a.Attempt.WorkerID
			must(t, s.FinishRemotePublicationAttempt(a.Attempt, StatusFailed, VerificationEvidence{Failure: FailurePublish}, RemotePublicationResult{Uncertain: true}))
			state := func(want string) {
				t.Helper()
				rows, err := s.Deliveries(ctx, []string{id})
				if err != nil || rows[id].State != want || rows[id].Tries != 1 {
					t.Fatalf("want %s, got %+v %v", want, rows[id], err)
				}
			}
			age := func(seconds int) {
				_, err := s.db.Exec(`UPDATE factory_deliveries SET changed_at=now()-$1*interval '1 second' WHERE job_id=$2`, seconds, id)
				must(t, err)
			}
			take := func(want bool) *DeliveryTask {
				t.Helper()
				d, err := s.TakeDelivery(ctx, worker, "boot")
				if err != nil || (d != nil) != want || d != nil && (!d.Check || d.JobID != id || d.Allowed) {
					t.Fatalf("wanted check=%t, got task=%t %v", want, d != nil, err)
				}
				return d
			}
			for i, seconds := range []int{5, 15, 45} {
				state("check")
				if s.QueueDelivery(ctx, id, false) == nil {
					t.Fatal("automatic check allowed send")
				}
				age(seconds - 2)
				take(false)
				if end == "manual" && i == 0 {
					for range 2 {
						must(t, s.QueueDelivery(ctx, id, true))
					}
				} else {
					age(seconds + 1)
				}
				if i == 1 {
					var err error
					s, err = NewPostgresStore(s.db, testConfig())
					must(t, err)
				}
				d := take(true)
				state("checking")
				take(false)
				if end == "lost acknowledgement" && i == 0 {
					age(130)
					if s.ResolveDelivery(ctx, id, worker, "boot", d.OwnerToken, d.Version, nil, true) == nil {
						t.Fatal("accepted late answer")
					}
					must(t, s.RecoverDeliveries(ctx))
					continue
				}
				if end == "confirmed" && i == 1 {
					out := testDelivery(id)
					must(t, s.ResolveDelivery(ctx, id, worker, "boot", d.OwnerToken, d.Version, &out, false))
					job, err := s.Get(id)
					if err != nil || job.Status != StatusSucceeded || job.Provider == nil || job.Provider.Number != out.Number {
						t.Fatal("not confirmed", err)
					}
					take(false)
					return
				}
				must(t, s.ResolveDelivery(ctx, id, worker, "boot", d.OwnerToken, d.Version, nil, end == "absent" || end == "manual"))
			}
			age(300)
			take(false)
			if end == "absent" || end == "manual" {
				state("refused")
				return
			}
			state("uncertain")
			must(t, s.QueueDelivery(ctx, id, true))
			take(true)
		})
	}
}

func TestPostgresDeliveryDescriptionRefused(t *testing.T) {
	for _, reason := range []Failure{FailureDescriptionPermission, FailureDescriptionMissing, FailureDescriptionInvalid} {
		t.Run(string(reason), func(t *testing.T) { checkDescriptionRefused(t, reason) })
	}
}

func checkDescriptionRefused(t *testing.T, reason Failure) {
	s, a, _ := initialDelivery(t)
	ctx, id := t.Context(), a.Job.ID
	must(t, s.FinishRemotePublicationAttempt(a.Attempt, StatusFailed, VerificationEvidence{Failure: reason}, RemotePublicationResult{}))
	for range 2 {
		_, err := s.db.Exec("UPDATE factory_deliveries SET changed_at=now()-interval '5 minutes'")
		must(t, err)
		rows, err := s.Deliveries(ctx, []string{id})
		must(t, err)
		if rows[id].State != "refused" || rows[id].Failure != reason || s.QueueDelivery(ctx, id, true) == nil {
			t.Fatal("description refusal became checkable")
		}
		if d, err := s.TakeDelivery(ctx, a.Attempt.WorkerID, "boot"); err != nil || d != nil {
			t.Fatal("unexpected automatic check", err)
		}
		must(t, s.QueueDelivery(ctx, id, false))
		d, err := s.TakeDelivery(ctx, a.Attempt.WorkerID, "boot")
		must(t, err)
		must(t, s.ResolveCheckedDelivery(ctx, id, a.Attempt.WorkerID, "boot", d.OwnerToken, d.Version, nil, true, nil, reason))
	}
}

func TestPostgresCanceledBeforeDispatch(t *testing.T) {
	s, a, _ := initialDelivery(t)
	if _, err := s.Cancel(a.Job.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.FinishRemotePublicationAttempt(a.Attempt, StatusCanceled, VerificationEvidence{}, RemotePublicationResult{NotSent: true}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ProviderAttempt(a.Job.ID); err == nil {
		t.Fatal("unused intent still pending")
	}
	if d, err := s.Deliveries(t.Context(), []string{a.Job.ID}); err != nil || len(d) != 0 {
		t.Fatalf("canceled job offered recovery: %+v, %v", d, err)
	}
}

func TestPostgresExpiredInitialDelivery(t *testing.T) {
	s, a, thread := initialDelivery(t)
	id, ctx := a.Job.ID, t.Context()
	if _, err := s.db.Exec("UPDATE factory_rest_worker_ownership SET lease_until=now()-interval '1 minute'"); err != nil {
		t.Fatal(err)
	}
	if !s.RecoveryNeeded(id) {
		t.Fatal("expired job not marked for recovery")
	}
	if err := s.RecoverDeliveries(ctx); err != nil {
		t.Fatal(err)
	}
	if summary, err := s.OperationalSummary(ctx); err != nil || summary.RecoveryNeeded != 0 {
		t.Fatal("stale recovery count", summary.RecoveryNeeded, err)
	}
	snapshot, err := s.GetThread(thread)
	if err != nil || snapshot.Jobs[0].Status != StatusFailed {
		t.Fatal("job was not released", err)
	}
	if s.QueueDelivery(ctx, id, false) == nil || s.QueueDelivery(ctx, id, true) != nil {
		t.Fatal("must check first")
	}
	d, err := s.TakeDelivery(ctx, a.Attempt.WorkerID, "boot")
	if err != nil || d == nil || !d.Check {
		t.Fatal("missing check", err)
	}
	if err = s.ResolveDelivery(ctx, id, a.Attempt.WorkerID, "boot", d.OwnerToken, d.Version, nil, true); err != nil {
		t.Fatal(err)
	}
	if deliveries, err := s.Deliveries(ctx, []string{id}); err != nil || deliveries[id].Failure != FailureNotFound {
		t.Fatalf("negative lookup is not proof of a push refusal: %+v, %v", deliveries, err)
	}
	if err = s.QueueDelivery(ctx, id, false); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresQueuedDelivery(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		check, complete, race bool
	}{
		{"restart", false, false, false}, {"complete", true, true, false},
		{"restart versus check", true, false, true}, {"complete versus send", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, a, thread := initialDelivery(t)
			id, worker, ctx := a.Job.ID, a.Attempt.WorkerID, t.Context()
			evidence := VerificationEvidence{Failure: FailurePushRefused}
			want := "refused"
			if tc.check {
				evidence.Failure = FailurePublish
				want = "uncertain"
			}
			if err := s.FinishRemotePublicationAttempt(a.Attempt, StatusFailed, evidence, RemotePublicationResult{Uncertain: tc.check}); err != nil {
				t.Fatal(err)
			}
			if err := s.QueueDelivery(ctx, id, tc.check); err != nil {
				t.Fatal(err)
			}
			taken := make(chan *DeliveryTask, 1)
			take := func() {
				d, err := s.TakeDelivery(ctx, worker, "boot")
				if err != nil {
					t.Error(err)
				}
				taken <- d
			}
			if tc.race {
				go take()
			}
			var err error
			if tc.complete {
				_, err = s.CompleteThreadAs(thread, "alice", false)
			} else {
				_, _, _, err = s.AdmitThreadJobAs(thread, "again", "alice", Request{Repository: "widget", Task: "retry"})
			}
			if !tc.race {
				take()
			}
			if d := <-taken; d != nil {
				if !tc.race || err != ErrDeliveryBusy {
					t.Fatal("dispatch did not block ticket change", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var state string
			var tries int
			if err := s.db.QueryRow("SELECT state,tries FROM factory_deliveries WHERE job_id=$1", id).Scan(&state, &tries); err != nil || state != want || tries != 1 {
				t.Fatal(state, tries, err)
			}
		})
	}
}

func TestPostgresClosedDelivery(t *testing.T) {
	s, a, thread := initialDelivery(t)
	if err := s.FinishRemotePublicationAttempt(a.Attempt, StatusFailed, VerificationEvidence{Failure: FailurePushRefused}, RemotePublicationResult{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteThreadAs(thread, "alice", false); err != nil {
		t.Fatal(err)
	}
	if s.QueueDelivery(t.Context(), a.Job.ID, false) == nil {
		t.Fatal("queued on completed ticket")
	}
}

func TestPostgresRetryChecksSecrets(t *testing.T) {
	for _, approve := range []bool{false, true} {
		s, a, thread := initialDelivery(t)
		ctx := t.Context()
		id := a.Job.ID
		worker := a.Attempt.WorkerID
		if err := s.FinishRemotePublicationAttempt(a.Attempt, StatusFailed, VerificationEvidence{Failure: FailurePushRefused}, RemotePublicationResult{}); err != nil {
			t.Fatal(err)
		}
		if err := s.QueueDelivery(ctx, id, false); err != nil {
			t.Fatal(err)
		}
		task, err := s.TakeDelivery(ctx, worker, "boot")
		if err != nil || task == nil || task.Allowed {
			t.Fatal("unchecked retry")
		}
		report := secretscan.Result{Findings: []secretscan.Finding{{Kind: "Secret", Path: "main.go", Line: 5}}, Total: 1, Checked: true}
		if err := s.ResolveCheckedDelivery(ctx, id, worker, "boot", task.OwnerToken, task.Version, nil, true, &report, ""); err != nil {
			t.Fatal(err)
		}
		if s.QueueDelivery(ctx, id, false) == nil {
			t.Fatal("ordinary retry allowed")
		}
		if approve {
			if err := s.AllowDelivery(ctx, id, task.Commit, "alice"); err != nil {
				t.Fatal(err)
			}
			send, err := s.TakeDelivery(ctx, worker, "boot")
			if err != nil || send == nil || !send.Allowed {
				t.Fatal("missing approval")
			}
			out := ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 7, URL: "https://github.com/acme/widget/pull/7", State: "open", Commit: send.Commit, Branch: "factory/job/" + id}
			if err = s.ResolveDelivery(ctx, id, worker, "boot", send.OwnerToken, send.Version, &out, false); err != nil {
				t.Fatal(err)
			}
		}
		_, job, _, err := s.AdmitThreadJobAs(thread, "again", "alice", Request{Repository: "widget", Task: "again"})
		if err != nil {
			t.Fatal(err)
		}
		if !approve {
			// Bob holds the ticket now, but may not read Alice's earlier run.
			if _, err := s.db.Exec("UPDATE factory_threads SET owner='bob' WHERE id=$1", thread); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.Exec("UPDATE factory_jobs SET submitter='bob' WHERE id=$1", job.ID); err != nil {
				t.Fatal(err)
			}
			_, hint, err := s.PublicationContext(ctx, job.ID, task.Policy)
			if err != nil || strings.Contains(hint, "main.go") || !strings.Contains(hint, "environment") {
				t.Fatal("gave the locations to someone who may not read them", err)
			}
			if _, err := s.db.Exec("UPDATE factory_jobs SET submitter='alice' WHERE id=$1", job.ID); err != nil {
				t.Fatal(err)
			}
		}
		base, hint, err := s.PublicationContext(ctx, job.ID, task.Policy)
		if err != nil {
			t.Fatal(err)
		}
		if approve && (base != task.Commit || hint != "") || !approve && (base != "" || !strings.Contains(hint, "main.go") || !strings.Contains(hint, "line 5") || !strings.Contains(hint, "environment")) {
			t.Fatal("wrong next run context")
		}
	}
}

func TestPostgresDeliveryRefused(t *testing.T) {
	s, a, thread := initialDelivery(t)
	id, worker, ctx := a.Job.ID, a.Attempt.WorkerID, t.Context()
	commit := strings.Repeat("a", 40)
	var err error
	if err = s.FinishRemotePublicationAttempt(a.Attempt, StatusFailed, VerificationEvidence{Failure: FailurePushRefused}, RemotePublicationResult{}); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- s.QueueDelivery(ctx, id, false) }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatal("want exactly one send")
	}
	busy := func() {
		t.Helper()
		if _, err := s.CompleteThreadAs(thread, "alice", false); err != ErrDeliveryBusy {
			t.Fatal("complete", err)
		}
		if _, _, _, err := s.AdmitThreadJobAs(thread, "again", "alice", Request{Repository: "widget", Task: "retry"}); err != ErrDeliveryBusy {
			t.Fatal("admission", err)
		}
	}
	if d, _ := s.TakeDelivery(ctx, "other", "boot"); d != nil {
		t.Fatal("wrong worker")
	}
	d, err := s.TakeDelivery(ctx, worker, "boot")
	if err != nil || d == nil || d.Check || d.Commit != commit || string(d.Text) != `{"title":"exact"}` {
		t.Fatal(d, err)
	}
	busy()
	if len(d.OwnerToken) != 64 || s.ResolveDelivery(ctx, id, worker, "other", d.OwnerToken, d.Version, nil, true) == nil || s.ResolveDelivery(ctx, id, worker, "boot", "guess", d.Version, nil, true) == nil {
		t.Fatal("unfenced delivery")
	}
	// A crash after dispatch loses the answer. The next Worker cannot repeat the write.
	if _, err = s.db.Exec("UPDATE factory_deliveries SET changed_at=$1", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if next, _ := s.TakeDelivery(ctx, worker, "boot"); next != nil || s.QueueDelivery(ctx, id, false) == nil {
		t.Fatal("replayed uncertain write")
	}
	if err = s.QueueDelivery(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	check, err := s.TakeDelivery(ctx, worker, "boot")
	if err != nil || check == nil || !check.Check {
		t.Fatal(check, err)
	}
	if err = s.ResolveDelivery(ctx, id, worker, "boot", d.OwnerToken, d.Version, nil, true); err == nil {
		t.Fatal("stale answer accepted")
	}
	out := ProviderOutcome{Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + id, Commit: commit, Number: 7, URL: "https://github.com/acme/widget/pull/7", State: "open"}
	if err = s.ResolveDelivery(ctx, id, worker, "boot", check.OwnerToken, check.Version, &out, false); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get(id)
	if err != nil || j.Status != StatusSucceeded || j.Provider == nil || j.Provider.Number != 7 || s.QueueDelivery(ctx, id, false) == nil {
		t.Fatal(j, err)
	}
}
