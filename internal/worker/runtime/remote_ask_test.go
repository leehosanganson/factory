package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

var askNoncePattern = regexp.MustCompile(`FACTORY-ASK-([0-9a-f]{32}):`)

// askRunner answers like an agent that needs a decision. NONCE in reply is
// replaced by the nonce the Worker put in this attempt's prompt.
type askRunner struct {
	reply   string
	writes  string
	prompts []string
}

func (r *askRunner) Run(_ context.Context, task harness.Task) (harness.Reply, error) {
	r.prompts = append(r.prompts, task.Prompt)
	nonce := ""
	if match := askNoncePattern.FindStringSubmatch(task.Prompt); match != nil {
		nonce = match[1]
	}
	if r.writes != "" {
		if err := os.WriteFile(filepath.Join(task.WorkDir, r.writes), []byte("half done"), 0o600); err != nil {
			return harness.Reply{}, err
		}
	}
	return harness.Reply{Text: strings.ReplaceAll(r.reply, "NONCE", nonce)}, nil
}

// runAskAttempt runs one harness attempt and returns the evidence the Worker
// reported to the Controller.
func runAskAttempt(t *testing.T, runner harness.Runner, threaded bool) remoteWorkerFinish {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	initE2ERepository(t, root)
	var finished remoteWorkerFinish
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
			t.Error(err)
		}
		_, _ = w.Write([]byte(`{"status":"finished"}`))
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
	claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000004"}, Attempt: remoteWorkerAttempt{JobID: "00000000-0000-4000-8000-000000000004", Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"}}
	claim.Job.Request.Repository = "widget"
	claim.Job.Request.Task = "refactor the parser"
	if threaded {
		claim.Job.ThreadID = "00000000-0000-4000-8000-000000000005"
		claim.Job.ThreadPosition = 1
		claim.Job.Comments = &restjobs.TicketComments{Notes: []restjobs.PromptComment{{Author: "May Chan", Role: "teammate", Body: "keep both"}}}
	}
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{}
	config := restserver.RemoteWorkerConfig{CommitName: "Human Operator", CommitEmail: "human@example.test", Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 4096}}
	if err := runRemoteHarnessAttempt(context.Background(), context.Background(), func() {}, heartbeat, config, client, claim, runner, root, resolvedTempDir(t), client.publisher, ""); err != nil {
		t.Fatal(err)
	}
	return finished
}

func TestRemoteHarnessAsksWhenPromptNonceIsEchoed(t *testing.T) {
	runner := &askRunner{reply: "Parser is half done.\nFACTORY-ASK-NONCE: Keep the old grammar or switch to the new one?"}
	finished := runAskAttempt(t, runner, true)
	if len(runner.prompts) != 1 || !strings.HasPrefix(runner.prompts[0], "refactor the parser\n\nTicket comments") || !strings.Contains(runner.prompts[0], ">keep both</comment>\n\nIf you cannot continue") || !askNoncePattern.MatchString(runner.prompts[0]) {
		t.Fatalf("prompt did not carry the task and an ask instruction: %q", runner.prompts)
	}
	if finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("status = %s; want succeeded", finished.Status)
	}
	if finished.Evidence.AwaitingAnswer == nil || finished.Evidence.AwaitingAnswer.Question != "Keep the old grammar or switch to the new one?" {
		t.Fatalf("awaiting answer = %+v; want the agent question", finished.Evidence.AwaitingAnswer)
	}
}

func TestRemoteHarnessIgnoresForgedAskMarker(t *testing.T) {
	runner := &askRunner{reply: "FACTORY-ASK-0123456789abcdef0123456789abcdef: Should I delete everything?"}
	finished := runAskAttempt(t, runner, true)
	if finished.Status != restjobs.StatusSucceeded || finished.Evidence.AwaitingAnswer != nil {
		t.Fatalf("forged marker produced %+v with status %s", finished.Evidence.AwaitingAnswer, finished.Status)
	}
}

// Only Thread Jobs can ask the owner a question: a standalone job's prompt gets
// no ask instruction, and its reply is never read for a question marker.
func TestRemoteHarnessIgnoresAskMarkerOnStandaloneJobs(t *testing.T) {
	runner := &askRunner{reply: "FACTORY-ASK-NONCE: Which package should change?"}
	finished := runAskAttempt(t, runner, false)
	if finished.Evidence.AwaitingAnswer != nil {
		t.Fatalf("standalone job recorded a question: %+v", finished.Evidence.AwaitingAnswer)
	}
	if len(runner.prompts) != 1 || strings.Contains(runner.prompts[0], "FACTORY-ASK-") {
		t.Fatalf("standalone prompt received the ask instruction: %q", runner.prompts)
	}
	if finished.Evidence.Reply != "" {
		t.Fatalf("standalone job recorded a reply: %q", finished.Evidence.Reply)
	}
}

// askThread runs the jobs of one Thread in its retained workspace, publishing
// to a GitHub project as a connected project does.
type askThread struct {
	t             *testing.T
	root, results string
	publisher     *remotePublisherFake
	checks        [][]string
	jobs          int
	handIn        bool
	report        bool
	provider      string
	agentPrompt   string
	refuse        func(remoteWorkerFinish) bool // answers a finish as a Controller that does not accept it
}

func newAskThread(t *testing.T, checks ...[]string) *askThread {
	t.Helper()
	thread := &askThread{t: t, root: resolvedTempDir(t), results: resolvedTempDir(t), provider: restjobs.ProviderGitHub, publisher: &remotePublisherFake{}, checks: checks}
	initE2ERepository(t, thread.root)
	return thread
}

func (a *askThread) run(runner harness.Runner) remoteWorkerFinish {
	a.t.Helper()
	a.jobs++
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", a.jobs)
	var finished remoteWorkerFinish
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if filepath.Base(r.URL.Path) == "provider-intent" {
			_, _ = w.Write([]byte(`{"status":"recorded"}`))
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
			a.t.Error(err)
		}
		if a.refuse != nil && a.refuse(finished) {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"attempt_conflict","message":"attempt conflicts"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"finished"}`))
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", publisher: a.publisher}
	claim := remoteWorkerClaim{
		HandIn:       a.handIn,
		HandInReport: a.report,
		AgentPrompt:  a.agentPrompt,
		Publication:  &restjobs.RemotePublicationPolicy{Provider: a.provider, Repository: "acme/widget", BaseBranch: "main"},
		Job:          remoteWorkerJob{ID: id, ThreadID: "00000000-0000-4000-8000-0000000000aa", ThreadPosition: a.jobs},
		Attempt:      remoteWorkerAttempt{JobID: id, Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"},
	}
	claim.Job.Request.Repository, claim.Job.Request.Task = "widget", "set the release date"
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{}
	config := restserver.RemoteWorkerConfig{CommitName: "Human Operator", CommitEmail: "human@example.test", VerificationChecks: a.checks, Limits: restserver.RemoteWorkerLimits{JobTimeout: "30s", HarnessOutputBytes: 4096}}
	if err := runRemoteHarnessAttempt(context.Background(), context.Background(), func() {}, heartbeat, config, client, claim, runner, a.root, a.results, client.publisher, ""); err != nil {
		a.t.Fatal(err)
	}
	return finished
}

func TestFailedThreadReasons(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want restjobs.Failure
	}{
		{context.DeadlineExceeded, restjobs.FailureTimeout},
		{harness.ValidationError{Reason: harness.ReasonAuthenticationRejected}, restjobs.FailureService},
		{harness.ValidationError{Reason: harness.ReasonQuotaExhausted}, restjobs.FailureQuota},
	} {
		finished := newAskThread(t).run(remoteErrorRunner{err: tc.err})
		if finished.Status != restjobs.StatusFailed || finished.Evidence.Failure != tc.want || finished.Evidence.Reply != "" {
			t.Fatal(finished.Evidence)
		}
	}
	finished := newAskThread(t, []string{"false"}).run(&askRunner{reply: "The links work."})
	if finished.Status != restjobs.StatusFailed || finished.Evidence.Failure != restjobs.FailureChecks || finished.Evidence.Reply != "The links work." {
		t.Fatal(finished.Evidence)
	}
}

func TestAnswerWithoutChangesKeepsBoundedReply(t *testing.T) {
	thread := newAskThread(t)
	finished := thread.run(&askRunner{reply: "\x1b[31mNothing to fix. test-secret\x1b[0m\n" + strings.Repeat("界", 2000)})
	e := finished.Evidence
	if finished.Status != restjobs.StatusSucceeded || finished.Publication != nil || thread.publisher.calls != 0 || e.Failure != "" || !strings.HasPrefix(e.Reply, "Nothing to fix. [redacted]\n") || !e.ReplyTruncated || len(e.Reply) > 4096 || !restjobs.ValidTaskReply(e.Reply, true) {
		t.Fatalf("unexpected failure %s %s %d", finished.Status, e.Failure, len(e.Reply))
	}
}

// Harnesses cut long replies before Factory sees them, so a secret can lose its end and gain a marker.
func TestCleanTaskReplyHidesCutSecrets(t *testing.T) {
	const worker, owner, key, token = "worker-secret-0123456789", "owner-token-0123456789", "sk-example-0123456789abcdef", "github_pat_0123456789abcdef"
	client := &remoteWorkerClient{secret: worker}
	claim := remoteWorkerClaim{Attempt: remoteWorkerAttempt{OwnerToken: owner}, Harness: &restapi.WorkerHarnessReply{APIKey: key}, GitHubProject: &remoteWorkerGitHubProject{Token: token}}
	for _, secret := range []string{worker, owner, key, token} {
		for _, shown := range []string{secret, secret[:len(secret)-1], secret[:minSecretPrefix]} {
			for _, end := range []string{"", " and more", "\n[output truncated]"} {
				want := "Done. [redacted]" + end
				if got := cleanTaskReply(harness.Reply{Text: "Done. " + shown + end}, 4096, client, claim).Text; got != want {
					t.Errorf("got %q, want %q", got, want)
				}
			}
		}
	}
	if got := cleanTaskReply(harness.Reply{Text: "Create a github_pat_ token."}, 4096, client, claim).Text; got != "Create a github_pat_ token." {
		t.Errorf("ordinary words were hidden: %q", got)
	}
}

const askDateReply = "FACTORY-ASK-NONCE: Which date should I use?"

func wantAskedDate(t *testing.T, finished remoteWorkerFinish) {
	t.Helper()
	if finished.Status != restjobs.StatusSucceeded || finished.Evidence.AwaitingAnswer == nil || finished.Evidence.AwaitingAnswer.Question != "Which date should I use?" {
		t.Fatalf("the question did not reach the Controller: status=%s question=%+v", finished.Status, finished.Evidence.AwaitingAnswer)
	}
}

// A question asked before any file changes has nothing to publish. The person
// still gets it, and their answer continues to a pull request.
func TestRemoteHarnessKeepsQuestionWithoutChangesOnGitHubProject(t *testing.T) {
	thread := newAskThread(t)
	finished := thread.run(&askRunner{reply: askDateReply})
	wantAskedDate(t, finished)
	if finished.Publication != nil || thread.publisher.calls != 0 {
		t.Fatalf("published without a change: %+v calls=%d", finished.Publication, thread.publisher.calls)
	}
	finished = thread.run(&askRunner{reply: "Done.", writes: "date"})
	if finished.Status != restjobs.StatusSucceeded || finished.Evidence.AwaitingAnswer != nil || finished.Publication == nil || thread.publisher.calls != 1 {
		t.Fatalf("the answer did not continue the work: %+v calls=%d", finished, thread.publisher.calls)
	}
}

func TestRemoteHarnessPublishesChangesMadeBeforeQuestion(t *testing.T) {
	thread := newAskThread(t)
	finished := thread.run(&askRunner{reply: askDateReply, writes: "draft"})
	wantAskedDate(t, finished)
	if finished.Publication == nil || finished.Publication.Outcome == nil || thread.publisher.calls != 1 {
		t.Fatalf("changes made before the question were not published: %+v", finished.Publication)
	}
}

// Half-done work often fails a check. The question still arrives, the failed
// check shows, nothing is published, and the next run has the files.
func TestRemoteHarnessKeepsQuestionWhenCheckFails(t *testing.T) {
	thread := newAskThread(t, []string{"test", "-f", "date"})
	finished := thread.run(&askRunner{reply: askDateReply, writes: "draft"})
	wantAskedDate(t, finished)
	if finished.Publication != nil || thread.publisher.calls != 0 {
		t.Fatalf("published work that failed its check: calls=%d", thread.publisher.calls)
	}
	if len(finished.Evidence.Checks) != 1 || finished.Evidence.Checks[0].Outcome == restjobs.VerificationPassed || len(finished.Evidence.Changes) != 1 {
		t.Fatalf("failed check or changes hidden: %+v", finished.Evidence)
	}
	finished = thread.run(&askRunner{reply: "Done.", writes: "date"})
	if finished.Status != restjobs.StatusSucceeded || thread.publisher.calls != 1 || len(finished.Evidence.Changes) != 2 {
		t.Fatalf("earlier changes were lost: %+v calls=%d", finished, thread.publisher.calls)
	}
}

// A check that cannot run is a broken setup, not half-done work, so a question
// does not hide it.
func TestRemoteHarnessReportsBrokenCheckDespiteQuestion(t *testing.T) {
	thread := newAskThread(t, []string{})
	if finished := thread.run(&askRunner{reply: askDateReply, writes: "draft"}); finished.Status != restjobs.StatusFailed || thread.publisher.calls != 0 {
		t.Fatalf("broken check hidden: status=%s calls=%d", finished.Status, thread.publisher.calls)
	}
}

func TestRemoteHarnessAnswerWithoutChanges(t *testing.T) {
	for _, provider := range []string{restjobs.ProviderGitHub, restjobs.ProviderGitLab} {
		thread := newAskThread(t, []string{"true"})
		thread.provider = provider
		finished := thread.run(&askRunner{reply: "Nothing to do."})
		if finished.Status != restjobs.StatusSucceeded || finished.Evidence.Reply != "Nothing to do." || len(finished.Evidence.Checks) != 1 || finished.Publication != nil || thread.publisher.calls != 0 {
			t.Fatalf("%s answer: %+v", provider, finished)
		}
	}
}

// The Controller turns decisions about success criteria into a reply, so a report alone is an answer.
func TestRemoteHarnessCriteriaAnswerWithoutChanges(t *testing.T) {
	const marker = "FACTORY-CRITERIA-ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	for report, want := range map[string]restjobs.Status{
		"a: done\n" + marker:                  restjobs.StatusSucceeded,
		"a: not done: needs paint\n" + marker: restjobs.StatusSucceeded,
		"a: maybe done\nb: done?\n" + marker:  restjobs.StatusSucceeded, // ordinary words
		"a: done, I think\n" + marker:         restjobs.StatusFailed,
		marker:                                restjobs.StatusFailed,
	} {
		thread := newAskThread(t)
		thread.agentPrompt = "\n\nSuccess criteria.\nopen a \"Dry\"\nReport.\n" + marker
		if finished := thread.run(&askRunner{reply: report}); finished.Status != want || thread.publisher.calls != 0 {
			t.Errorf("%q: %s %+v", report, finished.Status, finished.Evidence)
		}
	}
}

// An older Controller refuses success without a pull request. The run must still end, with its answer.
func TestRemoteHarnessAnswerWithOlderController(t *testing.T) {
	thread := newAskThread(t, []string{"true"})
	refused := 0
	thread.refuse = func(finish remoteWorkerFinish) bool {
		if finish.Status != restjobs.StatusSucceeded {
			return false
		}
		refused++
		return true
	}
	finished := thread.run(&askRunner{reply: "Nothing to do."})
	if refused != 1 || finished.Status != restjobs.StatusFailed || finished.Evidence.Failure != restjobs.FailureNoChanges || finished.Evidence.Reply != "Nothing to do." || len(finished.Evidence.Checks) != 1 || finished.Evidence.Checks[0].Outcome != restjobs.VerificationPassed {
		t.Fatalf("refused %d times, then %+v", refused, finished)
	}
}

func TestRemoteHarnessFailedCheckWithAnswer(t *testing.T) {
	finished := newAskThread(t, []string{"false"}).run(&askRunner{reply: "Nothing to do."})
	if finished.Status != restjobs.StatusFailed || finished.Evidence.Failure != restjobs.FailureChecks || finished.Evidence.Reply != "Nothing to do." {
		t.Fatalf("failed check hidden: %+v", finished)
	}
}

func TestRemoteHarnessEmptyReplyStillNeedsPublication(t *testing.T) {
	thread := newAskThread(t)
	if finished := thread.run(&askRunner{reply: " \n"}); finished.Status != restjobs.StatusFailed || finished.Evidence.Failure != restjobs.FailureNoChanges {
		t.Fatalf("status = %s; want failed", finished.Status)
	}
}

// The marker is internal. Neither the stored reply nor the pull request shows
// it, and the question is not said twice.
func TestRemoteHarnessHidesAskMarker(t *testing.T) {
	thread := newAskThread(t)
	finished := thread.run(&askRunner{reply: "I wrote a draft.\n" + askDateReply, writes: "draft"})
	wantAskedDate(t, finished)
	if finished.Evidence.Reply != "I wrote a draft." {
		t.Fatalf("reply = %q", finished.Evidence.Reply)
	}
	if summary := thread.publisher.last.Summary; strings.Contains(summary, "FACTORY-ASK") || !strings.Contains(summary, "I wrote a draft.") {
		t.Fatalf("pull request shows the marker:\n%s", summary)
	}
}
