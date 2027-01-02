package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestRemoteHarnessUnrunChecksDoNotClaimMissingConfiguration(t *testing.T) {
	evidence := remoteCheckEvidence([][]string{{"test", "-d", "."}})
	if len(evidence.Checks) != 1 || evidence.Checks[0].Outcome != restjobs.VerificationNotCompleted {
		t.Fatalf("unrun check evidence: %+v", evidence)
	}
	for _, limitation := range evidence.Limitations {
		if limitation == restjobs.LimitationNoChecksConfigured {
			t.Fatal("configured but unrun check reported as unconfigured")
		}
	}
}

func TestRemoteHarnessChecksPreserveCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	evidence, err := runRemoteChecks(ctx, t.TempDir(), [][]string{{"test", "-d", "."}, {"test", "-d", "."}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("check cancellation lost: %v", err)
	}
	if evidence.Checks[0].Outcome != restjobs.VerificationCanceled || evidence.Checks[1].Outcome != restjobs.VerificationNotCompleted {
		t.Fatalf("unexpected cancellation evidence: %+v", evidence)
	}
}

func TestRemoteHarnessChecksStopAndHideProcessErrors(t *testing.T) {
	dir := t.TempDir()
	evidence, err := runRemoteChecks(context.Background(), dir, [][]string{{"sh", "-c", "echo private-check-output >&2; exit 1"}, {"touch", "must-not-exist"}})
	if err == nil || err.Error() != "configured Worker check did not pass" {
		t.Fatalf("unexpected public check error: %v", err)
	}
	if evidence.Checks[0].Outcome != restjobs.VerificationFailed || evidence.Checks[1].Outcome != restjobs.VerificationNotCompleted {
		t.Fatalf("unexpected failure evidence: %+v", evidence)
	}
	if _, err := os.Stat(filepath.Join(dir, "must-not-exist")); !os.IsNotExist(err) {
		t.Fatalf("later check ran: %v", err)
	}
}

func TestRemoteHarnessChecksFilterEnvironment(t *testing.T) {
	t.Setenv("FACTORY_CHECK_TEST_SECRET", "must-not-inherit")
	dir := t.TempDir()
	_, err := runRemoteChecks(context.Background(), dir, [][]string{{"sh", "-c", `test -z "$FACTORY_CHECK_TEST_SECRET" && test "$HOME" = "$PWD" && test -n "$PATH"`}})
	if err != nil {
		t.Fatalf("check environment contract failed: %v", err)
	}
}

func TestRemoteHarnessChecksPreserveDeadline(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	evidence, err := runRemoteChecks(ctx, t.TempDir(), [][]string{{"test", "-d", "."}})
	if !errors.Is(err, context.DeadlineExceeded) || evidence.Checks[0].Outcome != restjobs.VerificationCanceled {
		t.Fatalf("deadline lost: %+v %v", evidence, err)
	}
}

func TestRemoteHarnessChecksValidateActualWorkspace(t *testing.T) {
	dir := t.TempDir()
	checks := [][]string{{"test", "-f", "actual-result"}}
	evidence, err := runRemoteChecks(context.Background(), dir, checks)
	if err == nil || len(evidence.Checks) != 1 || evidence.Checks[0].Outcome != restjobs.VerificationFailed {
		t.Fatal("missing result passed checks")
	}
	if err := os.WriteFile(filepath.Join(dir, "actual-result"), []byte("verified"), 0600); err != nil {
		t.Fatal(err)
	}
	evidence, err = runRemoteChecks(context.Background(), dir, checks)
	if err != nil || evidence.Checks[0].Outcome != restjobs.VerificationPassed {
		t.Fatal("actual result did not pass")
	}
}
