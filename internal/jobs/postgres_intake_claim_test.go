package restjobs

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// An admitted issue Thread must be claimable by the same kind of Worker that claims dashboard Threads
// in remote-worker mode. Native-adapter Workers claim with threadSessions=true, so the intake Thread has to be a session Thread.
func TestPostgresIssueIntakeThreadIsClaimableBySessionWorker(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL intake claim coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	store, err := NewPostgresStore(scopedPostgresDB(t, admin, dsn), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	ctx := context.Background()
	if _, err := store.EnablePollerIntakeSource(ctx, "acme/issues", "factory", "operator"); err != nil {
		t.Fatal(err)
	}
	number := 9
	request := Request{Repository: "widget", Task: "intake task", Issue: &number, IssueProvenance: &IssueProvenance{Tracker: "github", SourceRepository: "acme/issues", IssueNumber: number, Version: strings.Repeat("a", 64), URL: "https://github.com/acme/issues/issues/9", Title: "Intake"}}
	thread, _, err := store.AdmitIssuePollerThread(ctx, "intake-claim-key", "operator", request, "factory", IntakeOwner{SourceRepository: "acme/issues", TriggerLabel: "factory", Kind: IntakeOwnerPoller, Generation: 1})
	if err != nil || len(thread.Jobs) != 1 {
		t.Fatalf("admit intake thread=(%+v,%v), want one job", thread, err)
	}
	projects, err := store.GitHubTicketProjects(ctx)
	if err != nil || projects["widget"] != "acme/issues" {
		t.Fatalf("intake did not reserve project: %v %v", projects, err)
	}
	report := GitHubIssue{Repository: "acme/issues", Number: number, State: "open", Version: "manual"}
	if id, err := store.GitHubTicket(ctx, report.Key()); err != nil || id != thread.Thread.ID {
		t.Errorf("picker missed intake ticket: %q %v", id, err)
	}
	existing, replay, err := store.CreateTicketAs("manual", "operator", Ticket{Repository: "widget", Task: "quoted", GitHub: &report})
	if err != nil || !replay || existing.Thread.ID != thread.Thread.ID {
		t.Errorf("manual import duplicated intake: %v", err)
	}
	report.Number = 10
	manual, _, err := store.CreateTicketAs("next", "operator", Ticket{Repository: "widget", Task: "quoted", GitHub: &report})
	if err != nil {
		t.Fatal(err)
	}
	number = 10
	request.IssueProvenance.IssueNumber = 10
	request.IssueProvenance.URL = "https://github.com/acme/issues/issues/10"
	if _, _, err := store.AdmitIssuePollerThread(ctx, "manual-first", "operator", request, "factory", IntakeOwner{SourceRepository: "acme/issues", TriggerLabel: "factory", Kind: IntakeOwnerPoller, Generation: 1}); !errors.Is(err, ErrProvenanceConflict) {
		t.Errorf("intake did not refuse manual ticket: %v", err)
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	reason, err := store.giveTicketTx(ctx, tx, HandInAssignment{ThreadID: manual.Thread.ID, Actor: "operator", Repository: "widget", Agent: "codex"}, 0)
	_ = tx.Rollback()
	if err != nil || reason == "" {
		t.Errorf("agent handoff: %q %v", reason, err)
	}
	if _, err := store.ClaimRemoteAttempt(ctx, "intake-plain-claim", "worker-plain", "boot-plain", []string{"widget"}, false); !errors.Is(err, ErrNoQueuedJobs) {
		t.Fatalf("plain worker claim err=%v, want no claim for a session Thread", err)
	}
	claim, err := store.ClaimRemoteAttempt(ctx, "intake-session-claim", "worker-session", "boot-session", []string{"widget"}, true)
	if err != nil || claim.Job.ID != thread.Jobs[0].ID {
		t.Fatalf("session worker claim=(%+v,%v), want intake job %s", claim, err, thread.Jobs[0].ID)
	}
}

// Connecting a new GitHub token clears only the token-class check errors, so other errors stay visible.
func TestPostgresClearIntakeTokenErrorsKeepsOtherErrors(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL intake coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	store, err := NewPostgresStore(scopedPostgresDB(t, admin, dsn), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	ctx := context.Background()
	checked := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	want := map[string]string{"acme/rejected": "", "acme/forbidden": "", "acme/limited": "rate_limited"}
	for source, lastError := range map[string]string{"acme/rejected": "token_rejected", "acme/forbidden": "issues_forbidden", "acme/limited": "rate_limited"} {
		if _, err := store.EnablePollerIntakeSource(ctx, source, "factory", "operator"); err != nil {
			t.Fatal(err)
		}
		if err := store.RecordIntakeSourceCheck(ctx, source, "factory", checked, lastError); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.ClearIntakeTokenErrors(ctx); err != nil {
		t.Fatal(err)
	}
	for source, lastError := range want {
		got, err := store.GetIntakeSource(ctx, source, "factory")
		if err != nil || got.LastError != lastError {
			t.Fatalf("source %s last_error=(%q,%v), want %q", source, got.LastError, err, lastError)
		}
	}
}
