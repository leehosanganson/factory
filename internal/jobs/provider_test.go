package restjobs

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSQLiteReconcileProviderOutcomeAlwaysFailsClosed(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "provider-reconcile.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()

	job, _, err := store.Admit("provider-reconcile", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.Get(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	beforeHistory, err := store.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}

	outcome := ProviderOutcome{
		Provider: "github", Repository: "acme/widget", Number: 42,
		URL: "https://github.com/acme/widget/pull/42", Branch: "factory/job/" + job.ID,
		Commit: "abc1234", State: "open",
	}
	if err := store.ReconcileProviderOutcome(job.ID, outcome); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("ReconcileProviderOutcome() error = %v, want ErrInvalidTransition", err)
	}

	after, err := store.Get(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after, before) {
		t.Errorf("snapshot changed after rejected reconciliation:\nbefore: %+v\nafter:  %+v", before, after)
	}
	if after.Provider != nil {
		t.Errorf("provider outcome was recorded after rejected reconciliation: %+v", after.Provider)
	}
	afterHistory, err := store.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(afterHistory, beforeHistory) {
		t.Errorf("history changed after rejected reconciliation:\nbefore: %+v\nafter:  %+v", beforeHistory, afterHistory)
	}
	for _, event := range afterHistory.Events {
		if event.Type == "provider_reconciled" || event.Type == "provider_observed" {
			t.Errorf("rejected reconciliation added provider event: %+v", event)
		}
	}

	t.Run("failed job with uncertain provider attempt", func(t *testing.T) {
		failedStore, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "provider-reconcile-failed.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		defer failedStore.CloseStore()

		failedJob, _, err := failedStore.Admit("provider-reconcile-failed", Request{Repository: "widget", Task: "task"})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := failedStore.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		attempt := ProviderAttempt{
			Generation: claim.Attempt.Generation, Provider: "github", Repository: "acme/widget",
			Branch: "factory/job/" + failedJob.ID, Commit: "abc1234",
		}
		if err := failedStore.RecordProviderAttemptForAttempt(claim.Attempt, attempt); err != nil {
			t.Fatal(err)
		}
		if err := failedStore.MarkProviderAttemptUncertainForAttempt(claim.Attempt); err != nil {
			t.Fatal(err)
		}
		if err := failedStore.FinishAttempt(claim.Attempt, StatusFailed); err != nil {
			t.Fatal(err)
		}
		attempt.Uncertain = true

		failedBefore, err := failedStore.Get(failedJob.ID)
		if err != nil {
			t.Fatal(err)
		}
		if failedBefore.Status != StatusFailed {
			t.Fatalf("job status = %q, want failed", failedBefore.Status)
		}
		historyBefore, err := failedStore.History(failedJob.ID)
		if err != nil {
			t.Fatal(err)
		}
		attemptBefore, err := failedStore.ProviderAttempt(failedJob.ID)
		if err != nil || attemptBefore != attempt {
			t.Fatalf("persisted uncertain attempt = (%+v, %v), want %+v", attemptBefore, err, attempt)
		}
		if _, err := failedStore.ProviderObservation(failedJob.ID); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("preexisting provider observation error = %v, want ErrInvalidTransition", err)
		}

		matchingOutcome := ProviderOutcome{
			Provider: attempt.Provider, Repository: attempt.Repository, Number: 42,
			URL: "https://github.com/acme/widget/pull/42", Branch: attempt.Branch,
			Commit: attempt.Commit, State: "open",
		}
		if err := failedStore.ReconcileProviderOutcome(failedJob.ID, matchingOutcome); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("ReconcileProviderOutcome() error = %v, want ErrInvalidTransition", err)
		}

		failedAfter, err := failedStore.Get(failedJob.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(failedAfter, failedBefore) {
			t.Errorf("snapshot changed after rejected reconciliation:\nbefore: %+v\nafter:  %+v", failedBefore, failedAfter)
		}
		historyAfter, err := failedStore.History(failedJob.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(historyAfter, historyBefore) {
			t.Errorf("history changed after rejected reconciliation:\nbefore: %+v\nafter:  %+v", historyBefore, historyAfter)
		}
		attemptAfter, err := failedStore.ProviderAttempt(failedJob.ID)
		if err != nil || attemptAfter != attemptBefore {
			t.Errorf("provider attempt changed after rejected reconciliation: before=(%+v,nil), after=(%+v,%v)", attemptBefore, attemptAfter, err)
		}
		if _, err := failedStore.ProviderObservation(failedJob.ID); !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("provider observation appeared after rejected reconciliation: error = %v, want ErrInvalidTransition", err)
		}
	})
}

func TestSQLiteProviderEvidenceReadsDistinguishMissingJobs(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "provider-reads.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()

	job, _, err := store.Admit("provider-read-errors", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}

	reads := []struct {
		name          string
		read          func(string) error
		missingErr    error
		noEvidenceErr error
	}{
		{
			name: "provider attempt",
			read: func(id string) error {
				_, err := store.ProviderAttempt(id)
				return err
			},
			missingErr:    ErrNotFound,
			noEvidenceErr: ErrInvalidTransition,
		},
		{
			name: "provider observation",
			read: func(id string) error {
				_, err := store.ProviderObservation(id)
				return err
			},
			missingErr:    ErrNotFound,
			noEvidenceErr: ErrInvalidTransition,
		},
		{
			name: "provider recovery",
			read: func(id string) error {
				_, err := store.ReadProviderRecovery(id)
				return err
			},
			missingErr:    ErrNotFound,
			noEvidenceErr: ErrProviderRecoveryUnavailable,
		},
	}

	for _, read := range reads {
		t.Run(read.name, func(t *testing.T) {
			if err := read.read("missing-job-id"); !errors.Is(err, read.missingErr) {
				t.Errorf("read missing job error = %v, want %v", err, read.missingErr)
			}
			if err := read.read(job.ID); !errors.Is(err, read.noEvidenceErr) {
				t.Errorf("read admitted job without provider evidence error = %v, want %v", err, read.noEvidenceErr)
			}
		})
	}
}

func TestLocalManagerRecordsProviderOutcomeBeforeTerminalSuccess(t *testing.T) {
	store, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	job, _, err := store.Admit("provider", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordProviderOutcome(job.ID, ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 5, URL: "https://github.com/acme/widget/pull/5", Branch: "factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb", Commit: "abc123", State: "open"}); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("record while queued = %v", err)
	}
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	want := ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 5, URL: "https://github.com/acme/widget/pull/5", Branch: "factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb", Commit: "abc123", State: "open"}
	if err := store.RecordProviderOutcome(job.ID, want); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(job.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(job.ID)
	if err != nil || got.Provider == nil || !got.Provider.Equal(want) {
		t.Fatalf("persisted outcome = %+v, %v", got.Provider, err)
	}
}

func TestLocalManagerReadsProviderRecoveryEvidenceAtomically(t *testing.T) {
	store, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	job, _, err := store.Admit("provider-recovery-read", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	attempt := ProviderAttempt{Generation: claim.Attempt.Generation, Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + job.ID, Commit: "abc1234"}
	if err := store.RecordProviderAttemptForAttempt(claim.Attempt, attempt); err != nil {
		t.Fatal(err)
	}
	got, err := store.ReadProviderRecovery(job.ID)
	if err != nil || got.Snapshot.Status != StatusRunning || got.Attempt != attempt || got.Observation != nil {
		t.Fatalf("combined memory recovery read=(%+v,%v), want running snapshot, attempt, no observation", got, err)
	}
}

func TestSQLiteProviderRecoveryReadReturnsOneStoreView(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "jobs.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	job, _, err := store.Admit("provider-recovery-read", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	attempt := ProviderAttempt{Generation: claim.Attempt.Generation, Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + job.ID, Commit: "abc1234"}
	if err := store.RecordProviderAttemptForAttempt(claim.Attempt, attempt); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkProviderAttemptUncertainForAttempt(claim.Attempt); err != nil {
		t.Fatal(err)
	}
	attempt.Uncertain = true
	if err := store.FinishAttempt(claim.Attempt, StatusFailed); err != nil {
		t.Fatal(err)
	}
	outcome := ProviderOutcome{Provider: "github", Repository: attempt.Repository, Number: 42, URL: "https://github.com/acme/widget/pull/42", Branch: attempt.Branch, Commit: attempt.Commit, State: "open"}
	if err := store.ObserveProviderOutcome(job.ID, outcome); err != nil {
		t.Fatal(err)
	}
	got, err := store.ReadProviderRecovery(job.ID)
	if err != nil || got.Snapshot.Status != StatusFailed || got.Snapshot.Provider != nil || got.Attempt != attempt || got.Observation == nil || !got.Observation.Outcome.Equal(outcome) || got.Observation.ObservedAt.IsZero() {
		t.Fatalf("combined SQLite recovery read=(%+v,%v), want unresolved failed snapshot and matching attempt/observation", got, err)
	}
}

func TestSQLiteProviderObservationIsAtomicAndIdempotent(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "jobs.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	job, _, err := store.Admit("reconcile", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	attempt := ProviderAttempt{Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + job.ID, Commit: "abc1234"}
	if err := store.RecordProviderAttempt(job.ID, attempt); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkProviderAttemptUncertain(job.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(job.ID, StatusFailed); err != nil {
		t.Fatal(err)
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}

	store, err = OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	attempt.Uncertain = true
	if got, err := store.ProviderAttempt(job.ID); err != nil || got != attempt {
		t.Fatalf("persisted attempt = %+v, %v", got, err)
	}
	outcome := ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 71, URL: "https://github.com/acme/widget/pull/71", Branch: attempt.Branch, Commit: attempt.Commit, State: "open"}
	if err := store.ObserveProviderOutcome(job.ID, outcome); err != nil {
		t.Fatalf("record provider observation: %v", err)
	}
	if err := store.ObserveProviderOutcome(job.ID, outcome); err != nil {
		t.Fatalf("repeat provider observation: %v", err)
	}
	got, err := store.Get(job.ID)
	if err != nil || got.Status != StatusFailed || got.Provider != nil {
		t.Fatalf("provider observation resolved job = %+v, %v", got, err)
	}
	observation, err := store.ProviderObservation(job.ID)
	if err != nil || !observation.Outcome.Equal(outcome) || observation.ObservedAt.IsZero() {
		t.Fatalf("persisted provider observation = (%+v,%v)", observation, err)
	}
	history, err := store.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range history.Events {
		if event.Type == "provider_observed" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("provider observation audit events=%d history=%+v", count, history.Events)
	}
}

func TestSQLiteProviderObservationRetainsInterruptedRunningClassification(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "jobs.db")
	seed, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer seed.CloseStore()
	job, _, err := seed.Admit("interrupted-provider", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	attempt := ProviderAttempt{Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + job.ID, Commit: "abc1234"}
	if err := seed.RecordProviderAttempt(job.ID, attempt); err != nil {
		t.Fatal(err)
	}
	if err := seed.RecordVerificationEvidence(job.ID, VerificationEvidence{Limitations: []string{LimitationAgentNotVerdict}}); err != nil {
		t.Fatal(err)
	}
	if err := seed.db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	outcome := ProviderOutcome{Provider: "github", Repository: attempt.Repository, Number: 72, URL: "https://github.com/acme/widget/pull/72", Branch: attempt.Branch, Commit: attempt.Commit, State: "open"}
	if err := store.ObserveProviderOutcome(job.ID, outcome); err != nil {
		t.Fatalf("record provider observation: %v", err)
	}
	if err := store.ObserveProviderOutcome(job.ID, outcome); err != nil {
		t.Fatalf("repeat provider observation: %v", err)
	}
	got, err := store.Get(job.ID)
	if err != nil || got.Status != StatusRunning || got.Provider != nil || got.Verification == nil {
		t.Fatalf("provider observation changed interrupted job = %+v, %v", got, err)
	}
	report, err := store.Recover(t.Context())
	if err != nil || len(report.NeedsOperator) != 1 || len(report.Terminal) != 0 {
		t.Fatalf("recovery after observation = (%+v, %v)", report, err)
	}
	observation, err := store.ProviderObservation(job.ID)
	if err != nil || !observation.Outcome.Equal(outcome) || observation.ObservedAt.IsZero() {
		t.Fatalf("persisted provider observation = (%+v,%v)", observation, err)
	}
	history, err := store.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range history.Events {
		if event.Type == "provider_observed" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("provider observation audit events=%d history=%+v", count, history.Events)
	}
}

func TestSQLiteProviderObservationRejectsExistingProviderOutcome(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "jobs.db")
	seed, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer seed.CloseStore()
	job, _, err := seed.Admit("interrupted-provider-outcome", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	outcome := ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 72, URL: "https://github.com/acme/widget/pull/72", Branch: "factory/job/" + job.ID, Commit: "abc1234", State: "open"}
	if err := seed.RecordProviderOutcome(job.ID, outcome); err != nil {
		t.Fatal(err)
	}
	if err := seed.db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	if err := store.ObserveProviderOutcome(job.ID, outcome); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("persisted provider outcome is not an unresolved attempt: %v", err)
	}
	got, err := store.Get(job.ID)
	if err != nil || got.Status != StatusRunning || got.Provider == nil || !got.Provider.Equal(outcome) {
		t.Fatalf("provider observation changed the already-persisted provider outcome=(%+v,%v)", got, err)
	}
}

func TestSQLiteConcurrentInterruptedProviderObservationIsIdempotent(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "jobs.db")
	first, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	job, _, err := first.Admit("concurrent-interrupted-provider", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	attempt := ProviderAttempt{Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + job.ID, Commit: "abc1234"}
	if err := first.RecordProviderAttempt(job.ID, attempt); err != nil {
		t.Fatal(err)
	}
	if err := first.db.Close(); err != nil {
		t.Fatal(err)
	}
	first, err = OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer first.CloseStore()
	second, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer second.CloseStore()
	outcome := ProviderOutcome{Provider: "github", Repository: attempt.Repository, Number: 72, URL: "https://github.com/acme/widget/pull/72", Branch: attempt.Branch, Commit: attempt.Commit, State: "open"}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, store := range []*SQLiteStore{first, second} {
		go func(store *SQLiteStore) {
			<-start
			results <- store.ObserveProviderOutcome(job.ID, outcome)
		}(store)
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatalf("concurrent identical reconciliation: %v", err)
		}
	}
	got, err := first.Get(job.ID)
	if err != nil || got.Status != StatusRunning || got.Provider != nil {
		t.Fatalf("concurrent provider observations changed job=(%+v,%v)", got, err)
	}
	observation, err := first.ProviderObservation(job.ID)
	if err != nil || !observation.Outcome.Equal(outcome) {
		t.Fatalf("concurrent provider observation=(%+v,%v)", observation, err)
	}
	history, err := first.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	observed := 0
	for _, event := range history.Events {
		if event.Type == "provider_observed" {
			observed++
		}
	}
	if observed != 1 {
		t.Fatalf("concurrent observation audit events=%d history=%+v", observed, history)
	}
}

func TestSQLiteInterruptedProviderObservationIsAtomicAndConflictsWithDisposition(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "jobs.db")
	seed, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer seed.CloseStore()
	job, _, err := seed.Admit("interrupted-atomic", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	attempt := ProviderAttempt{Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + job.ID, Commit: "abc1234"}
	if err := seed.RecordProviderAttempt(job.ID, attempt); err != nil {
		t.Fatal(err)
	}
	if err := seed.db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	before, err := store.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`CREATE TRIGGER reject_provider_reconcile BEFORE INSERT ON factory_job_events WHEN NEW.type='provider_observed' BEGIN SELECT RAISE(ABORT,'injected audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	outcome := ProviderOutcome{Provider: "github", Repository: attempt.Repository, Number: 72, URL: "https://github.com/acme/widget/pull/72", Branch: attempt.Branch, Commit: attempt.Commit, State: "open"}
	if err := store.ObserveProviderOutcome(job.ID, outcome); err == nil {
		t.Fatal("provider observation committed after audit-write failure")
	}
	got, err := store.Get(job.ID)
	if err != nil || got.Status != StatusRunning || got.Provider != nil {
		t.Fatalf("failed provider reconciliation changed job = (%+v, %v)", got, err)
	}
	after, err := store.History(job.ID)
	if err != nil || len(after.Events) != len(before.Events) {
		t.Fatalf("failed provider reconciliation changed history: before=%+v after=%+v err=%v", before, after, err)
	}
	report, err := store.Recover(t.Context())
	if err != nil || len(report.NeedsOperator) != 1 {
		t.Fatalf("failed provider reconciliation cleared recovery classification: (%+v, %v)", report, err)
	}
	if _, err := store.db.Exec(`DROP TRIGGER reject_provider_reconcile`); err != nil {
		t.Fatal(err)
	}
	if err := store.ObserveProviderOutcome(job.ID, outcome); err != nil {
		t.Fatalf("record observation after removing audit fault: %v", err)
	}
	conflicting := outcome
	conflicting.Number++
	conflicting.URL = "https://github.com/acme/widget/pull/73"
	if err := store.ObserveProviderOutcome(job.ID, conflicting); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("conflicting provider observation=%v; want invalid transition", err)
	}
	got, err = store.Get(job.ID)
	if err != nil || got.Status != StatusRunning || got.Provider != nil {
		t.Fatalf("provider observation resolved job: (%+v, %v)", got, err)
	}
	observation, err := store.ProviderObservation(job.ID)
	if err != nil || !observation.Outcome.Equal(outcome) {
		t.Fatalf("observation did not survive successful retry=(%+v,%v)", observation, err)
	}
}

func TestSQLiteProviderObservationRequiresAttemptAndRetainsFailedState(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "jobs.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	job, _, err := store.Admit("confirmed-attempt", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = store.ClaimNext()
	attempt := ProviderAttempt{Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + job.ID, Commit: "abc1234"}
	if err := store.RecordProviderAttempt(job.ID, attempt); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(job.ID, StatusFailed); err != nil {
		t.Fatal(err)
	}
	outcome := ProviderOutcome{Provider: "github", Repository: attempt.Repository, Number: 71, URL: "https://github.com/acme/widget/pull/71", Branch: attempt.Branch, Commit: attempt.Commit, State: "open"}
	if err := store.ObserveProviderOutcome(job.ID, outcome); err != nil {
		t.Fatalf("record matching provider observation: %v", err)
	}
	if err := store.ObserveProviderOutcome(job.ID, outcome); err != nil {
		t.Fatalf("repeat provider observation: %v", err)
	}
	got, err := store.Get(job.ID)
	if err != nil || got.Status != StatusFailed || got.Provider != nil {
		t.Fatalf("provider observation resolved failed job = %+v, %v", got, err)
	}
	observation, err := store.ProviderObservation(job.ID)
	if err != nil || !observation.Outcome.Equal(outcome) {
		t.Fatalf("observation was not retained = (%+v,%v)", observation, err)
	}
	history, err := store.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	observedEvents := 0
	for _, event := range history.Events {
		if event.Type == "provider_observed" {
			observedEvents++
		}
	}
	if observedEvents != 1 {
		t.Fatalf("provider observation audit events=%d history=%+v", observedEvents, history.Events)
	}

	withoutAttempt, _, err := store.Admit("missing-attempt", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(withoutAttempt.ID, StatusFailed); err != nil {
		t.Fatal(err)
	}
	missingOutcome := outcome
	missingOutcome.Branch = "factory/job/" + withoutAttempt.ID
	if err := store.ObserveProviderOutcome(withoutAttempt.ID, missingOutcome); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("missing-attempt reconciliation error=%v, want ErrInvalidTransition", err)
	}
	unchanged, err := store.Get(withoutAttempt.ID)
	if err != nil || unchanged.Status != StatusFailed || unchanged.Provider != nil {
		t.Fatalf("missing-attempt reconciliation changed job: %+v %v", unchanged, err)
	}
}

func TestSQLiteProviderObservationFailsClosedOnIdentityMismatch(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "jobs.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	job, _, err := store.Admit("reconcile-mismatch", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = store.ClaimNext()
	attempt := ProviderAttempt{Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + job.ID, Commit: "abc1234"}
	if err := store.RecordProviderAttempt(job.ID, attempt); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkProviderAttemptUncertain(job.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(job.ID, StatusFailed); err != nil {
		t.Fatal(err)
	}
	outcome := ProviderOutcome{Provider: "github", Repository: attempt.Repository, Number: 71, URL: "https://github.com/acme/widget/pull/71", Branch: attempt.Branch, Commit: "different", State: "open"}
	if err := store.ObserveProviderOutcome(job.ID, outcome); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("mismatched commit error=%v, want invalid input", err)
	}
	got, err := store.Get(job.ID)
	if err != nil || got.Status != StatusFailed || got.Provider != nil {
		t.Fatalf("mismatch changed job state: %+v %v", got, err)
	}
}

func TestSQLiteProviderObservationIsSeparateAtomicAndIdempotent(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "jobs.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	job, _, err := store.Admit("observation-storage", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	attempt := ProviderAttempt{Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + job.ID, Commit: "abc1234"}
	if err := store.RecordProviderAttempt(job.ID, attempt); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(job.ID, StatusFailed); err != nil {
		t.Fatal(err)
	}
	outcome := ProviderOutcome{Provider: "github", Repository: attempt.Repository, Number: 71, URL: "https://github.com/acme/widget/pull/71", Branch: attempt.Branch, Commit: attempt.Commit, State: "open"}
	if _, err := store.ProviderObservation(job.ID); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("observation before lookup=(%+v,%v), want absent", ProviderObservation{}, err)
	}
	if err := store.ObserveProviderOutcome(job.ID, outcome); err != nil {
		t.Fatalf("record provider observation: %v", err)
	}
	if err := store.ObserveProviderOutcome(job.ID, outcome); err != nil {
		t.Fatalf("repeat identical observation: %v", err)
	}
	observed, err := store.ProviderObservation(job.ID)
	if err != nil || !observed.Outcome.Equal(outcome) || observed.ObservedAt.IsZero() {
		t.Fatalf("persisted provider observation=(%+v,%v)", observed, err)
	}
	got, err := store.Get(job.ID)
	if err != nil || got.Status != StatusFailed || got.Provider != nil {
		t.Fatalf("provider observation changed job outcome=(%+v,%v)", got, err)
	}
	history, err := store.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	observations := 0
	for _, event := range history.Events {
		if event.Type == "provider_observed" {
			observations++
		}
		if event.Type == string(StatusSucceeded) || event.Type == "provider_reconciled" {
			t.Fatalf("provider observation created success history: %+v", history.Events)
		}
	}
	if observations != 1 {
		t.Fatalf("provider observation audit events=%d history=%+v", observations, history.Events)
	}

	conflict := outcome
	conflict.Number++
	conflict.URL = "https://github.com/acme/widget/pull/72"
	if err := store.ObserveProviderOutcome(job.ID, conflict); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("conflicting observation error=%v, want ErrInvalidTransition", err)
	}
	if _, err := store.db.Exec(`CREATE TRIGGER reject_provider_observation BEFORE INSERT ON factory_job_events WHEN NEW.type='provider_observed' BEGIN SELECT RAISE(ABORT,'injected audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	other, _, err := store.Admit("observation-atomicity", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	otherAttempt := ProviderAttempt{Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + other.ID, Commit: "abc1234"}
	if err := store.RecordProviderAttempt(other.ID, otherAttempt); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(other.ID, StatusFailed); err != nil {
		t.Fatal(err)
	}
	otherOutcome := outcome
	otherOutcome.Branch = otherAttempt.Branch
	if err := store.ObserveProviderOutcome(other.ID, otherOutcome); err == nil {
		t.Fatal("observation committed when audit insertion failed")
	}
	if _, err := store.ProviderObservation(other.ID); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("observation survived audit failure=(%+v,%v)", ProviderObservation{}, err)
	}
}

func TestLocalManagerRejectsUnsafeProviderOutcome(t *testing.T) {
	store, _ := NewManager(testConfig())
	job, _, _ := store.Admit("provider", Request{Repository: "widget", Task: "task"})
	_, _ = store.ClaimNext()
	for _, outcome := range []ProviderOutcome{{Provider: "github", Repository: "acme/widget", Number: 5, URL: "http://github.com/acme/widget/pull/5", Branch: "factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb", Commit: "sha", State: "open"}, {Provider: "github", Repository: "acme/widget", Number: 5, URL: "https://evil.test/acme/widget/pull/5", Branch: "factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb", Commit: "sha", State: "open"}} {
		if err := store.RecordProviderOutcome(job.ID, outcome); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("unsafe outcome error = %v", err)
		}
	}
}
