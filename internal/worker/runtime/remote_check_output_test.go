package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &logged
}

func TestChecksKeepWhatTheyPrintedForEveryOutcome(t *testing.T) {
	previous := remoteCheckTimeout
	remoteCheckTimeout = 400 * time.Millisecond
	t.Cleanup(func() { remoteCheckTimeout = previous })
	const token = "made-up-provider-token"
	redact := func(text string) string { return redactSecret(text, token) }
	for _, tc := range []struct{ name, script, outcome, output string }{
		{"passed", "echo ok", restjobs.VerificationPassed, "ok"},
		{"passed and quiet", "true", restjobs.VerificationPassed, ""},
		{"failed", "echo one; echo two >&2; exit 1", restjobs.VerificationFailed, "one\ntwo"},
		{"timed out", "echo waiting; sleep 30", restjobs.VerificationNotCompleted, "waiting"},
		{"prints a token", "echo using " + token + "; exit 1", restjobs.VerificationFailed, "using [redacted]"},
		{"prints terminal codes", `printf '\033[31mred\033[0m\n'; exit 1`, restjobs.VerificationFailed, "red"},
	} {
		for _, advisory := range []bool{false, true} {
			logged := captureLog(t)
			plan := configuredCheckPlan([][]string{{"sh", "-c", tc.script}})
			plan.checks[0].Advisory, plan.redact = advisory, redact
			evidence, _ := runRemoteCheckPlan(context.Background(), t.TempDir(), plan, t.TempDir())
			check := evidence.Checks[0]
			if check.Outcome != tc.outcome || check.Output != tc.output || check.DurationMS < 1 || check.OutputTruncated {
				t.Errorf("%s, advisory %v: check = %+v", tc.name, advisory, check)
			}
			if tc.output != "" && strings.Contains(logged.String(), tc.output) {
				t.Errorf("%s: Factory's log carries the output: %s", tc.name, logged)
			}
		}
	}
}

func TestACanceledCheckKeepsWhatItPrinted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := filepath.Join(t.TempDir(), "started")
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(started); err == nil {
				cancel()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	evidence, err := runRemoteChecks(ctx, t.TempDir(), [][]string{{"sh", "-c", "echo halfway; touch " + started + "; sleep 30"}, {"true"}})
	if err == nil || evidence.Checks[0].Outcome != restjobs.VerificationCanceled || evidence.Checks[0].Output != "halfway" || evidence.Checks[0].DurationMS < 1 {
		t.Fatalf("canceled check = %+v, %v", evidence.Checks[0], err)
	}
	if later := evidence.Checks[1]; later.Output != "" || later.DurationMS != 0 {
		t.Fatalf("a check that did not run = %+v, want no output and no time", later)
	}
}

func TestLongCheckOutputKeepsItsEnd(t *testing.T) {
	evidence, _ := runRemoteChecks(context.Background(), t.TempDir(), [][]string{{"sh", "-c", "seq 1 5000; exit 1"}})
	check := evidence.Checks[0]
	if lines := strings.Split(check.Output, "\n"); !check.OutputTruncated || len(lines) != restjobs.MaxVerificationOutputLines || lines[len(lines)-1] != "5000" {
		t.Fatalf("check = %+v, want the last lines", check)
	}
}

func TestTheWebsiteCheckHasATimeAndNoOutput(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<a href="gone.html">x</a>`), 0o600); err != nil {
		t.Fatal(err)
	}
	evidence, err := runRemoteCheckPlan(context.Background(), dir, websiteCheckPlan(dir), "")
	if err != nil || len(evidence.Checks) != 1 || evidence.Checks[0].Outcome != restjobs.VerificationFailed || evidence.Checks[0].DurationMS < 1 || evidence.Checks[0].Output != "" {
		t.Fatalf("website check = %+v, %v", evidence.Checks, err)
	}
}

func TestSandboxedCheckOutputIsCleanedAgainAndStaysOutOfThePullRequest(t *testing.T) {
	logged := captureLog(t)
	printing := func(outcome sandbox.CheckOutcome, output sandbox.CheckOutput) sandbox.HarnessFunc {
		return func(_ context.Context, _ sandbox.Job, _, resultDir string) error {
			result := succeeded("changed")
			result.files = map[string]string{"verified-result": "actual change"}
			result.checks = []sandbox.CheckResult{{Name: restjobs.VerificationCheckTests, Outcome: outcome, CheckOutput: output}}
			return result.write(t, resultDir)
		}
	}
	// The Worker's own secret in this test is "test-secret". The sandbox does not know it, so it cannot hide it.
	finished, publisher, _, err, _ := runSandboxedHarness(t, configRemoteWithChecks(nil, nil), remoteHeartbeatResult{}, context.Background(),
		printing(sandbox.CheckFailed, sandbox.CheckOutput{Output: "marker-in-output test-secret", OutputTruncated: true, DurationMS: 1234}))
	if err != nil || publisher.calls != 1 || len(finished.Evidence.Checks) != 1 {
		t.Fatalf("evidence=%+v err=%v publications=%d", finished.Evidence, err, publisher.calls)
	}
	if check := finished.Evidence.Checks[0]; check.Output != "marker-in-output [redacted]" || !check.OutputTruncated || check.DurationMS != 1234 {
		t.Fatalf("check = %+v", check)
	}
	if text, _ := json.Marshal(publisher.last); strings.Contains(string(text), "marker-in-output") {
		t.Fatalf("the pull request carries check output: %s", text)
	}
	if strings.Contains(logged.String(), "marker-in-output") {
		t.Fatalf("Factory's log carries check output: %s", logged)
	}
	// One long line loses its start, here inside the secret.
	finished, _, _, err, _ = runSandboxedHarness(t, configRemoteWithChecks(nil, nil), remoteHeartbeatResult{}, context.Background(),
		printing(sandbox.CheckFailed, sandbox.CheckOutput{Output: "t-secret and the rest", OutputTruncated: true, DurationMS: 5}))
	if check := finished.Evidence.Checks[0]; err != nil || check.Output != " and the rest" {
		t.Fatalf("cut check = %+v, %v", check, err)
	}
	// A pass keeps less, whatever the helper sent.
	finished, _, _, err, _ = runSandboxedHarness(t, configRemoteWithChecks(nil, nil), remoteHeartbeatResult{}, context.Background(),
		printing(sandbox.CheckPassed, sandbox.CheckOutput{Output: strings.Repeat("line\n", 50) + "end", DurationMS: 5}))
	if check := finished.Evidence.Checks[0]; err != nil || strings.Count(check.Output, "\n") != restjobs.MaxPassedOutputLines-1 || !strings.HasSuffix(check.Output, "\nend") || !check.OutputTruncated {
		t.Fatalf("passed check = %+v, %v", check, err)
	}
}

// A Controller from before check output refuses the fields it does not know, or a body that is too large for it.
func TestCheckOutputIsLeftOutForAnOlderController(t *testing.T) {
	attempt := remoteWorkerAttempt{JobID: sandboxTestJob, Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"}
	checks := []restjobs.VerificationCheck{{Name: "check-01", Outcome: restjobs.VerificationFailed, Detail: "a detail", Description: "make test", Output: "FAIL", OutputTruncated: true, DurationMS: 12}}
	for _, refusal := range []int{http.StatusBadRequest, http.StatusRequestEntityTooLarge} {
		var finishes []remoteWorkerFinish
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var sent remoteWorkerFinish
			if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
				t.Error(err)
			}
			finishes = append(finishes, sent)
			if check := sent.Evidence.Checks[0]; check.Output != "" || check.OutputTruncated || check.DurationMS != 0 {
				w.WriteHeader(refusal)
				return
			}
			_, _ = w.Write([]byte(`{"status":"finished"}`))
		}))
		outcome := remoteWorkerFinish{Status: restjobs.StatusFailed, Evidence: remoteWorkerEvidence{Reply: "a reply", Failure: restjobs.FailureChecks, Checks: checks, Limitations: []string{restjobs.LimitationAgentNotVerdict}}}
		client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
		err := retryRemoteFinish(context.Background(), client, attempt, outcome)
		server.Close()
		if err != nil || len(finishes) != 2 {
			t.Fatalf("refused with %d: %d finishes, %v", refusal, len(finishes), err)
		}
		want := restjobs.VerificationCheck{Name: "check-01", Outcome: restjobs.VerificationFailed, Detail: "a detail", Description: "make test"}
		if last := finishes[1].Evidence; last.Checks[0] != want || last.Reply != "a reply" || last.Failure != restjobs.FailureChecks {
			t.Fatalf("refused with %d: last finish = %+v, want everything the Controller knows", refusal, last)
		}
	}
	if checks[0].Output != "FAIL" {
		t.Fatal("the Worker's own evidence changed")
	}
}

// The Worker's own secret in this test is "test-secret".
func TestAWorkerHidesItsSecretsInCheckOutput(t *testing.T) {
	for _, exit := range []string{"0", "1"} {
		config := configRemoteWithChecks([][]string{{"sh", "-c", "echo using test-secret; exit " + exit}}, nil)
		finished, _, _, _ := runAutoCheckHarness(t, config, 0)
		if len(finished.Evidence.Checks) != 1 || finished.Evidence.Checks[0].Output != "using [redacted]" {
			t.Errorf("exit %s: checks = %+v", exit, finished.Evidence.Checks)
		}
	}
}
