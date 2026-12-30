package restjobs

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/secretscan"
)

type localAttemptStore interface {
	ThreadStore
	ClaimNextAttempt() (AttemptClaim, error)
	RecordProviderAttemptForAttempt(AttemptHandle, ProviderAttempt) error
	MarkProviderAttemptUncertainForAttempt(AttemptHandle) error
	RecordProviderOutcomeForAttempt(AttemptHandle, ProviderOutcome) error
	RecordVerificationEvidenceForAttempt(AttemptHandle, VerificationEvidence) error
	FinishAttempt(AttemptHandle, Status) error
}

// answerCases name how the earlier runs of a ticket ended, oldest first, and whether an answer may then finish it.
var answerCases = []struct {
	name    string
	earlier []string
	refused bool
}{
	{"no earlier run", nil, false},
	{"delivered", []string{"delivered"}, false},
	{"failed before any provider attempt", []string{"failed"}, false},
	{"uncertain", []string{"uncertain"}, true},
	{"uncertain before a delivered run", []string{"uncertain", "delivered"}, true},
	{"uncertain before a failed run", []string{"uncertain", "failed"}, true},
	{"push refused", []string{"refused"}, false},
	{"push refused before a delivered run", []string{"refused", "delivered"}, false},
	{"uncertain before a refused push", []string{"uncertain", "refused"}, true},
	{"held back for a secret", []string{"held"}, false},
}

// failureOf is the reason that a run saves when it proves that nothing was sent.
var failureOf = map[string]Failure{"refused": FailurePushRefused, "held": FailureSecret}

var (
	testAnswer = VerificationEvidence{Reply: "It works this way.", Checks: []VerificationCheck{{Name: "check-01", Outcome: VerificationPassed}}}
	noChanges  = VerificationEvidence{Failure: FailureNoChanges, Reply: testAnswer.Reply}
)

func testDelivery(job string) ProviderOutcome {
	return ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 7, URL: "https://github.com/acme/widget/pull/7", Branch: "factory/job/" + job, Commit: strings.Repeat("a", 40), State: "open"}
}

func must(t *testing.T, errs ...error) {
	t.Helper()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

// admitRun adds a run to the ticket, or makes the ticket when thread is empty.
func admitRun(t *testing.T, store ThreadStore, thread, key string) (string, string) {
	t.Helper()
	request := Request{Repository: "widget", Task: "how does it work?"}
	if thread == "" {
		created, _, err := store.AdmitThreadAs(key, "alice", request)
		must(t, err)
		return created.Thread.ID, created.Jobs[0].ID
	}
	_, job, _, err := store.AdmitThreadJobAs(thread, key, "alice", request)
	must(t, err)
	return thread, job.ID
}

func wantAnswer(t *testing.T, store Store, job string, err error, refused bool, fail func() error) {
	t.Helper()
	want := StatusSucceeded
	if refused {
		if !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("answer after an uncertain push: %v", err)
		}
		must(t, fail())
		want = StatusFailed
	} else {
		must(t, err)
	}
	if got, err := store.Get(job); err != nil || got.Status != want || got.Verification.Reply != testAnswer.Reply {
		t.Fatalf("answered run: %+v %v", got, err)
	}
}

func runLocalAnswers(t *testing.T, open func(*testing.T) localAttemptStore) {
	// A run on a Worker cannot end like this: the store refuses its report.
	cases := append(answerCases[:len(answerCases):len(answerCases)], []struct {
		name    string
		earlier []string
		refused bool
	}{
		{"stopped without a reason", []string{"crashed"}, true},
		{"uncertain GitLab send", []string{"gitlab"}, true},
		{"uncertain, whatever reason it saved", []string{"uncertain refusal"}, true},
	}...)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := open(t)
			// The push of another ticket never counts.
			thread := ""
			for i, end := range append([]string{"other"}, tc.earlier...) {
				var job string
				thread, job = admitRun(t, store, thread, string(rune('a'+i)))
				claim, err := store.ClaimNextAttempt()
				must(t, err)
				a, status := claim.Attempt, StatusFailed
				if end != "failed" {
					out := testDelivery(job)
					if end == "gitlab" {
						out.Provider = "gitlab"
					}
					must(t, store.RecordProviderAttemptForAttempt(a, ProviderAttempt{Generation: a.Generation, Provider: out.Provider, Repository: out.Repository, Branch: out.Branch, Commit: out.Commit}))
					if end == "delivered" {
						status = StatusSucceeded
						must(t, store.RecordProviderOutcomeForAttempt(a, out))
					} else if end == "uncertain refusal" {
						must(t, store.MarkProviderAttemptUncertainForAttempt(a), store.RecordVerificationEvidenceForAttempt(a, VerificationEvidence{Failure: FailurePushRefused}))
					} else if failure := failureOf[end]; failure != "" {
						must(t, store.RecordVerificationEvidenceForAttempt(a, VerificationEvidence{Failure: failure}))
					} else if end != "crashed" {
						must(t, store.MarkProviderAttemptUncertainForAttempt(a))
					}
				}
				must(t, store.FinishAttempt(a, status))
				if end == "other" {
					thread = ""
				}
			}
			_, job := admitRun(t, store, thread, "answer")
			claim, err := store.ClaimNextAttempt()
			must(t, err)
			must(t, store.RecordVerificationEvidenceForAttempt(claim.Attempt, testAnswer))
			wantAnswer(t, store, job, store.FinishAttempt(claim.Attempt, StatusSucceeded), tc.refused, func() error {
				return errors.Join(store.RecordVerificationEvidenceForAttempt(claim.Attempt, noChanges), store.FinishAttempt(claim.Attempt, StatusFailed))
			})
		})
	}
}

func TestAnswerOnlyAfterEarlierRuns(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		runLocalAnswers(t, func(t *testing.T) localAttemptStore {
			store, err := NewManager(testConfig())
			must(t, err)
			t.Cleanup(store.Close)
			return store
		})
	})
	t.Run("sqlite", func(t *testing.T) {
		runLocalAnswers(t, func(t *testing.T) localAttemptStore {
			store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "answer.db"), testConfig())
			must(t, err)
			t.Cleanup(func() { _ = store.CloseStore() })
			return store
		})
	})
}

func TestPostgresAnswerOnlyAfterEarlierRuns(t *testing.T) {
	runLocalAnswers(t, func(t *testing.T) localAttemptStore { return postgresTicketStore(t) })
}

func TestPostgresRemoteAnswerOnlyAfterEarlierRuns(t *testing.T) {
	policy := RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}
	cases := append(answerCases[:len(answerCases):len(answerCases)], []struct {
		name    string
		earlier []string
		refused bool
	}{
		{"uncertain, then found missing", []string{"missing"}, false},
		{"commit arrived but description refused", []string{"edit refused"}, true},
		{"refused, sent again without an answer", []string{"resent"}, true},
		{"refused, sent again and delivered", []string{"resent and delivered"}, false},
	}...)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, ctx := postgresTicketStore(t), t.Context()
			claim := func(key string) AttemptHandle {
				claim, err := store.ClaimRemoteAttempt(ctx, key, "worker", "boot", []string{"widget"}, false)
				must(t, err)
				_, err = store.BindRemotePublicationPolicy(claim.Attempt, policy)
				must(t, err)
				return claim.Attempt
			}
			thread := ""
			for i, end := range tc.earlier {
				var job string
				key := string(rune('a' + i))
				thread, job = admitRun(t, store, thread, key)
				a := claim(key)
				if end == "failed" {
					must(t, store.FinishRemoteAttempt(a, StatusFailed, VerificationEvidence{}))
					continue
				}
				out := testDelivery(job)
				if end == "held" {
					held := HeldPublication{Commit: out.Commit, Digest: strings.Repeat("b", 64), Result: secretscan.Incomplete()}
					must(t, store.FinishRemotePublicationAttempt(a, StatusFailed, VerificationEvidence{Failure: FailureSecret}, RemotePublicationResult{Held: &held}))
					continue
				}
				must(t, store.RecordDeliveryIntent(a, out.Commit, []byte(`{"title":"exact"}`)))
				status, evidence, result := StatusFailed, VerificationEvidence{Failure: FailurePushRefused}, RemotePublicationResult{}
				switch end {
				case "delivered":
					status, evidence, result = StatusSucceeded, VerificationEvidence{}, RemotePublicationResult{Outcome: &out}
				case "edit refused":
					evidence.Failure = FailureDescriptionPermission
				case "uncertain", "missing":
					evidence, result = VerificationEvidence{Failure: FailurePublish}, RemotePublicationResult{Uncertain: true}
				}
				must(t, store.FinishRemotePublicationAttempt(a, status, evidence, result))
				if end == "missing" {
					for range 3 {
						must(t, store.QueueDelivery(ctx, job, true))
						task, err := store.TakeDelivery(ctx, "worker", "boot")
						must(t, err)
						must(t, store.ResolveDelivery(ctx, job, "worker", "boot", task.OwnerToken, task.Version, nil, true))
					}
					continue
				}
				if !strings.HasPrefix(end, "resent") {
					continue
				}
				must(t, store.QueueDelivery(ctx, job, false))
				task, err := store.TakeDelivery(ctx, "worker", "boot")
				must(t, err)
				if end == "resent and delivered" {
					must(t, store.ResolveDelivery(ctx, job, "worker", "boot", task.OwnerToken, task.Version, &out, false))
				} else {
					_, err := store.db.Exec("UPDATE factory_deliveries SET changed_at=now()-interval '3 minutes'")
					must(t, err)
				}
			}
			_, job := admitRun(t, store, thread, "answer")
			a := claim("answer")
			wantAnswer(t, store, job, store.FinishRemoteAttempt(a, StatusSucceeded, testAnswer), tc.refused, func() error {
				return store.FinishRemoteAttempt(a, StatusFailed, noChanges)
			})
		})
	}
}

// The memory store drops old runs to make room, but not what they left open.
func TestAnswerOnlyAfterRemovedUncertainRun(t *testing.T) {
	store, err := NewManager(testConfig())
	must(t, err)
	t.Cleanup(store.Close)
	thread, _ := admitRun(t, store, "", "first")
	first, err := store.ClaimNextAttempt()
	must(t, err, store.FinishAttempt(first.Attempt, StatusFailed))
	_, second := admitRun(t, store, thread, "second")
	lost, err := store.ClaimNextAttempt()
	must(t, err)
	out := testDelivery(second)
	must(t, store.RecordProviderAttemptForAttempt(lost.Attempt, ProviderAttempt{Generation: lost.Attempt.Generation, Provider: out.Provider, Repository: out.Repository, Branch: out.Branch, Commit: out.Commit}), store.FinishAttempt(lost.Attempt, StatusFailed))
	store.mu.Lock()
	store.removeJobLocked(store.jobs[second])
	store.mu.Unlock()
	admitRun(t, store, thread, "answer")
	claim, err := store.ClaimNextAttempt()
	must(t, err, store.RecordVerificationEvidenceForAttempt(claim.Attempt, testAnswer))
	if err := store.FinishAttempt(claim.Attempt, StatusSucceeded); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("answer after a removed uncertain run: %v", err)
	}
}
