package restjobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func testManager(t *testing.T, config Config) *LocalManager {
	t.Helper()
	manager, err := NewManager(config)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	return manager
}

func testConfig() Config {
	return Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 8, MaxEventsPerJob: 8}
}

func TestNewManagerRejectsInvalidBounds(t *testing.T) {
	cases := []struct {
		name   string
		config Config
	}{
		{"zero queue", Config{MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 1}},
		{"negative queue", Config{QueueCapacity: -1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 1}},
		{"queue exceeds records", Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 1}},
		{"zero concurrency", Config{QueueCapacity: 1, MaxRecords: 1, MaxEventsPerJob: 1}},
		{"concurrency exceeds records", Config{QueueCapacity: 1, MaxConcurrentJobs: 2, MaxRecords: 1, MaxEventsPerJob: 1}},
		{"negative records", Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: -1, MaxEventsPerJob: 1}},
		{"negative history", Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: -1}},
		{"unbounded queue", Config{QueueCapacity: maxQueueLimit + 1, MaxConcurrentJobs: 1, MaxRecords: maxQueueLimit + 1, MaxEventsPerJob: 1}},
		{"unbounded records", Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: maxRecordsLimit + 1, MaxEventsPerJob: 1}},
		{"unbounded registry", Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 1, RegistryBytes: defaultRegistryBytes + 1}},
		{"negative registry", Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 1, RegistryBytes: -1}},
		{"unbounded history", Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: maxEventsLimit + 1}},
		{"zero task limit", Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 1, MaxTaskBytes: -1}},
		{"task limit exceeds maximum", Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 1, MaxTaskBytes: maxTaskBytes + 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewManager(tc.config); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("NewManager() error = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestWorkerClaimBindsIdentityAndRejectsMismatchedAttempt(t *testing.T) {
	manager := testManager(t, testConfig())
	job, _, err := manager.Admit("remote-worker-claim", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}

	claim, err := manager.ClaimNextAttemptForWorker("worker-a", "boot-a")
	if err != nil {
		t.Fatalf("ClaimNextAttemptForWorker() error = %v", err)
	}
	if claim.Job.ID != job.ID || claim.Attempt.WorkerID != "worker-a" || claim.Attempt.BootID != "boot-a" || claim.Job.Worker == nil || *claim.Job.Worker != (WorkerSummary{WorkerID: "worker-a", BootID: "boot-a"}) {
		t.Fatalf("worker claim = %+v, want identity bound to claimed job", claim)
	}

	wrongIdentity := claim.Attempt
	wrongIdentity.WorkerID = "worker-b"
	if err := manager.HeartbeatAttempt(wrongIdentity); !errors.Is(err, ErrStaleAttempt) {
		t.Fatalf("HeartbeatAttempt() with mismatched worker = %v, want ErrStaleAttempt", err)
	}
	if err := manager.HeartbeatAttempt(claim.Attempt); err != nil {
		t.Fatalf("HeartbeatAttempt() with claimed identity = %v", err)
	}
}

func TestTaskByteLimitIsConfigurableAndDefaultsToMaximum(t *testing.T) {
	config := Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 2, MaxTaskBytes: 12, RegistryBytes: defaultRegistryBytes}
	manager := testManager(t, config)
	if _, _, err := manager.Admit("at-limit", Request{Repository: "widget", Task: stringsOf('t', 12)}); err != nil {
		t.Fatalf("Admit() at configured byte limit: %v", err)
	}
	if _, _, err := manager.Admit("over-limit", Request{Repository: "widget", Task: stringsOf('t', 13)}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Admit() over configured byte limit = %v, want ErrInvalidInput", err)
	}
	if _, _, err := manager.Admit("multibyte-over-limit", Request{Repository: "widget", Task: "ééééééé"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Admit() over configured byte limit with multibyte text = %v, want ErrInvalidInput", err)
	}

	defaulted := testManager(t, Config{QueueCapacity: 8, MaxConcurrentJobs: 2})
	if defaulted.config.MaxRecords != 1000 || defaulted.config.MaxEventsPerJob != 200 {
		t.Fatalf("default record/event limits mismatch REST defaults: %+v", defaulted.config)
	}
	if _, _, err := defaulted.Admit("default-limit", Request{Repository: "widget", Task: stringsOf('t', maxTaskBytes)}); err != nil {
		t.Fatalf("Admit() at default byte limit: %v", err)
	}
}

func TestAdmissionNormalizesAndReplaysPayload(t *testing.T) {
	manager := testManager(t, testConfig())
	issue := 17
	first, replay, err := manager.Admit(" key-1 ", Request{Repository: " widget ", Task: "  Fix the queue.  ", Issue: &issue})
	if err != nil || replay {
		t.Fatalf("first Admit() = (%+v, %t, %v), want new admission", first, replay, err)
	}
	issue = 99 // The record must not retain caller-owned pointers.
	second, replay, err := manager.Admit("key-1", Request{Repository: "widget", Task: "Fix the queue.", Issue: intPointer(17)})
	if err != nil || !replay || first.ID != second.ID {
		t.Fatalf("replay Admit() = (%+v, %t, %v), want same retained job", second, replay, err)
	}
	if second.Request.Issue == nil || *second.Request.Issue != 17 {
		t.Fatalf("stored issue = %v, want copied issue 17", second.Request.Issue)
	}
	provenanceRequest := provenanceRequest("task")
	stored, _, err := manager.Admit("provenance-copy", provenanceRequest)
	if err != nil {
		t.Fatal(err)
	}
	provenanceRequest.IssueProvenance.Title = "caller mutation"
	stored.Request.IssueProvenance.Title = "snapshot mutation"
	got, err := manager.Get(stored.ID)
	if err != nil || got.Request.IssueProvenance.Title != "bounded title" {
		t.Fatalf("provenance was not isolated from caller/snapshot mutation: (%+v,%v)", got.Request.IssueProvenance, err)
	}
}

func TestIssueProvenanceDeduplicatesCompleteRequestAndEvictsWithRecord(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 3, MaxConcurrentJobs: 1, MaxRecords: 3, MaxEventsPerJob: 4})
	request := provenanceRequest("original task")
	first, replay, err := manager.Admit("first-key", request)
	if err != nil || replay {
		t.Fatalf("initial provenance admission = (%+v,%t,%v)", first, replay, err)
	}
	second, replay, err := manager.Admit("second-key", request)
	if err != nil || !replay || second.ID != first.ID {
		t.Fatalf("same provenance under another key = (%+v,%t,%v), want original job", second, replay, err)
	}
	if _, replay, err := manager.Admit("first-key", request); err != nil || !replay {
		t.Fatalf("same-key replay = %t,%v", replay, err)
	}
	if _, replay, err := manager.Admit("second-key", request); err != nil || !replay {
		t.Fatalf("replay of attached idempotency key = %t,%v", replay, err)
	}
	for name, changed := range map[string]Request{
		"task":        func() Request { r := request; r.Task = "changed task"; return r }(),
		"destination": func() Request { r := request; r.Repository = "other"; return r }(),
		"title": func() Request {
			r := request
			p := *r.IssueProvenance
			p.Title = "changed"
			r.IssueProvenance = &p
			return r
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := manager.Admit("new-"+name, changed); !errors.Is(err, ErrProvenanceConflict) {
				t.Fatalf("changed complete request error = %v, want provenance conflict", err)
			}
		})
	}
	changedVersion := request
	provenance := *request.IssueProvenance
	provenance.Version = strings.Repeat("b", 64)
	changedVersion.IssueProvenance = &provenance
	newVersion, replay, err := manager.Admit("changed-version-key", changedVersion)
	if err != nil || replay || newVersion.ID == first.ID {
		t.Fatalf("changed version should be a distinct admission: (%+v,%t,%v)", newVersion, replay, err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(first.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	third, _, err := manager.Admit("after-eviction", Request{Repository: "widget", Task: "ordinary"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(newVersion.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.Admit("replacement-provenance", request); err != nil {
		t.Fatalf("evicted provenance mapping still reserved identity: %v (third=%s)", err, third.ID)
	}
}

func provenanceRequest(task string) Request {
	issue := 42
	return Request{Repository: "widget", Task: task, Issue: &issue, IssueProvenance: &IssueProvenance{
		Tracker: "github", SourceRepository: "acme/widget", IssueNumber: issue,
		Version: strings.Repeat("a", 64), URL: "https://github.com/acme/widget/issues/42", Title: "bounded title",
	}}
}

func TestConcurrentIssueProvenanceAdmissionSharesJob(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 16, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 4})
	const callers = 16
	start := make(chan struct{})
	type result struct {
		job    Snapshot
		replay bool
		err    error
	}
	results := make(chan result, callers)
	var wg sync.WaitGroup
	for index := 0; index < callers; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			job, replay, err := manager.Admit(fmt.Sprintf("concurrent-issue-key-%d", index), provenanceRequest("same complete task"))
			results <- result{job: job, replay: replay, err: err}
		}(index)
	}
	close(start)
	wg.Wait()
	close(results)
	var firstID string
	newAdmissions := 0
	for result := range results {
		if result.err != nil {
			t.Errorf("concurrent provenance admission: %v", result.err)
			continue
		}
		if firstID == "" {
			firstID = result.job.ID
		}
		if result.job.ID != firstID {
			t.Errorf("provenance admissions returned IDs %q and %q", firstID, result.job.ID)
		}
		if !result.replay {
			newAdmissions++
		}
	}
	if firstID == "" || newAdmissions != 1 {
		t.Fatalf("first ID=%q new admissions=%d, want exactly one", firstID, newAdmissions)
	}
	if len(manager.idempotency) != callers {
		t.Fatalf("attached idempotency keys=%d, want %d", len(manager.idempotency), callers)
	}
	attachedBytes := uint64(0)
	for index := 0; index < callers; index++ {
		attachedBytes += uint64(recordOverheadBytes + len(fmt.Sprintf("concurrent-issue-key-%d", index)))
	}
	if manager.jobs[firstID].accountedBytes < attachedBytes {
		t.Fatalf("registry accounting=%d, does not include all attached keys (%d bytes)", manager.jobs[firstID].accountedBytes, attachedBytes)
	}
}

func TestAdmissionRejectsInvalidIssueProvenance(t *testing.T) {
	base := provenanceRequest("task")
	cases := map[string]func(*Request){
		"tracker":               func(r *Request) { r.IssueProvenance.Tracker = "gitlab" },
		"repository":            func(r *Request) { r.IssueProvenance.SourceRepository = "../repo" },
		"repository components": func(r *Request) { r.IssueProvenance.SourceRepository = "a/b/c" },
		"number":                func(r *Request) { r.IssueProvenance.IssueNumber = 0 },
		"version length":        func(r *Request) { r.IssueProvenance.Version = "abcd" },
		"version uppercase":     func(r *Request) { r.IssueProvenance.Version = strings.Repeat("A", 64) },
		"url":                   func(r *Request) { r.IssueProvenance.URL = "http://github.com/acme/widget/issues/42" },
		"mismatched url":        func(r *Request) { r.IssueProvenance.URL = "https://github.com/acme/widget/issues/43" },
		"title control":         func(r *Request) { r.IssueProvenance.Title = "bad\nline" },
		"title bidi":            func(r *Request) { r.IssueProvenance.Title = "bad\u200e title" },
		"title bound":           func(r *Request) { r.IssueProvenance.Title = stringsOf('x', maxIssueTitleBytes+1) },
		"number mismatch":       func(r *Request) { r.IssueProvenance.IssueNumber++ },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			request := base
			provenance := *base.IssueProvenance
			request.IssueProvenance = &provenance
			mutate(&request)
			if _, _, err := testManager(t, testConfig()).Admit("invalid-provenance", request); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("invalid provenance error = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestAdmissionRejectsChangedPayloadForKey(t *testing.T) {
	manager := testManager(t, testConfig())
	if _, _, err := manager.Admit("same-key", Request{Repository: "widget", Task: "first"}); err != nil {
		t.Fatal(err)
	}
	_, _, err := manager.Admit("same-key", Request{Repository: "widget", Task: "second"})
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("changed request error = %v, want ErrIdempotencyConflict", err)
	}
}

func TestQueueFullRejectsWithoutRecordAndKeyCanBeReused(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 3, MaxEventsPerJob: 4})
	first, _, err := manager.Admit("first", Request{Repository: "widget", Task: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.Admit("retry-key", Request{Repository: "widget", Task: "two"}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("full queue error = %v, want ErrQueueFull", err)
	}
	if _, err := manager.Get("retry-key"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rejected key has record: Get() error = %v", err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	accepted, replay, err := manager.Admit("retry-key", Request{Repository: "widget", Task: "two"})
	if err != nil || replay || accepted.ID == first.ID {
		t.Fatalf("retry Admit() = (%+v, %t, %v), want new record after capacity frees", accepted, replay, err)
	}
}

func TestFileRetiredWhenMemoryEvictsJob(t *testing.T) {
	m := testManager(t, Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 4})
	job, _, err := m.Admit("first", Request{Repository: "widget", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	key := "0123456789abcdef0123456789abcdef"
	if err := m.BeginFile(t.Context(), JobFile{Key: key, JobID: job.ID}); err != nil {
		t.Fatal(err)
	}
	if err := m.PublishFile(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if err := m.Finish(job.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Admit("second", Request{Repository: "widget", Task: "second"}); err != nil {
		t.Fatal(err)
	}
	if keys, err := m.ExpiredFiles(t.Context(), time.Now()); err != nil || len(keys) != 1 || keys[0] != key {
		t.Fatalf("not retired: %v %v", keys, err)
	}
}

func TestRegistryEvictsOldestTerminalAndPreservesActiveJobs(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 3, MaxConcurrentJobs: 1, MaxRecords: 3, MaxEventsPerJob: 4})
	oldest, _, err := manager.Admit("oldest", Request{Repository: "widget", Task: "oldest"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(oldest.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	newerTerminal, _, err := manager.Admit("newer-terminal", Request{Repository: "widget", Task: "newer terminal"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(newerTerminal.ID, StatusFailed); err != nil {
		t.Fatal(err)
	}
	active, _, err := manager.Admit("active", Request{Repository: "widget", Task: "active"})
	if err != nil {
		t.Fatal(err)
	}
	active, err = manager.ClaimNext()
	if err != nil {
		t.Fatal(err)
	}
	newest, _, err := manager.Admit("new", Request{Repository: "widget", Task: "new"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Get(oldest.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("oldest terminal record retained: Get() error = %v", err)
	}
	if got, err := manager.Get(newerTerminal.ID); err != nil || got.Status != StatusFailed {
		t.Fatalf("newer terminal record evicted: (%+v, %v)", got, err)
	}
	if got, err := manager.Get(active.ID); err != nil || got.Status != StatusRunning {
		t.Fatalf("active record evicted or changed: (%+v, %v)", got, err)
	}
	if got, err := manager.Get(newest.ID); err != nil || got.Status != StatusQueued {
		t.Fatalf("new record unavailable: (%+v, %v)", got, err)
	}
	replacement, replay, err := manager.Admit("oldest", Request{Repository: "widget", Task: "replacement"})
	if err != nil || replay || replacement.ID == oldest.ID {
		t.Fatalf("admission with evicted key = (%+v, %t, %v), want a new record", replacement, replay, err)
	}
}

func TestRegistryBudgetAcceptsExactAccountingBoundary(t *testing.T) {
	request := Request{Repository: "repo", Task: "boundary"}
	key := "boundary-key"
	budget := recordBytes(request, key, legacySharedPrincipalID) + eventBytes(Event{Type: "queued", Message: "Job admitted"})
	manager := testManager(t, Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 1, MaxTaskBytes: 128, RegistryBytes: int64(budget)})
	if _, _, err := manager.Admit(key, request); err != nil {
		t.Fatalf("admission at exact logical budget: %v", err)
	}
	if manager.registryBytes != budget {
		t.Fatalf("accounted bytes = %d, want exact budget %d", manager.registryBytes, budget)
	}
}

func TestRegistryBudgetRejectsWithoutStoringKeyAndAllowsRetry(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 2, MaxTaskBytes: 1000, RegistryBytes: 500})
	if _, _, err := manager.Admit("first", Request{Repository: "w", Task: "first"}); err != nil {
		t.Fatal(err)
	}
	before := manager.registryBytes
	if _, _, err := manager.Admit("retry-key", Request{Repository: "w", Task: stringsOf('t', 1100)}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("oversize admission error = %v, want ErrInvalidInput", err)
	}
	if _, _, err := manager.Admit("retry-key", Request{Repository: "w", Task: stringsOf('t', 400)}); !errors.Is(err, ErrRegistryFull) {
		t.Fatalf("budget rejection = %v, want ErrRegistryFull", err)
	}
	if _, err := manager.Get("retry-key"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("budget-rejected key was retained: %v", err)
	}
	if manager.registryBytes != before {
		t.Fatalf("budget rejection changed accounting: got %d, want %d", manager.registryBytes, before)
	}

	// Free space by evicting the oldest terminal record, then reuse the rejected key.
	firstID := manager.queue[0]
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(firstID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	accepted, replay, err := manager.Admit("retry-key", Request{Repository: "w", Task: "retry now"})
	if err != nil || replay || accepted.ID == firstID {
		t.Fatalf("retry after reclaiming budget = (%+v, %v, %v), want new job", accepted, replay, err)
	}
}

func TestRecordVerificationEvidenceForAttemptRejectsInvalidEvidenceWithoutMutation(t *testing.T) {
	manager := testManager(t, testConfig())
	job, _, err := manager.Admit("invalid-verification", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttemptForWorker("worker-a", "boot-a")
	if err != nil {
		t.Fatalf("ClaimNextAttemptForWorker() error = %v", err)
	}

	valid := VerificationEvidence{
		Checks:      []VerificationCheck{{Name: "check-01", Outcome: VerificationPassed}},
		Limitations: []string{LimitationAgentNotVerdict},
	}
	if err := manager.RecordVerificationEvidenceForAttempt(claim.Attempt, valid); err != nil {
		t.Fatalf("RecordVerificationEvidenceForAttempt(valid evidence) error = %v", err)
	}
	before, err := manager.Get(job.ID)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		evidence VerificationEvidence
	}{
		{
			name: "unsupported outcome",
			evidence: VerificationEvidence{
				Checks: []VerificationCheck{{Name: "check-01", Outcome: "skipped"}},
			},
		},
		{
			name: "nonsequential check name",
			evidence: VerificationEvidence{
				Checks: []VerificationCheck{{Name: "check-02", Outcome: VerificationPassed}},
			},
		},
		{
			name: "unapproved limitation",
			evidence: VerificationEvidence{
				Limitations: []string{"unapproved limitation"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := manager.RecordVerificationEvidenceForAttempt(claim.Attempt, tc.evidence); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("RecordVerificationEvidenceForAttempt() error = %v, want ErrInvalidInput", err)
			}
			after, err := manager.Get(job.ID)
			if err != nil || !reflect.DeepEqual(after, before) {
				t.Fatalf("rejected evidence changed the job: before=%+v after=%+v err=%v", before, after, err)
			}
		})
	}
}

func TestVerificationEvidenceRejectionDoesNotEvictTerminalJobs(t *testing.T) {
	terminalRequest := Request{Repository: "repo", Task: "terminal"}
	targetRequest := Request{Repository: "repo", Task: "target"}
	queuedRequest := Request{Repository: "repo", Task: "queued"}
	terminalKey, targetKey, queuedKey := "terminal-key", "target-key", "queued-key"
	setupBytes := recordBytes(terminalRequest, terminalKey, legacySharedPrincipalID) +
		eventBytes(Event{Type: "queued", Message: "Job admitted"}) +
		eventBytes(Event{Type: "running", Message: "Job started"}) +
		eventBytes(Event{Type: "succeeded", Message: "Job finished"}) +
		recordBytes(targetRequest, targetKey, legacySharedPrincipalID) +
		eventBytes(Event{Type: "queued", Message: "Job admitted"}) +
		eventBytes(Event{Type: "running", Message: "Job started"}) +
		recordBytes(queuedRequest, queuedKey, legacySharedPrincipalID) +
		eventBytes(Event{Type: "queued", Message: "Job admitted"})
	manager := testManager(t, Config{
		QueueCapacity: 3, MaxConcurrentJobs: 2, MaxRecords: 3, MaxEventsPerJob: 4,
		RegistryBytes: int64(setupBytes + 1),
	})
	terminal, _, err := manager.Admit(terminalKey, terminalRequest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(terminal.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	target, _, err := manager.Admit(targetKey, targetRequest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	queued, _, err := manager.Admit(queuedKey, queuedRequest)
	if err != nil {
		t.Fatal(err)
	}
	evidence := VerificationEvidence{
		Checks: make([]VerificationCheck, MaxVerificationChecks),
		Limitations: []string{
			LimitationAgentNotVerdict, LimitationAgentNotVerdict,
			LimitationAgentNotVerdict, LimitationAgentNotVerdict,
		},
	}
	for index := range evidence.Checks {
		evidence.Checks[index] = VerificationCheck{Name: fmt.Sprintf("check-%02d", index+1), Outcome: VerificationPassed}
	}
	terminalEntry := manager.jobs[terminal.ID]
	available := uint64(manager.config.RegistryBytes) - manager.registryBytes
	delta := verificationEvidenceBytes(&evidence)
	if delta <= available+terminalEntry.accountedBytes {
		t.Fatalf("test setup must be impossible even after terminal eviction: evidence delta=%d available=%d terminal bytes=%d", delta, available, terminalEntry.accountedBytes)
	}

	jobsBefore := make(map[string]struct {
		snapshot Snapshot
		history  History
	}, len(manager.jobs))
	for id, entry := range manager.jobs {
		jobsBefore[id] = struct {
			snapshot Snapshot
			history  History
		}{snapshot: cloneSnapshot(entry.snapshot), history: History{JobID: id, Events: append([]Event(nil), entry.events...), Truncated: entry.truncated}}
	}
	keysBefore := make(map[idempotencyIdentity]string, len(manager.idempotency))
	for key, id := range manager.idempotency {
		keysBefore[key] = id
	}
	bytesBefore := manager.registryBytes

	if err := manager.RecordVerificationEvidence(target.ID, evidence); !errors.Is(err, ErrRegistryFull) {
		t.Fatalf("non-fitting evidence error = %v, want ErrRegistryFull", err)
	}
	jobsAfter := make(map[string]struct {
		snapshot Snapshot
		history  History
	}, len(manager.jobs))
	for id, entry := range manager.jobs {
		jobsAfter[id] = struct {
			snapshot Snapshot
			history  History
		}{snapshot: cloneSnapshot(entry.snapshot), history: History{JobID: id, Events: append([]Event(nil), entry.events...), Truncated: entry.truncated}}
	}
	if !reflect.DeepEqual(jobsAfter, jobsBefore) {
		t.Fatalf("rejected evidence changed retained jobs: before=%+v after=%+v", jobsBefore, jobsAfter)
	}
	if !reflect.DeepEqual(manager.idempotency, keysBefore) {
		t.Fatalf("rejected evidence changed idempotency keys: before=%v after=%v", keysBefore, manager.idempotency)
	}
	if manager.registryBytes != bytesBefore {
		t.Fatalf("rejected evidence changed accounting: before=%d after=%d", bytesBefore, manager.registryBytes)
	}
	if _, err := manager.Get(terminal.ID); err != nil {
		t.Fatalf("terminal job was evicted: %v", err)
	}
	if got, err := manager.Get(target.ID); err != nil || got.Verification != nil {
		t.Fatalf("rejected evidence was stored: verification=%+v err=%v", got.Verification, err)
	}
	if got, err := manager.Get(queued.ID); err != nil || got.Status != StatusQueued {
		t.Fatalf("queued job changed: job=%+v err=%v", got, err)
	}
}

func TestVerificationEvidenceCountsAgainstRegistryByteBudget(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 4, MaxTaskBytes: 128, RegistryBytes: 1000})
	job, _, err := manager.Admit("evidence-key", Request{Repository: "repo", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	before := manager.registryBytes
	evidence := VerificationEvidence{
		Checks:      []VerificationCheck{{Name: "check-01", Outcome: VerificationPassed}},
		Limitations: []string{LimitationAgentNotVerdict},
	}
	if err := manager.RecordVerificationEvidence(job.ID, evidence); err != nil {
		t.Fatal(err)
	}
	if manager.registryBytes <= before {
		t.Fatalf("recording evidence did not count against registry budget: before=%d after=%d", before, manager.registryBytes)
	}
	got, err := manager.Get(job.ID)
	if err != nil || got.Verification == nil || got.Verification.Checks[0] != evidence.Checks[0] {
		t.Fatalf("stored evidence = %+v, %v", got.Verification, err)
	}
}

func TestRegistryBudgetAccountsForAdmissionLifecycleAndEviction(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 2, MaxTaskBytes: 128, RegistryBytes: 2000})
	first, _, err := manager.Admit("first-key", Request{Repository: "repo", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	firstExpected := recordBytes(first.Request, "first-key", legacySharedPrincipalID) + eventBytes(Event{Type: "queued", Message: "Job admitted"})
	if manager.registryBytes != firstExpected {
		t.Fatalf("new admission charge = %d, want %d", manager.registryBytes, firstExpected)
	}
	beforeReplay := manager.registryBytes
	if _, replay, err := manager.Admit("first-key", first.Request); err != nil || !replay || manager.registryBytes != beforeReplay {
		t.Fatalf("replay altered accounting: replay=%t bytes=%d err=%v", replay, manager.registryBytes, err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	firstExpected += eventBytes(Event{Type: "running", Message: "Job started"})
	if manager.registryBytes != firstExpected {
		t.Fatalf("running transition charge = %d, want %d", manager.registryBytes, firstExpected)
	}
	if err := manager.Finish(first.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	firstExpected += eventBytes(Event{Type: "succeeded", Message: "Job finished"}) - eventBytes(Event{Type: "queued", Message: "Job admitted"})
	if manager.registryBytes != firstExpected {
		t.Fatalf("finish transition charge = %d, want %d", manager.registryBytes, firstExpected)
	}
	if err := manager.AddEvent(first.ID, "extra", "history payload"); err != nil {
		t.Fatal(err)
	}
	firstExpected += eventBytes(Event{Type: "extra", Message: "history payload"}) - eventBytes(Event{Type: "running", Message: "Job started"})
	if manager.registryBytes != firstExpected {
		t.Fatalf("truncation charge = %d, want %d", manager.registryBytes, firstExpected)
	}
	_, _, err = manager.Admit("second-key", Request{Repository: "repo", Task: "second"})
	if err != nil {
		t.Fatal(err)
	}
	beforeEvict := manager.registryBytes
	third, _, err := manager.Admit("third-key", Request{Repository: "repo", Task: "third"})
	if err != nil {
		t.Fatal(err)
	}
	thirdCharge := recordBytes(third.Request, "third-key", legacySharedPrincipalID) + eventBytes(Event{Type: "queued", Message: "Job admitted"})
	if manager.registryBytes != beforeEvict+thirdCharge-(recordBytes(first.Request, "first-key", legacySharedPrincipalID)+eventBytes(Event{Type: "succeeded", Message: "Job finished"})+eventBytes(Event{Type: "extra", Message: "history payload"})) {
		t.Fatalf("eviction charge incorrect: got %d", manager.registryBytes)
	}
	if _, err := manager.Get(first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("terminal record not evicted: %v", err)
	}
	_, _, err = manager.Admit("first-key", Request{Repository: "repo", Task: "key reusable"})
	if !errors.Is(err, ErrQueueFull) {
		t.Fatalf("reusing evicted idempotency key before queue capacity: %v", err)
	}
	firstQueuedID := manager.queue[0]
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(firstQueuedID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	thirdID := manager.queue[0]
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(thirdID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.Admit("first-key", Request{Repository: "repo", Task: "key reusable"}); err != nil {
		t.Fatalf("evicted idempotency key was not reusable after capacity freed: %v", err)
	}
}

func TestCloseMarksTruncatedWhenCancellationEventCannotFit(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 4, MaxTaskBytes: 128, RegistryBytes: 373})
	job, _, err := manager.Admit("close-key", Request{Repository: "repo", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	manager.Close()
	closed, err := manager.Get(job.ID)
	if err != nil || closed.Status != StatusCanceled {
		t.Fatalf("job state after close = (%+v, %v), want canceled", closed, err)
	}
	history, err := manager.History(job.ID)
	if err != nil || !history.Truncated {
		t.Fatalf("close did not flag omitted cancellation event: (%+v, %v)", history, err)
	}
}

func TestAddEventRejectedWhenNoHistoryBytesCanBeReclaimed(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 2, MaxTaskBytes: 128, RegistryBytes: 650})
	job, _, err := manager.Admit("key", Request{Repository: "repo", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := manager.AddEvent(job.ID, "large", stringsOf('x', 100)); err != nil {
		t.Fatal(err)
	}
	before, _ := manager.History(job.ID)
	beforeBytes := manager.registryBytes
	if err := manager.AddEvent(job.ID, "larger", stringsOf('y', 300)); !errors.Is(err, ErrRegistryFull) {
		t.Fatalf("non-fitting event = %v, want ErrRegistryFull", err)
	}
	after, _ := manager.History(job.ID)
	if manager.registryBytes != beforeBytes || len(after.Events) != len(before.Events) || after.Events[0].Message != before.Events[0].Message || after.Truncated != before.Truncated {
		t.Fatalf("failed event altered existing history/accounting: before=%+v after=%+v bytes=%d/%d", before, after, beforeBytes, manager.registryBytes)
	}
}

func TestHistoryAppendEvictsOlderTerminalRecordBeforeItsOwnHistory(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 4, MaxTaskBytes: 128, RegistryBytes: 650})
	terminal, _, err := manager.Admit("terminal", Request{Repository: "repo", Task: "old"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(terminal.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	active, _, err := manager.Admit("active", Request{Repository: "repo", Task: "new"})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.AddEvent(active.ID, "detail", stringsOf('x', 250)); err != nil {
		t.Fatalf("history append should evict older terminal record: %v", err)
	}
	if _, err := manager.Get(terminal.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("older terminal record was not evicted: %v", err)
	}
	if manager.registryBytes > uint64(manager.config.RegistryBytes) {
		t.Fatalf("registry accounting exceeded budget: %d", manager.registryBytes)
	}
}

func TestEventPressureEvictsThreadInitialJobAndReleasesIdempotency(t *testing.T) {
	config := Config{QueueCapacity: 3, MaxConcurrentJobs: 1, MaxRecords: 3, MaxEventsPerJob: 4}
	manager := testManager(t, config)
	threadKey := "pressure-thread"
	principalID := "alice"
	request := Request{Repository: "repo", Task: "initial"}
	created, replay, err := manager.AdmitThreadAs(threadKey, principalID, request)
	if err != nil || replay {
		t.Fatalf("create Thread=(%+v,%t,%v)", created, replay, err)
	}
	initial, err := manager.ClaimNext()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(initial.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}

	trigger, _, err := manager.Admit("pressure-trigger", Request{Repository: "repo", Task: "queued trigger"})
	if err != nil {
		t.Fatal(err)
	}
	initialEntry := manager.jobs[initial.ID]
	if initialEntry == nil {
		t.Fatalf("finished initial Thread Job %s is missing before pressure", initial.ID)
	}
	freshAdmissionCharge := recordBytes(request, threadKey, principalID) + threadRecordOverheadBytes +
		eventBytes(Event{Type: "queued", Message: "Job admitted"})
	pressureEvent := Event{Type: "pressure", Message: stringsOf('x', int(freshAdmissionCharge))}
	beforeBytes := manager.registryBytes
	incomingCharge := eventBytes(pressureEvent)
	if freshAdmissionCharge >= initialEntry.accountedBytes {
		t.Fatalf("test setup must require terminal eviction while leaving room for a fresh Thread: fresh admission=%d initial Job=%d", freshAdmissionCharge, initialEntry.accountedBytes)
	}
	// This budget makes the event fit only after the initial terminal Job is
	// evicted, while retaining enough room to retry the original Thread request.
	manager.config.RegistryBytes = int64(beforeBytes + incomingCharge - initialEntry.accountedBytes + freshAdmissionCharge)
	if beforeBytes+incomingCharge <= uint64(manager.config.RegistryBytes) {
		t.Fatalf("test setup does not require byte-pressure eviction: current=%d incoming=%d budget=%d", beforeBytes, incomingCharge, manager.config.RegistryBytes)
	}

	if err := manager.AddEvent(trigger.ID, pressureEvent.Type, pressureEvent.Message); err != nil {
		t.Fatalf("AddEvent under byte pressure: %v", err)
	}
	if manager.registryBytes > uint64(manager.config.RegistryBytes) {
		t.Fatalf("registry accounting exceeded budget after pressure event: %d > %d", manager.registryBytes, manager.config.RegistryBytes)
	}
	if _, err := manager.Get(initial.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("initial Thread Job survived event-pressure eviction: %v", err)
	}
	if _, err := manager.GetThread(created.Thread.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Thread survived event-pressure eviction of its initial Job: %v", err)
	}
	freshThread, replay, err := manager.AdmitThreadAs(threadKey, principalID, request)
	if err != nil || replay || freshThread.Thread.ID == created.Thread.ID {
		t.Fatalf("retry after event-pressure eviction=(%+v, replay %t, err %v), want a fresh Thread", freshThread, replay, err)
	}
	if manager.registryBytes > uint64(manager.config.RegistryBytes) {
		t.Fatalf("registry accounting exceeded budget: %d > %d", manager.registryBytes, manager.config.RegistryBytes)
	}
	history, err := manager.History(trigger.ID)
	if err != nil || len(history.Events) == 0 || history.Events[len(history.Events)-1].Type != pressureEvent.Type || history.Events[len(history.Events)-1].Message != pressureEvent.Message {
		t.Fatalf("trigger history did not retain pressure event: (%+v, %v)", history, err)
	}
}

func TestRegistryBudgetReclaimsOldestHistoryAcrossRecords(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 4, MaxTaskBytes: 128, RegistryBytes: 850})
	first, _, err := manager.Admit("first", Request{Repository: "repo", Task: "one"})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := manager.Admit("second", Request{Repository: "repo", Task: "two"})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.AddEvent(first.ID, "detail", stringsOf('x', 100)); err != nil {
		t.Fatal(err)
	}
	if err := manager.AddEvent(second.ID, "detail", stringsOf('y', 370)); !errors.Is(err, ErrRegistryFull) {
		t.Fatalf("event exceeding aggregate budget = %v, want ErrRegistryFull", err)
	}
	if manager.registryBytes > uint64(manager.config.RegistryBytes) {
		t.Fatalf("registry charge exceeded budget: %d > %d", manager.registryBytes, manager.config.RegistryBytes)
	}
	firstHistory, err := manager.History(first.ID)
	if err != nil || !firstHistory.Truncated || len(firstHistory.Events) != 1 || firstHistory.Events[0].Type != "detail" {
		t.Fatalf("oldest history was not reclaimed/truncated: (%+v, %v)", firstHistory, err)
	}
	secondHistory, err := manager.History(second.ID)
	if err != nil || len(secondHistory.Events) != 1 || secondHistory.Truncated || secondHistory.Events[0].Type != "queued" {
		t.Fatalf("rejected event was partially retained: (%+v, %v)", secondHistory, err)
	}
}

func TestLifecycleTransitionsTruncateHistoryWhenEventCannotFit(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 4, MaxTaskBytes: 128, RegistryBytes: 362})
	job, _, err := manager.Admit("key", Request{Repository: "repo", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatalf("claim using reclaimed queued event: %v", err)
	}
	if err := manager.Finish(job.ID, StatusSucceeded); err != nil {
		t.Fatalf("finish after bounded event truncation: %v", err)
	}
	finished, err := manager.Get(job.ID)
	if err != nil || finished.Status != StatusSucceeded || manager.running != 0 {
		t.Fatalf("finished state = (%+v, %v), running=%d", finished, err, manager.running)
	}
	history, err := manager.History(job.ID)
	if err != nil || !history.Truncated {
		t.Fatalf("lifecycle history was not marked truncated: (%+v, %v)", history, err)
	}
}

func TestRegistryBudgetRejectsEventsWithoutCorruptingAccounting(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 3, MaxTaskBytes: 128, RegistryBytes: 500})
	job, _, err := manager.Admit("key", Request{Repository: "repo", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	before := manager.registryBytes
	if err := manager.AddEvent(job.ID, "large", stringsOf('x', 300)); !errors.Is(err, ErrRegistryFull) {
		t.Fatalf("large event = %v, want ErrRegistryFull", err)
	}
	if manager.registryBytes != before {
		t.Fatalf("rejected event changed logical accounting: got %d want %d", manager.registryBytes, before)
	}
	if err := manager.Finish(job.ID, StatusSucceeded); err != nil {
		t.Fatalf("finish within remaining budget: %v", err)
	}
	if manager.registryBytes > uint64(manager.config.RegistryBytes) || manager.registryBytes == 0 || manager.registryBytes == before {
		t.Fatalf("lifecycle transition did not update bounded accounting: got %d before %d", manager.registryBytes, before)
	}
	finished, err := manager.Get(job.ID)
	if err != nil || finished.Status != StatusSucceeded || manager.running != 0 {
		t.Fatalf("finish state = (%+v, %v), running=%d", finished, err, manager.running)
	}
}

func TestRegistryRejectsWhenAtCapWithNoTerminalRecord(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 2})
	first, _, err := manager.Admit("running", Request{Repository: "widget", Task: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	queued, _, err := manager.Admit("queued", Request{Repository: "widget", Task: "queued"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.Admit("over-cap", Request{Repository: "widget", Task: "rejected"}); !errors.Is(err, ErrRegistryFull) {
		t.Fatalf("active/queued cap rejection error = %v, want ErrRegistryFull", err)
	}
	if _, err := manager.Get(first.ID); err != nil {
		t.Fatalf("running job was not retained: %v", err)
	}
	if _, err := manager.Get(queued.ID); err != nil {
		t.Fatalf("queued job was not retained: %v", err)
	}
	if _, err := manager.Get("over-cap"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rejected job has record: %v", err)
	}
}

func TestAdmissionConcurrentSameKeyCreatesOneJob(t *testing.T) {
	const callers = 64
	manager := testManager(t, Config{QueueCapacity: callers, MaxConcurrentJobs: callers, MaxRecords: callers, MaxEventsPerJob: 4})
	ids := make(chan string, callers)
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			snapshot, _, err := manager.Admit("parallel-key", Request{Repository: "widget", Task: "one"})
			if err != nil {
				errs <- err
				return
			}
			ids <- snapshot.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Errorf("concurrent admission: %v", err)
	}
	var id string
	for got := range ids {
		if id == "" {
			id = got
		} else if got != id {
			t.Errorf("concurrent admissions produced IDs %q and %q", id, got)
		}
	}
	if id == "" {
		t.Fatal("no concurrent admission succeeded")
	}
	if len(manager.jobs) != 1 || len(manager.queue) != 1 {
		t.Fatalf("concurrent admission retained jobs=%d queued=%d, want one each", len(manager.jobs), len(manager.queue))
	}
}

func TestAdmissionConcurrentDistinctKeysHonorsCapacity(t *testing.T) {
	const callers = 48
	const capacity = 9
	manager := testManager(t, Config{QueueCapacity: capacity, MaxConcurrentJobs: 1, MaxRecords: capacity, MaxEventsPerJob: 2})
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted, full := 0, 0
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, err := manager.Admit(fmt.Sprintf("key-%d", i), Request{Repository: "widget", Task: "task"})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				accepted++
			case errors.Is(err, ErrQueueFull):
				full++
			default:
				t.Errorf("Admit() error = %v", err)
			}
		}(i)
	}
	wg.Wait()
	if accepted != capacity || full != callers-capacity || len(manager.jobs) != capacity || len(manager.queue) != capacity {
		t.Fatalf("accepted=%d full=%d records=%d queued=%d, want %d/%d/%d/%d", accepted, full, len(manager.jobs), len(manager.queue), capacity, callers-capacity, capacity, capacity)
	}
}

func TestEventHistoryTruncatesOldestEvents(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 3})
	job, _, err := manager.Admit("events", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		if err := manager.AddEvent(job.ID, fmt.Sprintf("custom-%d", i), "event"); err != nil {
			t.Fatal(err)
		}
	}
	history, err := manager.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !history.Truncated || len(history.Events) != 3 {
		t.Fatalf("History() = (%+v), want 3 events and truncated", history)
	}
	if history.Events[0].Type != "custom-2" || history.Events[2].Type != "custom-4" {
		t.Fatalf("retained events = %+v, want oldest retained custom-2 through custom-4", history.Events)
	}
}

func TestSnapshotsAndHistoryAreJSONSerializable(t *testing.T) {
	manager := testManager(t, testConfig())
	job, _, err := manager.Admit("json", Request{Repository: "widget", Task: "task", Issue: intPointer(4)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := json.Marshal(job); err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	history, err := manager.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := json.Marshal(history); err != nil {
		t.Fatalf("marshal history: %v", err)
	}
}

func TestSnapshotsAndHistoryAreDefensiveCopies(t *testing.T) {
	manager := testManager(t, testConfig())
	job, _, err := manager.Admit("copy", Request{Repository: "widget", Task: "task", Issue: intPointer(3)})
	if err != nil {
		t.Fatal(err)
	}
	*job.Request.Issue = 90
	job.Request.Task = "mutated"
	stored, err := manager.Get(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Request.Task != "task" || stored.Request.Issue == nil || *stored.Request.Issue != 3 {
		t.Fatalf("snapshot mutation changed manager state: %+v", stored)
	}
	if err := manager.AddEvent(job.ID, "check", "original"); err != nil {
		t.Fatal(err)
	}
	history, err := manager.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	history.Events[0].Type = "mutated"
	history.Events[0].Message = "mutated"
	storedHistory, err := manager.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if storedHistory.Events[0].Type != "queued" || storedHistory.Events[1].Message != "original" {
		t.Fatalf("history mutation changed manager state: %+v", storedHistory)
	}
}

func TestClaimNextEnforcesConfiguredConcurrency(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 4})
	first, _, err := manager.Admit("first", Request{Repository: "widget", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := manager.Admit("second", Request{Repository: "widget", Task: "second"})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := manager.ClaimNext()
	if err != nil || claimed.ID != first.ID {
		t.Fatalf("first ClaimNext() = (%+v, %v)", claimed, err)
	}
	if _, err := manager.ClaimNext(); !errors.Is(err, ErrNoWorkerSlots) {
		t.Fatalf("ClaimNext() at concurrency limit = %v, want ErrNoWorkerSlots", err)
	}
	if queued, err := manager.Get(second.ID); err != nil || queued.Status != StatusQueued {
		t.Fatalf("job blocked by concurrency limit was lost: (%+v, %v)", queued, err)
	}
	if err := manager.Finish(first.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	claimed, err = manager.ClaimNext()
	if err != nil || claimed.ID != second.ID || claimed.Status != StatusRunning {
		t.Fatalf("ClaimNext() after slot released = (%+v, %v)", claimed, err)
	}
}

func TestWaitClaimWakesAfterAdmission(t *testing.T) {
	manager := testManager(t, testConfig())
	result := make(chan struct {
		snapshot Snapshot
		err      error
	}, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		snapshot, err := manager.WaitClaim(context.Background())
		result <- struct {
			snapshot Snapshot
			err      error
		}{snapshot, err}
	}()
	<-started
	select {
	case got := <-result:
		t.Fatalf("WaitClaim returned before admission: (%+v, %v)", got.snapshot, got.err)
	case <-time.After(20 * time.Millisecond):
	}
	admitted, _, err := manager.Admit("wait", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-result:
		if got.err != nil || got.snapshot.ID != admitted.ID || got.snapshot.Status != StatusRunning {
			t.Fatalf("WaitClaim() = (%+v, %v), want admitted running job", got.snapshot, got.err)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitClaim did not wake after admission")
	}
}

func TestWaitClaimAttemptWakesAfterAdmission(t *testing.T) {
	manager := testManager(t, testConfig())
	result := make(chan struct {
		claim AttemptClaim
		err   error
	}, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		claim, err := manager.WaitClaimAttempt(context.Background())
		result <- struct {
			claim AttemptClaim
			err   error
		}{claim, err}
	}()
	<-started
	select {
	case got := <-result:
		t.Fatalf("WaitClaimAttempt returned before admission: (%+v, %v)", got.claim, got.err)
	case <-time.After(20 * time.Millisecond):
	}
	admitted, _, err := manager.Admit("wait-attempt", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-result:
		if got.err != nil || got.claim.Job.ID != admitted.ID || got.claim.Job.Status != StatusRunning {
			t.Fatalf("WaitClaimAttempt() = (%+v, %v), want admitted running job", got.claim, got.err)
		}
		if !validAttemptHandle(got.claim.Attempt) || got.claim.Attempt.JobID != admitted.ID {
			t.Fatalf("WaitClaimAttempt() attempt = %+v, want valid identity for assigned job %q", got.claim.Attempt, admitted.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitClaimAttempt did not wake after admission")
	}
}

func TestWaitClaimWakesWhenFinishReleasesWorkerSlot(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 4})
	first, _, err := manager.Admit("first", Request{Repository: "widget", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	queued, _, err := manager.Admit("queued", Request{Repository: "widget", Task: "queued"})
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan struct {
		snapshot Snapshot
		err      error
	}, 1)
	go func() {
		snapshot, err := manager.WaitClaim(context.Background())
		result <- struct {
			snapshot Snapshot
			err      error
		}{snapshot, err}
	}()
	select {
	case got := <-result:
		t.Fatalf("WaitClaim bypassed full worker capacity: (%+v, %v)", got.snapshot, got.err)
	case <-time.After(20 * time.Millisecond):
	}
	if err := manager.Finish(first.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-result:
		if got.err != nil || got.snapshot.ID != queued.ID || got.snapshot.Status != StatusRunning {
			t.Fatalf("WaitClaim() after slot release = (%+v, %v), want queued running job", got.snapshot, got.err)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitClaim did not wake after Finish released a worker slot")
	}
}

func TestWaitClaimReturnsOnContextCancellation(t *testing.T) {
	manager := testManager(t, testConfig())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		_, err := manager.WaitClaim(ctx)
		result <- err
	}()
	<-started
	select {
	case err := <-result:
		t.Fatalf("WaitClaim returned before cancellation: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("WaitClaim() error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitClaim did not return after context cancellation")
	}
}

func TestWaitClaimAttemptReturnsOnContextCancellation(t *testing.T) {
	manager := testManager(t, testConfig())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		_, err := manager.WaitClaimAttempt(ctx)
		result <- err
	}()
	<-started
	select {
	case err := <-result:
		t.Fatalf("WaitClaimAttempt returned before cancellation: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("WaitClaimAttempt() error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitClaimAttempt did not return after context cancellation")
	}
}

func TestWaitClaimWakesOnClose(t *testing.T) {
	manager := testManager(t, testConfig())
	result := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		_, err := manager.WaitClaim(context.Background())
		result <- err
	}()
	<-started
	select {
	case err := <-result:
		t.Fatalf("WaitClaim returned before close: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	manager.Close()
	select {
	case err := <-result:
		if !errors.Is(err, ErrManagerClosed) {
			t.Fatalf("WaitClaim() error = %v, want ErrManagerClosed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitClaim did not return after manager close")
	}
}

func TestWaitClaimAttemptWakesOnClose(t *testing.T) {
	manager := testManager(t, testConfig())
	result := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		_, err := manager.WaitClaimAttempt(context.Background())
		result <- err
	}()
	<-started
	select {
	case err := <-result:
		t.Fatalf("WaitClaimAttempt returned before close: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	manager.Close()
	select {
	case err := <-result:
		if !errors.Is(err, ErrManagerClosed) {
			t.Fatalf("WaitClaimAttempt() error = %v, want ErrManagerClosed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitClaimAttempt did not return after manager close")
	}
}

func TestCloseCancelsQueuedJobsButLeavesRunningForFinish(t *testing.T) {
	manager := testManager(t, Config{QueueCapacity: 3, MaxConcurrentJobs: 1, MaxRecords: 3, MaxEventsPerJob: 4})
	active, _, err := manager.Admit("active", Request{Repository: "widget", Task: "active"})
	if err != nil {
		t.Fatal(err)
	}
	active, err = manager.ClaimNext()
	if err != nil {
		t.Fatal(err)
	}
	queued, _, err := manager.Admit("queued", Request{Repository: "widget", Task: "queued"})
	if err != nil {
		t.Fatal(err)
	}
	manager.Close()
	manager.Close()

	gotQueued, err := manager.Get(queued.ID)
	if err != nil || gotQueued.Status != StatusCanceled {
		t.Fatalf("queued job after Close() = (%+v, %v), want canceled", gotQueued, err)
	}
	history, err := manager.History(queued.ID)
	if err != nil || len(history.Events) != 2 || history.Events[1].Type != string(StatusCanceled) {
		t.Fatalf("queued job history after Close() = (%+v, %v), want canceled event", history, err)
	}
	gotActive, err := manager.Get(active.ID)
	if err != nil || gotActive.Status != StatusRunning || manager.running != 1 {
		t.Fatalf("active job after Close() = (%+v, %v), running=%d; want running count 1", gotActive, err, manager.running)
	}
	if _, err := manager.ClaimNext(); !errors.Is(err, ErrManagerClosed) {
		t.Fatalf("ClaimNext() after Close() = %v, want ErrManagerClosed", err)
	}
	if _, _, err := manager.Admit("after-close", Request{Repository: "widget", Task: "task"}); !errors.Is(err, ErrManagerClosed) {
		t.Fatalf("Admit() after Close() = %v, want ErrManagerClosed", err)
	}
	if err := manager.Finish(active.ID, StatusSucceeded); err != nil {
		t.Fatalf("Finish(active) after Close(): %v", err)
	}
	if manager.running != 0 {
		t.Fatalf("running count after Finish() = %d, want 0", manager.running)
	}
	finished, err := manager.Get(active.ID)
	if err != nil || finished.Status != StatusSucceeded {
		t.Fatalf("active job after Finish() = (%+v, %v), want succeeded", finished, err)
	}
}

func TestAdmissionRacingCloseHasDeterministicOutcome(t *testing.T) {
	const attempts = 64
	for i := 0; i < attempts; i++ {
		manager := testManager(t, testConfig())
		start := make(chan struct{})
		type admissionResult struct {
			snapshot Snapshot
			err      error
		}
		result := make(chan admissionResult, 1)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			snapshot, _, err := manager.Admit("race", Request{Repository: "widget", Task: "task"})
			result <- admissionResult{snapshot: snapshot, err: err}
		}()
		go func() {
			defer wg.Done()
			<-start
			manager.Close()
		}()
		close(start)
		wg.Wait()
		close(result)
		outcome := <-result
		if outcome.err != nil && !errors.Is(outcome.err, ErrManagerClosed) {
			t.Fatalf("racing Admit() error = %v, want nil or ErrManagerClosed", outcome.err)
		}
		if outcome.err == nil {
			got, err := manager.Get(outcome.snapshot.ID)
			if err != nil || got.Status != StatusCanceled {
				t.Fatalf("admitted job after racing Close() = (%+v, %v), want canceled", got, err)
			}
		} else if len(manager.jobs) != 0 {
			t.Fatalf("closed manager retained %d job(s) after rejected admission", len(manager.jobs))
		}
		if len(manager.queue) != 0 {
			t.Fatalf("queue after racing Close() = %d, want empty", len(manager.queue))
		}
		if _, _, err := manager.Admit("late", Request{Repository: "widget", Task: "late"}); !errors.Is(err, ErrManagerClosed) {
			t.Fatalf("late Admit() error = %v, want ErrManagerClosed", err)
		}
	}
}

func TestLifecycleAndInvalidTransitions(t *testing.T) {
	manager := testManager(t, testConfig())
	job, _, err := manager.Admit("lifecycle", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(job.ID, StatusSucceeded); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("Finish(queued) error = %v, want ErrInvalidTransition", err)
	}
	running, err := manager.ClaimNext()
	if err != nil || running.Status != StatusRunning {
		t.Fatalf("ClaimNext() = (%+v, %v)", running, err)
	}
	for _, status := range []Status{StatusQueued, StatusRunning, Status("unknown")} {
		if err := manager.Finish(job.ID, status); !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("Finish(%q) error = %v, want ErrInvalidTransition", status, err)
		}
	}
	if err := manager.Finish(job.ID, StatusFailed); err != nil {
		t.Fatal(err)
	}
	finished, err := manager.Get(job.ID)
	if err != nil || finished.Status != StatusFailed || finished.UpdatedAt.Before(running.UpdatedAt) {
		t.Fatalf("finished snapshot = (%+v, %v)", finished, err)
	}
	if _, err := manager.ClaimNext(); !errors.Is(err, ErrNoQueuedJobs) {
		t.Fatalf("empty ClaimNext() error = %v, want ErrNoQueuedJobs", err)
	}
}

func TestAdmissionAndEventInputValidation(t *testing.T) {
	manager := testManager(t, testConfig())
	invalid := []struct {
		name string
		key  string
		req  Request
	}{
		{"empty key", "", Request{Repository: "widget", Task: "task"}},
		{"oversized key", string(make([]byte, maxKeyBytes+1)), Request{Repository: "widget", Task: "task"}},
		{"blank repository", "key", Request{Repository: " \t", Task: "task"}},
		{"oversized repository", "key", Request{Repository: stringsOf('r', maxAliasBytes+1), Task: "task"}},
		{"blank task", "key", Request{Repository: "widget", Task: " \n "}},
		{"oversized task", "key", Request{Repository: "widget", Task: stringsOf('t', maxTaskBytes+1)}},
		{"invalid UTF-8", "key", Request{Repository: string([]byte{0xff}), Task: "task"}},
		{"control in alias", "key", Request{Repository: "wid\x00get", Task: "task"}},
		{"nonpositive issue", "key", Request{Repository: "widget", Task: "task", Issue: intPointer(0)}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := manager.Admit(tc.key, tc.req); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("Admit() error = %v, want ErrInvalidInput", err)
			}
		})
	}
	job, _, err := manager.Admit("valid", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ eventType, message string }{
		{"", "message"}, {"bad\x00type", "message"}, {"type", stringsOf('m', maxEventBytes+1)}, {"type", string([]byte{0xff})},
	} {
		if err := manager.AddEvent(job.ID, tc.eventType, tc.message); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("AddEvent(%q, %q) error = %v, want ErrInvalidInput", tc.eventType, tc.message, err)
		}
	}
}

func TestParseProgressEventAcceptsEverySupportedStageAndState(t *testing.T) {
	stages := []string{"requirements", "implement", "review", "document"}
	states := []string{"started", "completed", "failed"}
	for _, stage := range stages {
		for _, state := range states {
			t.Run(stage+"/"+state, func(t *testing.T) {
				got, ok := ParseProgressEvent("stage=" + stage + " state=" + state)
				want := &ProgressSummary{Stage: stage, State: state}
				if !ok || !reflect.DeepEqual(got, want) {
					t.Fatalf("ParseProgressEvent() = (%+v, %t), want (%+v, true)", got, ok, want)
				}
			})
		}
	}
}

func TestParseProgressEventRejectsMalformedAndUnsupportedInput(t *testing.T) {
	for _, message := range []string{
		"", "stage=implement", "state=started stage=implement", "stage=implement state=started extra=value",
		"stage=unknown state=started", "stage=implement state=unknown", "stage= state=started",
		"stage=implement state=", "stage=implement  state=started", " stage=implement state=started",
		"stage=implement state=started ", "stage=implementation state=started", "stage=implement state=running",
	} {
		t.Run(fmt.Sprintf("%q", message), func(t *testing.T) {
			if got, ok := ParseProgressEvent(message); ok || got != nil {
				t.Fatalf("ParseProgressEvent(%q) = (%+v, %t), want (nil, false)", message, got, ok)
			}
		})
	}
}

func TestRecordProgressForAttemptUpdatesActiveJobProgress(t *testing.T) {
	manager := testManager(t, testConfig())
	job, _, err := manager.Admit("progress", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttemptForWorker("worker-a", "boot-a")
	if err != nil {
		t.Fatalf("ClaimNextAttemptForWorker() error = %v", err)
	}

	progressUpdates := []ProgressSummary{
		{Stage: "requirements", State: "started"},
		{Stage: "implement", State: "completed"},
	}
	for _, progress := range progressUpdates {
		if err := manager.RecordProgressForAttempt(claim.Attempt, progress); err != nil {
			t.Fatalf("RecordProgressForAttempt(%+v) error = %v", progress, err)
		}
		got, err := manager.Get(job.ID)
		if err != nil || got.Progress == nil || *got.Progress != progress {
			t.Fatalf("Get() progress = (%+v, %v), want latest update %+v", got.Progress, err, progress)
		}
		if got.Worker == nil || *got.Worker != (WorkerSummary{WorkerID: "worker-a", BootID: "boot-a"}) {
			t.Fatalf("Get() worker = %+v, want active attempt identity", got.Worker)
		}
	}
}

func TestRecordProgressForAttemptRejectsInvalidProgressWithoutMutation(t *testing.T) {
	manager := testManager(t, testConfig())
	job, _, err := manager.Admit("invalid-progress", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttemptForWorker("worker-a", "boot-a")
	if err != nil {
		t.Fatal(err)
	}
	initialProgress := ProgressSummary{Stage: "requirements", State: "started"}
	if err := manager.RecordProgressForAttempt(claim.Attempt, initialProgress); err != nil {
		t.Fatal(err)
	}
	before, err := manager.Get(job.ID)
	if err != nil {
		t.Fatal(err)
	}

	for _, invalid := range []ProgressSummary{
		{}, {Stage: "unknown", State: "started"}, {Stage: "implement", State: "running"},
		{Stage: "", State: "completed"}, {Stage: "review", State: ""},
	} {
		if err := manager.RecordProgressForAttempt(claim.Attempt, invalid); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("RecordProgressForAttempt(%+v) error = %v, want ErrInvalidInput", invalid, err)
		}
		after, err := manager.Get(job.ID)
		if err != nil || !reflect.DeepEqual(after, before) {
			t.Fatalf("rejected progress %+v changed the job: before=%+v after=%+v err=%v", invalid, before, after, err)
		}
	}
}

func TestRecordProgressForAttemptRejectsStaleAttemptWithoutMutation(t *testing.T) {
	manager := testManager(t, testConfig())
	job, _, err := manager.Admit("stale-progress", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttemptForWorker("worker-a", "boot-a")
	if err != nil {
		t.Fatal(err)
	}
	progress := ProgressSummary{Stage: "review", State: "started"}
	if err := manager.RecordProgressForAttempt(claim.Attempt, progress); err != nil {
		t.Fatal(err)
	}
	before, err := manager.Get(job.ID)
	if err != nil {
		t.Fatal(err)
	}

	staleAttempts := []AttemptHandle{claim.Attempt, claim.Attempt}
	staleAttempts[0].Generation++
	staleAttempts[1].OwnerToken = strings.Repeat("0", 64)
	for _, stale := range staleAttempts {
		if err := manager.RecordProgressForAttempt(stale, ProgressSummary{Stage: "document", State: "completed"}); !errors.Is(err, ErrStaleAttempt) {
			t.Errorf("RecordProgressForAttempt(stale attempt) error = %v, want ErrStaleAttempt", err)
		}
		after, err := manager.Get(job.ID)
		if err != nil || !reflect.DeepEqual(after, before) {
			t.Fatalf("stale attempt changed the job: before=%+v after=%+v err=%v", before, after, err)
		}
	}
}

func TestLocalManagerSetAttemptIdentity(t *testing.T) {
	manager := testManager(t, testConfig())
	job, _, err := manager.Admit("set-attempt-identity", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatalf("ClaimNextAttempt() error = %v", err)
	}
	if claim.Job.ID != job.ID {
		t.Fatalf("claimed job ID = %q, want %q", claim.Job.ID, job.ID)
	}
	if claim.Job.Worker != nil {
		t.Fatalf("claimed job worker = %+v, want absent before identity is set", claim.Job.Worker)
	}
	before, err := manager.Get(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if before.Worker != nil {
		t.Fatalf("Get() worker = %+v, want absent before identity is set", before.Worker)
	}

	attempt := claim.Attempt
	attempt.WorkerID, attempt.BootID = "worker-local-test", "boot-local-test"
	if err := manager.SetAttemptIdentity(attempt); err != nil {
		t.Fatalf("SetAttemptIdentity() error = %v", err)
	}
	got, err := manager.Get(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantWorker := &WorkerSummary{WorkerID: attempt.WorkerID, BootID: attempt.BootID}
	if !reflect.DeepEqual(got.Worker, wantWorker) {
		t.Fatalf("Get() worker = %+v, want %+v", got.Worker, wantWorker)
	}
	before = got

	staleAttempts := []AttemptHandle{attempt, attempt}
	staleAttempts[0].Generation++
	staleAttempts[1].WorkerID = "different-worker"
	for _, stale := range staleAttempts {
		if err := manager.SetAttemptIdentity(stale); !errors.Is(err, ErrStaleAttempt) {
			t.Errorf("SetAttemptIdentity(stale attempt) error = %v, want ErrStaleAttempt", err)
		}
		after, err := manager.Get(job.ID)
		if err != nil || !reflect.DeepEqual(after, before) {
			t.Fatalf("stale attempt changed the job: before=%+v after=%+v err=%v", before, after, err)
		}
	}
}

func intPointer(value int) *int { return &value }

func stringsOf(char byte, count int) string {
	return string(makeRepeated(char, count))
}

func makeRepeated(char byte, count int) []byte {
	value := make([]byte, count)
	for i := range value {
		value[i] = char
	}
	return value
}

func TestRunEvidenceIsOptionalAndPrivate(t *testing.T) {
	var evidence VerificationEvidence
	if err := json.Unmarshal([]byte(`{"checks":[],"limitations":[]}`), &evidence); err != nil || evidence.Run != nil {
		t.Fatalf("legacy evidence = %+v err=%v", evidence, err)
	}
	evidence.Run = &RunSummary{Service: "openai", Isolation: IsolationProcess}
	data, err := json.Marshal(Snapshot{Status: StatusSucceeded, Verification: &evidence})
	if err != nil || strings.Contains(string(data), `"run"`) || strings.Contains(string(data), "openai") {
		t.Fatalf("public snapshot = %s err=%v", data, err)
	}
}

func TestVerificationEvidenceCheckAndLimitationContract(t *testing.T) {
	generated := func(count int) []VerificationCheck {
		checks := make([]VerificationCheck, count)
		for index := range checks {
			checks[index] = VerificationCheck{Name: fmt.Sprintf("check-%02d", index+1), Outcome: VerificationPassed}
		}
		return checks
	}
	for _, tc := range []struct {
		name   string
		checks []VerificationCheck
		want   bool
	}{
		{"generated labels in order", generated(2), true},
		{"empty list", nil, true},
		{"one named check", []VerificationCheck{{Name: VerificationCheckTests, Outcome: VerificationPassed}}, true},
		{"all four named checks in any order", []VerificationCheck{{Name: "build", Outcome: VerificationCanceled}, {Name: "vet", Outcome: VerificationFailed}, {Name: "lint", Outcome: VerificationNotCompleted}, {Name: "tests", Outcome: VerificationPassed}}, true},
		{"unknown named check", []VerificationCheck{{Name: "typecheck", Outcome: VerificationPassed}}, false},
		{"duplicate named check", []VerificationCheck{{Name: "tests", Outcome: VerificationPassed}, {Name: "tests", Outcome: VerificationFailed}}, false},
		{"mixed generated and named checks", []VerificationCheck{{Name: "check-01", Outcome: VerificationPassed}, {Name: "tests", Outcome: VerificationPassed}}, false},
		{"named check before generated label", []VerificationCheck{{Name: "tests", Outcome: VerificationPassed}, {Name: "check-01", Outcome: VerificationPassed}}, false},
		{"generated label out of sequence", []VerificationCheck{{Name: "check-01", Outcome: VerificationPassed}, {Name: "check-03", Outcome: VerificationPassed}}, false},
		{"over-cap generated list", generated(MaxVerificationChecks + 1), false},
		{"unsupported outcome on named check", []VerificationCheck{{Name: "lint", Outcome: "skipped"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidVerificationChecks(tc.checks); got != tc.want {
				t.Fatalf("ValidVerificationChecks() = %t, want %t", got, tc.want)
			}
		})
	}
	if !ValidVerificationLimitations([]string{LimitationNoProjectChecksFound, LimitationNoChecksConfigured}) {
		t.Fatal("closed-set limitations rejected")
	}
	if ValidVerificationLimitations([]string{"Factory found no tests."}) {
		t.Fatal("unlisted limitation accepted")
	}
}
