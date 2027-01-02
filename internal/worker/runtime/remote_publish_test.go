package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
	restserver "github.com/leehosanganson/factory/internal/server"

	restapi "github.com/leehosanganson/factory/internal/api"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/secretscan"
)

type remoteFileRunner struct{ suffix string }

func (r remoteFileRunner) Run(_ context.Context, task harness.Task) (harness.Reply, error) {
	return harness.Reply{Text: "changed" + r.suffix}, os.WriteFile(filepath.Join(task.WorkDir, "verified-result"), []byte("actual change"), 0600)
}

func TestRemoteHarnessPublishesOnlyAfterActualChecksAndIntent(t *testing.T) {
	for _, tc := range []struct{ checksPass, intentAcknowledged bool }{
		{false, true},
		{true, false},
		{true, true},
	} {
		t.Run(fmt.Sprintf("checks_pass=%t/intent_acknowledged=%t", tc.checksPass, tc.intentAcknowledged), func(t *testing.T) {
			testRemoteHarnessPublication(t, tc.checksPass, tc.intentAcknowledged, false, false)
		})
	}
}

func TestRemotePublishesAgentTextWithoutNotes(t *testing.T) {
	testRemoteHarnessPublication(t, true, true, true, false)
}

func TestAgentCriteriaPublication(t *testing.T) {
	for _, file := range []bool{true, false} {
		t.Run(fmt.Sprint(file), func(t *testing.T) { testRemoteHarnessPublication(t, true, true, file, true) })
	}
}

func testRemoteHarnessPublication(t *testing.T, checkPasses, intentAcknowledged, agentText, criteria bool) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	initE2ERepository(t, root)
	var operations []string
	var finished remoteWorkerFinish
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if filepath.Base(r.URL.Path) == "download" {
			var body struct{ Zip []byte }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if readDownloadZip(t, body.Zip)["change.bundle"] == "" {
				t.Error("expected a private bundle")
			}
			operations = append(operations, r.URL.Path)
			_, _ = w.Write([]byte(`{"status":"recorded"}`))
			return
		}
		operations = append(operations, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if filepath.Base(r.URL.Path) == "provider-intent" {
			if !intentAcknowledged {
				w.WriteHeader(http.StatusConflict)
				return
			}
			_, _ = w.Write([]byte(`{"status":"recorded"}`))
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
			t.Error(err)
		}
		_, _ = w.Write([]byte(`{"status":"finished"}`))
	}))
	defer server.Close()
	publisher := &remotePublisherFake{}
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", publisher: publisher}
	claim := remoteWorkerClaim{Publication: &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000002"}, Attempt: remoteWorkerAttempt{JobID: "00000000-0000-4000-8000-000000000002", Generation: 1, OwnerToken: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", WorkerID: "worker-a", BootID: "boot-a"}}
	claim.Job.Request.Repository = "widget"
	claim.Job.Request.Task = "add a verified result file"
	client.delivery.Store(true)
	if err := json.Unmarshal([]byte(`{"tracker":"github","source_repository":"acme/issues","issue_number":12}`), &claim.Job.Request.IssueProvenance); err != nil {
		t.Fatal(err)
	}
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{}
	config := restserver.RemoteWorkerConfig{CommitName: "Human Operator", CommitEmail: "human@example.test", VerificationChecks: [][]string{{"test", "-f", "verified-result"}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "60s", HarnessOutputBytes: 1024}}
	if !checkPasses {
		config.VerificationChecks = [][]string{{"test", "-f", "missing-result"}}
	}
	const marker = "FACTORY-CRITERIA-ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	suffix := "\na: done\n" + marker
	if agentText {
		// Without the marker, only the ID says that this is a report.
		suffix = "\n> a: done"
	}
	if criteria {
		suffix = strings.Replace(suffix, marker, "\x1b[32m"+marker+"\x1b[0m", 1)
		claim.AgentPrompt = "\n\nSuccess criteria.\nopen a \"Dry\"\nReport.\n" + marker
	}
	var runner harness.Runner = remoteFileRunner{suffix}
	if agentText {
		runner = runnerFunc(func(task harness.Task) error {
			if task.HandInDir == "" || !strings.Contains(task.Prompt, task.HandInDir+"/pull-request.md") || !strings.Contains(task.Prompt, "{number}") || strings.Contains(task.Prompt, "/notes/decision.md") {
				return errors.New("wrong prompt")
			}
			mustWrite(t, task.HandInDir+"/pull-request.md", "# fix(worker): verify #{number}\nResult test-secret"+suffix, 0600)
			mustWrite(t, task.HandInDir+"/other.md", "Ignored", 0600)
			return os.WriteFile(filepath.Join(task.WorkDir, "verified-result"), []byte("actual change"), 0600)
		})
	}
	err = runRemoteHarnessAttempt(context.Background(), context.Background(), func() {}, heartbeat, config, client, claim, runner, root, resolvedTempDir(t), client.publisher, "")

	if len(finished.Evidence.Changes) != 1 || finished.Evidence.Changes[0] != (restjobs.ChangedFile{Path: "verified-result", Added: 1, Preview: "@@ -0,0 +1 @@\n+actual change\n\\ No newline at end of file\n"}) || finished.Evidence.ChangesTruncated {
		t.Fatalf("finished evidence does not list verified-result: %+v", finished.Evidence)
	}
	if !checkPasses {
		if err != nil || publisher.calls != 0 || finished.Status != restjobs.StatusFailed || finished.Publication != nil || len(operations) != 2 || filepath.Base(operations[0]) != "download" || filepath.Base(operations[1]) != "finish" {
			t.Fatalf("failed checks permitted publication: %+v %+v %v calls=%d", operations, finished, err, publisher.calls)
		}
		return
	}
	if !intentAcknowledged {
		if err != nil || publisher.calls != 0 || finished.Status != restjobs.StatusFailed || len(operations) != 3 || filepath.Base(operations[0]) != "provider-intent" || filepath.Base(operations[1]) != "download" || filepath.Base(operations[2]) != "finish" {
			t.Fatalf("publication despite rejected intent: %+v %+v %v", operations, finished, err)
		}
		return
	}
	if err != nil || publisher.calls != 1 || finished.Status != restjobs.StatusSucceeded || finished.Publication == nil || finished.Publication.Outcome == nil {
		t.Fatalf("publication integration: %+v %v calls=%d", finished, err, publisher.calls)
	}
	if len(operations) != 2 || filepath.Base(operations[0]) != "provider-intent" || filepath.Base(operations[1]) != "finish" || finished.Evidence.Checks[0].Outcome != restjobs.VerificationPassed {
		t.Fatalf("wrong execution order/evidence: %+v %+v", operations, finished)
	}
	if agentText {
		got := publisher.last
		if strings.Contains(got.Summary, "a: done") == criteria || finished.HandIn != nil || got.Title != "fix(worker): verify" || !strings.Contains(got.Summary, "\n---\n\nResult ") || strings.Contains(got.Summary, "test-secret") || !strings.HasPrefix(got.Summary, "From issue acme/issues#12.") || !strings.Contains(got.Summary, "✅ `test -f verified-result` passed") {
			t.Errorf("unexpected publication: %q %q", got.Title, got.Summary)
		}
		return
	}
	want := "## Summary\n\nchanged\n\n## Task\n\n> add a verified result file\n\nFrom issue acme/issues#12.\n\n## What changed\n\nChanged 1 file: added 1 line to `verified-result`.\n\n## Checks\n\n- ✅ `test -f verified-result` passed\n\n---\n\nOpened by Factory job `" + claim.Job.ID + "`. An AI agent wrote this change. Review it before you merge."
	if !criteria {
		want = strings.Replace(want, "changed\n", "changed"+suffix+"\n", 1)
	}
	if got := publisher.last; got.Title != "Add a verified result file" || got.Summary != want {
		t.Fatalf("pull request does not describe the change: %q\n%s", got.Title, got.Summary)
	}
}

type remoteErrorRunner struct{ err error }

func (r remoteErrorRunner) Run(context.Context, harness.Task) (harness.Reply, error) {
	return harness.Reply{}, r.err
}

func TestRemoteHarnessCancellationDoesNotInvalidateReadiness(t *testing.T) {
	for _, canceled := range []bool{true, false} {
		t.Run(fmt.Sprintf("canceled=%t", canceled), func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			initE2ERepository(t, root)
			var reports int
			var finished remoteWorkerFinish
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/v1/worker/harness" {
					reports++
					_, _ = w.Write([]byte(`{}`))
					return
				}
				if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
					t.Error(err)
				}
				_, _ = w.Write([]byte(`{"status":"finished"}`))
			}))
			defer server.Close()
			client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
			claim := remoteWorkerClaim{Harness: &restapi.WorkerHarnessReply{}, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000002"}}
			claim.Job.Request.Repository = "widget"
			heartbeat := make(chan remoteHeartbeatResult, 1)
			heartbeat <- remoteHeartbeatResult{cancellationRequested: canceled}
			runErr := errors.New("provider failed")
			wantReports, wantStatus := 1, restjobs.StatusFailed
			if canceled {
				runErr = context.Canceled
				wantReports, wantStatus = 0, restjobs.StatusCanceled
			}
			config := restserver.RemoteWorkerConfig{Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 1024}}
			err = runRemoteHarnessAttempt(context.Background(), context.Background(), func() {}, heartbeat, config, client, claim, remoteErrorRunner{err: runErr}, root, resolvedTempDir(t), client.publisher, "")
			if err != nil || reports != wantReports || finished.Status != wantStatus {
				t.Fatalf("reports=%d finish=%+v err=%v", reports, finished, err)
			}
		})
	}
}

type remotePublisherFake struct {
	calls int
	err   error
	last  restprovider.PublishRequest
}

func (p *remotePublisherFake) Ping(context.Context) error { return nil }
func (p *remotePublisherFake) Publish(_ context.Context, request restprovider.PublishRequest) (restprovider.Outcome, error) {
	p.calls++
	p.last = request
	if p.err != nil {
		return restprovider.Outcome{}, p.err
	}
	return restprovider.Outcome{Provider: "github", Repository: request.Repository, Branch: request.Branch, Commit: request.Commit, Number: 7, URL: "https://github.com/acme/widget/pull/7", State: "open"}, nil
}

func TestDescriptionRefusal(t *testing.T) {
	policy := restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}
	claim := remoteWorkerClaim{Publication: &policy, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000002"}}
	p := &remotePublisherFake{err: restprovider.ReviewRefusal("description_permission")}
	commit := strings.Repeat("b", 40)
	res, err := publishRemoteChanges(t.Context(), p, claim, "/tmp/work", commit, restprovider.Change{JobID: claim.Job.ID}, func(context.Context, string) error { return nil })
	if res.Uncertain || res.NotSent || res.Outcome != nil || errors.Is(err, restprovider.ErrPushRefused) || refusalReason(err) != "description_permission" {
		t.Fatalf("lost edit refusal: %+v %v", res, err)
	}
	d := restjobs.DeliveryTask{JobID: claim.Job.ID, Commit: commit, Policy: policy, Text: []byte(fmt.Sprintf(`{"JobID":%q}`, claim.Job.ID))}
	if out, refused, reason := runDelivery(t.Context(), p, d, "/tmp/work"); out != nil || !refused || reason != "description_permission" {
		t.Fatalf("lost edit refusal on retry: %+v %v %v", out, refused, reason)
	}
}

func TestReviewRefusal(t *testing.T) {
	for code, want := range map[int]restjobs.Failure{403: restjobs.FailureReviewPermission, 502: restjobs.FailureReviewLookup, 200: restjobs.FailureReviewClosed} {
		client := &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			fmt.Fprint(w, `{"state":"closed","message":"sensitive"}`)
		})}}
		p := restprovider.NewGitHubPublisher("fake", client, func(context.Context, string, string, string) error { t.Fatal("push"); return nil })
		policy := restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main", Branch: "factory/job/00000000-0000-4000-8000-000000000001", PullNumber: 7, PreviousCommit: strings.Repeat("a", 40)}
		claim := remoteWorkerClaim{Publication: &policy, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000002"}}
		res, err := publishRemoteChanges(t.Context(), p, claim, "/tmp/work", strings.Repeat("b", 40), restprovider.Change{JobID: claim.Job.ID, Task: "fix"}, func(context.Context, string) error { return nil })
		if res.Uncertain || !errors.Is(err, restprovider.ErrPushRefused) || refusalReason(err) != want || strings.Contains(err.Error(), "sensitive") {
			t.Errorf("%d: uncertain=%t %v", code, res.Uncertain, err)
		}
	}
}

func TestRemoteCorrectionAndRetryUseOriginalBranch(t *testing.T) {
	policy := restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main", Branch: "factory/job/00000000-0000-4000-8000-000000000001", PullNumber: 7, PreviousCommit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	claim := remoteWorkerClaim{Publication: &policy, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000002"}}
	publisher := &remotePublisherFake{}
	const commit = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	change := restprovider.Change{JobID: claim.Job.ID, Task: "fix the widget", ReviewHead: strings.Repeat("c", 40)}
	result, err := publishRemoteChanges(t.Context(), publisher, claim, "/worktree", commit, change, func(context.Context, string) error { return nil })
	if err != nil || result.Outcome == nil || result.Outcome.Branch != policy.Branch || publisher.last.PullNumber != 7 || publisher.last.PreviousCommit != change.ReviewHead {
		t.Fatalf("publish: %+v %v", result, err)
	}
	first := publisher.last
	body, _ := json.Marshal(change)
	out, _, _ := runDelivery(t.Context(), publisher, restjobs.DeliveryTask{Policy: policy, JobID: claim.Job.ID, Commit: commit, Text: body}, "/worktree")
	if out == nil || publisher.last != first {
		t.Fatal("retry changed publication target")
	}
}

func TestLostHeldCorrectionAfterHumanCommit(t *testing.T) {
	policy := restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main", Branch: "factory/job/00000000-0000-4000-8000-000000000001", PullNumber: 7, PreviousCommit: strings.Repeat("a", 40)}
	claim := remoteWorkerClaim{Publication: &policy, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000002"}}
	change := restprovider.Change{JobID: claim.Job.ID, ReviewHead: strings.Repeat("b", 40), ReviewBase: strings.Repeat("d", 40), Task: "private description"}
	worktree := filepath.Join(t.TempDir(), "worktree")
	c := &remoteWorkerClient{}
	c.secretCheck.Store(true)
	commit := strings.Repeat("c", 40)
	result, err := c.holdChanges(t.Context(), claim, worktree, commit, change, secretscan.Incomplete())
	if result == nil || result.Held == nil {
		t.Fatalf("missing hold: %v", err)
	}
	text, _ := json.Marshal(result.Held)
	d := restjobs.DeliveryTask{Policy: policy, JobID: change.JobID, Commit: commit, Text: text, Allowed: true}
	path := heldDescription(d, worktree)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if restored, ok := restoreDescription(&d, path); !ok || restored.Task != "" || restored.ReviewBase != change.ReviewBase {
		t.Fatal("expected plain fallback")
	}
	head, base, pushes := change.ReviewHead, change.ReviewBase, 0
	client := &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected %s", r.Method)
		}
		fmt.Fprintf(w, `{"number":7,"state":"open","html_url":"https://github.com/acme/widget/pull/7","head":{"ref":%q,"sha":%q,"repo":{"full_name":"acme/widget"}},"base":{"ref":"main","sha":%q,"repo":{"full_name":"acme/widget"}}}`, policy.Branch, head, base)
	})}}
	p := restprovider.NewGitHubPublisher("fake", client, func(context.Context, string, string, string) error {
		pushes++
		head = commit
		return nil
	})
	if out, _, failure := runDelivery(t.Context(), p, d, worktree); out == nil || pushes != 1 {
		t.Fatalf("unchanged human commit refused: %s", failure)
	}
	head, base = change.ReviewHead, strings.Repeat("e", 40)
	if out, _, failure := runDelivery(t.Context(), p, d, worktree); out != nil || pushes != 1 || failure != restjobs.FailureReviewMoved {
		t.Fatalf("moved project: pushes=%d failure=%s", pushes, failure)
	}
	head, base = strings.Repeat("d", 40), change.ReviewBase
	if out, _, failure := runDelivery(t.Context(), p, d, worktree); out != nil || pushes != 1 || failure != restjobs.FailureReviewChanged {
		t.Fatalf("moved branch: pushes=%d failure=%s", pushes, failure)
	}
}

func TestRemotePublicationRequiresIntentAcknowledgement(t *testing.T) {
	publisher := &remotePublisherFake{}
	policy := restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}
	claim := remoteWorkerClaim{Publication: &policy, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000002"}}
	result, err := publishRemoteChanges(context.Background(), publisher, claim, "/worktree", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", restprovider.Change{JobID: claim.Job.ID, Task: "add a widget"}, func(context.Context, string) error { return errors.New("intent unavailable") })
	if err == nil || publisher.calls != 0 || result.Uncertain || result.Outcome != nil {
		t.Fatalf("publication before intent: %+v %v calls=%d", result, err, publisher.calls)
	}
}

func TestRemotePublicationStoppedDuringIntentSaysSo(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	publisher := &remotePublisherFake{}
	claim := remoteWorkerClaim{Publication: &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000002"}}
	result, err := publishRemoteChanges(ctx, publisher, claim, "/worktree", strings.Repeat("a", 40), restprovider.Change{JobID: claim.Job.ID, Task: "add a widget"}, func(context.Context, string) error {
		cancel()
		return errors.New("request canceled")
	})
	if !errors.Is(err, context.Canceled) || publisher.calls != 0 || result.Uncertain || result.Outcome != nil {
		t.Fatalf("stop during intent: %+v %v calls=%d", result, err, publisher.calls)
	}
}

func TestCountedPublisherStoppedBeforeSendingCountsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inner, saved := &remotePublisherFake{}, "before"
	sender := countedPublisher{inner, func(commit string) error { saved = commit; cancel(); return nil }, func() (string, error) { return saved, nil }}
	if _, err := sender.Publish(ctx, restprovider.PublishRequest{Commit: "new"}); !errors.Is(err, context.Canceled) || inner.calls != 0 || saved != "before" {
		t.Fatalf("err %v calls %d saved %s", err, inner.calls, saved)
	}
}

func TestRemotePublicationReportsMatchingConfirmedOutcome(t *testing.T) {
	publisher := &remotePublisherFake{}
	policy := restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}
	claim := remoteWorkerClaim{Publication: &policy, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000002"}}
	acknowledged := false
	result, err := publishRemoteChanges(context.Background(), publisher, claim, "/worktree", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", restprovider.Change{JobID: claim.Job.ID, Task: "add a widget"}, func(context.Context, string) error { acknowledged = true; return nil })
	if err != nil || !acknowledged || publisher.calls != 1 || result.Uncertain || result.Outcome == nil || result.Outcome.Number != 7 {
		t.Fatalf("confirmed outcome missing: %+v %v", result, err)
	}
}

func TestRemotePublicationCancellationAfterIntentDidNotSend(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	publisher := &remotePublisherFake{}
	claim := remoteWorkerClaim{Publication: &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000002"}}
	result, err := publishRemoteChanges(ctx, publisher, claim, "/worktree", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", restprovider.Change{JobID: claim.Job.ID, Task: "add a widget"}, func(context.Context, string) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || publisher.calls != 0 || !result.NotSent || result.Uncertain || result.Outcome != nil {
		t.Fatalf("unused intent on cancellation: result=%+v err=%v calls=%d", result, err, publisher.calls)
	}
}

func TestRemotePublicationNeverRetriesAmbiguousWrite(t *testing.T) {
	publisher := &remotePublisherFake{err: errors.New("provider failed after possible push")}
	policy := restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}
	claim := remoteWorkerClaim{Publication: &policy, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000002"}}
	result, err := publishRemoteChanges(context.Background(), publisher, claim, "/worktree", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", restprovider.Change{JobID: claim.Job.ID, Task: "add a widget"}, func(context.Context, string) error { return nil })
	if err == nil || publisher.calls != 1 || !result.Uncertain || result.Outcome != nil {
		t.Fatalf("ambiguous write lost: %+v %v calls=%d", result, err, publisher.calls)
	}
}

// resolvedTempDir avoids symlinked ancestors such as macOS /var -> /private/var,
// which workspace state directories reject.
func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
