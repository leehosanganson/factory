package restapi

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/server"
)

const mergeToken = "ghp-merge-secret-token"

// fakeGitHub answers the pull request, review and merge calls for example/widget#21.
type fakeGitHub struct {
	number     int
	branch     string
	onRead     func()
	checks     string
	required   string // one more required check
	runs       string // the whole list of check runs; SHA stands for the head
	log        string // the log of every GitHub Actions job, where JOB stands for its number; empty refuses the permission
	onLog      func()
	checkReads int
	head       string
	base       string
	baseSHA    string
	comparison string
	mu         sync.Mutex
	closed     bool
	merged     bool
	mergedAt   *time.Time
	review     string // APPROVED, CHANGES_REQUESTED or empty for no review
	refuse     int    // status for the merge PUT; zero merges
	message    string // message sent with a refusal
	dropFirst  bool   // merge, then answer the first PUT with 502
	shas       []string
	puts       atomic.Int32
	reached    chan struct{} // closed when a PUT arrives, if set
	hold       chan struct{} // a PUT waits for this, if set
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == "/repos/example/widget/branches/main":
		contexts := []string{"tests"}
		if f.required != "" {
			contexts = append(contexts, f.required)
		}
		list, _ := json.Marshal(contexts)
		fmt.Fprintf(w, `{"protected":true,"protection":{"required_status_checks":{"contexts":%s}}}`, list)
	case r.URL.Path == "/repos/example/widget/rules/branches/main":
		fmt.Fprint(w, "[]")
	case r.URL.Path == "/repos/example/widget/commits/"+f.head+"/status":
		fmt.Fprintf(w, `{"sha":%q,"statuses":[]}`, f.head)
	case r.URL.Path == "/repos/example/widget/commits/"+f.head+"/check-runs":
		f.checkReads++
		if f.checks == "permission" {
			w.WriteHeader(403)
			fmt.Fprint(w, `{"message":"Resource not accessible by integration"}`)
			return
		}
		if f.checks == "offline" {
			w.WriteHeader(503)
			return
		}
		if f.checks == "missing" {
			fmt.Fprint(w, `{"check_runs":[]}`)
			return
		}
		if f.checks == "runs" {
			fmt.Fprintf(w, `{"check_runs":[%s]}`, strings.ReplaceAll(f.runs, "SHA", f.head))
			return
		}
		fmt.Fprintf(w, `{"check_runs":[{"name":"tests","head_sha":%q,"status":"completed","conclusion":%q}]}`, f.head, f.checks)
	case strings.HasPrefix(r.URL.Path, "/repos/example/widget/actions/jobs/"):
		if f.log == "" {
			w.WriteHeader(403)
			fmt.Fprint(w, `{"message":"Resource not accessible by integration"}`)
			return
		}
		http.Redirect(w, r, "http://"+r.Host+"/signed-log?job="+strings.Split(r.URL.Path, "/")[6], http.StatusFound)
	case r.URL.Path == "/signed-log":
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(400) // The file store must not see the token.
			return
		}
		if f.onLog != nil {
			f.onLog()
		}
		fmt.Fprint(w, strings.ReplaceAll(f.log, "JOB", r.URL.Query().Get("job")))
	case r.Method == http.MethodGet && r.URL.Path == "/repos/example/widget/pulls/21":
		if f.onRead != nil {
			f.onRead()
		}
		number := f.number
		if number == 0 {
			number = 21
		}
		branch := f.branch
		if branch == "" {
			branch = "factory/branch"
		}
		state := "open"
		if f.closed {
			state = "closed"
		}
		at, _ := json.Marshal(f.mergedAt)
		fmt.Fprintf(w, `{"number":%d,"state":%q,"merged":%t,"merged_at":%s,"merged_by":{"login":"hosting-login"},"merge_commit_sha":"feedbeef","mergeable":true,"mergeable_state":"clean","base":{"repo":{"full_name":"example/widget"},"ref":%q,"sha":%q},"head":{"repo":{"full_name":"example/widget"},"ref":%q,"sha":%q}}`, number, state, f.merged, at, f.base, f.baseSHA, branch, f.head)
	case r.Method == http.MethodGet && r.URL.Path == "/repos/example/widget/compare/"+f.baseSHA+"..."+f.head:
		fmt.Fprint(w, f.comparison)
	case r.URL.Path == "/repos/example/widget/compare/"+f.head+"..."+f.baseSHA:
		fmt.Fprint(w, `{"files":[{"status":"modified","filename":"map.ts"}]}`)
	case r.Method == http.MethodGet && r.URL.Path == "/repos/example/widget/pulls/21/reviews":
		if f.review == "" {
			fmt.Fprint(w, `[]`)
			return
		}
		fmt.Fprintf(w, `[{"state":%q,"user":{"login":"Ada"},"submitted_at":"2026-01-02T11:00:00Z"}]`, f.review)
	case r.Method == http.MethodPut && r.URL.Path == "/repos/example/widget/pulls/21/merge":
		f.puts.Add(1)
		var body struct {
			SHA string `json:"sha"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.shas = append(f.shas, body.SHA)
		if f.reached != nil {
			close(f.reached)
			f.reached = nil
		}
		if f.hold != nil {
			hold := f.hold
			f.mu.Unlock()
			<-hold
			f.mu.Lock()
		}
		if f.refuse != 0 {
			w.WriteHeader(f.refuse)
			fmt.Fprintf(w, `{"message":%q}`, f.message)
			return
		}
		f.merged = true
		if f.dropFirst {
			f.dropFirst = false
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, `{"merged":true,"sha":"feedbeef"}`)
	default:
		http.Error(w, "unexpected", http.StatusTeapot)
	}
}

type mergeFixture struct {
	manager  *restjobs.LocalManager
	handler  *Handler
	github   *fakeGitHub
	server   *httptest.Server
	threadID string
}

func currentGitHubReview(head string) *fakeGitHub {
	return &fakeGitHub{base: "main", baseSHA: strings.Repeat("b", 40), head: head, comparison: `{"behind_by":0}`}
}

func newMergeFixture(t *testing.T, outcome restjobs.ProviderOutcome, status restjobs.Status) *mergeFixture {
	t.Helper()
	manager := newTestManager(t, managerConfig(4, 16, 8))
	created, _, err := manager.AdmitThreadAs("merge-thread", "alice", restjobs.Request{Repository: "widget", Task: "Ship title\nship it"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttemptForWorker("worker", "boot")
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.RecordProviderOutcomeForAttempt(claim.Attempt, outcome); err != nil {
		t.Fatal(err)
	}
	if err := manager.FinishAttempt(claim.Attempt, status); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AssignThreadOwnerAs(created.Thread.ID, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	fake := currentGitHubReview(outcome.Commit)
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	handler := newTestHandler(t, manager, nil)
	handler.config.DashboardOperatorID = "ops"
	handler.recordSandboxedLocked("worker", true, false, nil)
	handler.recordOfferLocked("worker", []restjobs.HarnessSelection{{}}, []string{"widget"})
	handler.keepWorkerLocked("worker", func(w *workerIsolation) { w.updatePR = true })
	handler.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(srv.URL, mergeToken, srv.Client(), nil)
	return &mergeFixture{manager: manager, handler: handler, github: fake, server: srv, threadID: created.Thread.ID}
}

func githubOutcome(commit string) restjobs.ProviderOutcome {
	return restjobs.ProviderOutcome{Provider: "github", Repository: "example/widget", Number: 21, URL: teammateLink, Branch: "factory/branch", Commit: commit, State: "open"}
}

func newGitHubMergeFixture(t *testing.T) *mergeFixture {
	return newMergeFixture(t, githubOutcome("abc1234"), restjobs.StatusSucceeded)
}

// merge posts an approval as an API principal, or through the dashboard for
// the dashboard operator ("ops") and dashboard submitters (dashboard=true).
func (f *mergeFixture) merge(t *testing.T, principal restserver.Principal, dashboard bool) *httptest.ResponseRecorder {
	t.Helper()
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/threads/"+f.threadID+"/merge", nil)
	switch {
	case dashboard && principal.Role == "operator":
		f.handler.ServeAsDashboardOperator(res, req)
	case dashboard:
		f.handler.ServeAsDashboardSubmitter(res, req, principal)
	default:
		f.handler.serveHTTP(res, req, &principal)
	}
	if strings.Contains(res.Body.String(), mergeToken) {
		t.Fatalf("response exposes the token: %s", res.Body.String())
	}
	return res
}

func (f *mergeFixture) mergeEntries(t *testing.T) []restjobs.ThreadEntry {
	t.Helper()
	comments, err := f.manager.ThreadComments(context.Background(), f.threadID)
	if err != nil {
		t.Fatal(err)
	}
	var entries []restjobs.ThreadEntry
	for _, entry := range comments {
		if strings.HasPrefix(entry.Body, "Merged pull request #21") {
			entries = append(entries, entry)
		}
	}
	return entries
}

func wantMergeError(t *testing.T, res *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var body struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if res.Code != status || json.Unmarshal(res.Body.Bytes(), &body) != nil || body.Error.Code != code || body.Error.Message == "" {
		t.Fatalf("got %d %s, want %d %s", res.Code, res.Body.String(), status, code)
	}
}

var (
	alice   = restserver.Principal{ID: "alice", Role: "submitter"}
	bob     = restserver.Principal{ID: "bob", Role: "submitter"}
	mallory = restserver.Principal{ID: "mallory", Role: "submitter"}
	ops     = restserver.Principal{ID: "ops", Role: "operator"}
)

func (f *mergeFixture) followUp(t *testing.T, key string) restjobs.AttemptHandle {
	t.Helper()
	if _, _, _, err := f.manager.AdmitThreadJobAs(f.threadID, key, "alice", restjobs.Request{Repository: "widget", Task: "Why?"}); err != nil {
		t.Fatal(err)
	}
	claim, err := f.manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	return claim.Attempt
}

func (f *mergeFixture) finish(t *testing.T, attempt restjobs.AttemptHandle, status restjobs.Status, evidence restjobs.VerificationEvidence) {
	t.Helper()
	if err := f.manager.RecordVerificationEvidenceForAttempt(attempt, evidence); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.FinishAttempt(attempt, status); err != nil {
		t.Fatal(err)
	}
}

func (f *mergeFixture) wantOffer(t *testing.T, want bool) {
	t.Helper()
	path := "/v1/threads/" + f.threadID
	operator := httptest.NewRecorder()
	f.handler.ServeAsDashboardOperator(operator, httptest.NewRequest(http.MethodGet, path, nil))
	for name, res := range map[string]*httptest.ResponseRecorder{
		"submitter": teammateGet(t, f.handler, path, alice), "owner": teammateGet(t, f.handler, path, bob),
		"operator": operator, "teammate": teammateGet(t, f.handler, path, mallory),
	} {
		body := res.Body.String()
		if res.Code != 200 || strings.Contains(body, `"can_merge":true`) != (want && name != "teammate") || strings.Contains(body, `"can_accept":true`) {
			t.Fatalf("%s: want offer %t: %d %s", name, want, res.Code, body)
		}
		if name != "submitter" && strings.Contains(body, "ship it") || name == "teammate" && strings.Contains(body, `"review":`) || name == "operator" && !want && strings.Contains(body, `"pull_request":`) {
			t.Fatalf("%s sees private details: %s", name, body)
		}
	}
}

func TestReviewExplicitUpdate(t *testing.T) {
	head := strings.Repeat("a", 40)
	f := newMergeFixture(t, githubOutcome(head), restjobs.StatusSucceeded)
	f.github.baseSHA, f.github.head, f.github.comparison = strings.Repeat("b", 40), head, `{"behind_by":1,"files":[{"status":"modified","filename":"map.ts"}]}`
	path := "/v1/threads/" + f.threadID
	for _, user := range []restserver.Principal{alice, bob} {
		res := teammateGet(t, f.handler, path, user)
		if !strings.Contains(res.Body.String(), `"update":true`) || strings.Contains(res.Body.String(), `"can_merge":true`) {
			t.Fatal("missing Update", res.Body.String())
		}
	}
	snapshot, err := f.manager.GetThread(f.threadID)
	if err != nil || len(snapshot.Jobs) != 1 {
		t.Fatal("started on open", err)
	}
	id := snapshot.Jobs[0].ID
	key := "update-" + id
	press := func(user restserver.Principal, want int) {
		req := httptest.NewRequest(http.MethodPost, path+"/jobs", strings.NewReader(fmt.Sprintf(`{"repository":"widget","task":"Update","update_of":%q}`, id)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		res := httptest.NewRecorder()
		f.handler.ServeAsDashboardSubmitter(res, req, user)
		if res.Code != want {
			t.Fatalf("got %d, want %d: %s", res.Code, want, res.Body.String())
		}
	}
	press(alice, 202)
	press(alice, 202)
	press(bob, 409)
	snapshot, err = f.manager.GetThread(f.threadID)
	if err != nil || len(snapshot.Jobs) != 2 || snapshot.Jobs[1].Request.UpdateOf != id {
		t.Fatal("expected one update", err)
	}
	claim, err := f.manager.ClaimNextAttemptForWorker("worker", "boot")
	if err != nil {
		t.Fatal(err)
	}
	f.finish(t, claim.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{})
	if !strings.Contains(teammateGet(t, f.handler, path, alice).Body.String(), `"update":true`) {
		t.Error("lost Update after failure")
	}
	key = "update-" + claim.Job.ID
	press(alice, 202)
	press(bob, 409)
	snapshot, err = f.manager.GetThread(f.threadID)
	if err != nil || len(snapshot.Jobs) != 3 || snapshot.Jobs[2].Request.UpdateOf != id {
		t.Fatal("wrong retry", err)
	}
	claim, err = f.manager.ClaimNextAttemptForWorker("worker", "boot")
	if err != nil {
		t.Fatal(err)
	}
	f.finish(t, claim.Attempt, restjobs.StatusCanceled, restjobs.VerificationEvidence{})
	if !strings.Contains(teammateGet(t, f.handler, path, alice).Body.String(), `"update":true`) {
		t.Fatal("lost Update after stop")
	}
	key = "update-" + claim.Job.ID
	press(alice, 202)
}

func TestApproveAfterUpdate(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    restjobs.Status
		evidence  restjobs.VerificationEvidence
		published bool
	}{
		{"merged", restjobs.StatusSucceeded, changed("file.txt"), true},
		{"already current", restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Already current"}, false},
		{"conflict", restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Could not resolve conflict"}, false},
		{"failed", restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureChecks}, false},
		{"stopped", restjobs.StatusCanceled, restjobs.VerificationEvidence{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			head := strings.Repeat("a", 40)
			f := newMergeFixture(t, githubOutcome(head), restjobs.StatusSucceeded)
			s, err := f.manager.GetThread(f.threadID)
			if err != nil {
				t.Fatal(err)
			}
			_, _, _, err = f.manager.AdmitThreadJobAs(f.threadID, "update", "alice", restjobs.Request{Repository: "widget", Task: "Update", UpdateOf: s.Jobs[0].ID})
			if err != nil {
				t.Fatal(err)
			}
			claim, err := f.manager.ClaimNextAttemptForWorker("worker", "boot")
			if err != nil {
				t.Fatal(err)
			}
			if tc.published {
				head = strings.Repeat("b", 40)
				if err := f.manager.RecordProviderOutcomeForAttempt(claim.Attempt, githubOutcome(head)); err != nil {
					t.Fatal(err)
				}
			}
			f.finish(t, claim.Attempt, tc.status, tc.evidence)
			f.github.head = strings.Repeat("c", 40)
			wantMergeError(t, f.merge(t, alice, true), 409, "branch_changed")
			s, err = f.manager.GetThread(f.threadID)
			if err != nil || s.Thread.CompletedAt != nil || f.github.puts.Load() != 0 {
				t.Fatal("unreviewed head accepted", err)
			}
			f.github.head = head
			res := f.merge(t, alice, true)
			s, err = f.manager.GetThread(f.threadID)
			if res.Code != 200 || err != nil || s.Thread.CompletedAt == nil || f.github.puts.Load() != 1 || f.github.shas[0] != head {
				t.Fatalf("expected one pinned merge and closed ticket: %d %s %v", res.Code, res.Body.String(), err)
			}
		})
	}
}

var reviewFailures = []restjobs.Failure{
	restjobs.FailureDescriptionPermission, restjobs.FailureDescriptionMissing, restjobs.FailureDescriptionInvalid,
	restjobs.FailureAlreadyClosed, restjobs.FailureAlreadyMerged,
	restjobs.FailureReviewClosed, restjobs.FailureReviewMerged,
	restjobs.FailureReviewMoved, restjobs.FailureReviewChanged,
	restjobs.FailureReviewLookup, restjobs.FailureReviewPermission, restjobs.FailureReviewHistory,
	restjobs.FailureReviewLocal, restjobs.FailureReviewFetch, restjobs.FailureUpdateWorker,
	restjobs.FailureNoChanges, restjobs.FailureTimeout, restjobs.FailureChecks,
	restjobs.FailureStart, restjobs.FailureService, restjobs.FailureQuota, restjobs.FailureSave, restjobs.FailurePublish,
	restjobs.FailureSecret, restjobs.FailurePushRefused, restjobs.FailureWorkflowPermission, restjobs.FailureWorkspace,
	restjobs.FailureWorker, restjobs.FailureSandbox, restjobs.FailureAccess, restjobs.FailureUnknown,
	restjobs.FailureFetchTimeout, restjobs.FailureCheckoutTimeout, restjobs.FailureFreshSpace, restjobs.FailureNotFound, restjobs.FailureNoFiles, restjobs.FailureTicketIdentity,
}

func TestReviewFailedUpdate(t *testing.T) {
	for _, failure := range reviewFailures {
		t.Run(string(failure), func(t *testing.T) {
			head := strings.Repeat("a", 40)
			f := newMergeFixture(t, githubOutcome(head), restjobs.StatusSucceeded)
			snapshot, err := f.manager.GetThread(f.threadID)
			if err != nil {
				t.Fatal(err)
			}
			id := snapshot.Jobs[0].ID
			_, _, _, err = f.manager.AdmitThreadJobAs(f.threadID, "update", "alice", restjobs.Request{Repository: "widget", Task: "Update", UpdateOf: id})
			if err != nil {
				t.Fatal(err)
			}
			claim, err := f.manager.ClaimNextAttemptForWorker("worker", "boot")
			if err != nil {
				t.Fatal(err)
			}
			f.finish(t, claim.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: failure})
			switch failure {
			case restjobs.FailureAlreadyClosed, restjobs.FailureReviewClosed:
				f.github.closed = true
			case restjobs.FailureAlreadyMerged, restjobs.FailureReviewMerged:
				f.github.merged = true
			case restjobs.FailureDescriptionPermission, restjobs.FailureDescriptionMissing, restjobs.FailureDescriptionInvalid,
				restjobs.FailureReviewChanged, restjobs.FailureReviewHistory:
				f.github.head = strings.Repeat("c", 40)
			case restjobs.FailureReviewMoved:
				f.github.baseSHA = strings.Repeat("d", 40)
				f.github.comparison = `{"behind_by":1,"files":[{"status":"modified","filename":"map.ts"}]}`
			}
			if f.github.closed || f.github.merged {
				f.github.head = strings.Repeat("c", 40)
			}
			res := teammateGet(t, f.handler, "/v1/threads/"+f.threadID, alice)
			var detail struct {
				Jobs []submitterDashboardJobResponse
			}
			if err := json.Unmarshal(res.Body.Bytes(), &detail); err != nil || len(detail.Jobs) != 2 || detail.Jobs[0].ID != id {
				t.Fatal("missing original result", err)
			}
			pr := detail.Jobs[0].PullRequest
			if pr == nil || pr.Commit != head || pr.Number != 21 || pr.Review == nil {
				t.Fatalf("lost review: %+v", pr)
			}
			switch {
			case f.github.closed || f.github.merged:
				if pr.Update || pr.CanMerge || (pr.Review.State != "closed" && pr.Review.State != "merged") {
					t.Fatalf("expected final review: %+v", pr)
				}
			case failure.DescriptionRefused():
				if pr.Update || pr.CanMerge {
					t.Fatalf("retry the description, not the merge: %+v", pr)
				}
			case f.github.head != head:
				wantMergeError(t, f.merge(t, alice, true), 409, "branch_changed")
				if pr.Update || pr.CanMerge || f.github.puts.Load() != 0 {
					t.Fatalf("unseen commit without overlap must not offer Update or approval: %+v", pr)
				}
			case failure == restjobs.FailureReviewMoved:
				if !pr.Update || pr.CanMerge {
					t.Fatalf("expected retry: %+v", pr)
				}
			default:
				if !pr.CanMerge || pr.Update {
					t.Fatalf("expected approval for unchanged result: %+v", pr)
				}
			}
		})
	}
}

func TestReviewActions(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.github.comparison = `{"behind_by":1,"files":[{"status":"modified","filename":"map.ts"}]}`
	original, err := f.manager.GetThread(f.threadID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		state  restjobs.ThreadState
		kind   string
		status restjobs.Status
		want   string
	}{
		{"todo", "none", "", ""}, {"queued", "correction", "queued", ""}, {"working", "update", "running", ""},
		{"needs_you", "question", "succeeded", ""}, {"done", "published", "succeeded", ""},
		{"review", "published", "succeeded", "update"}, {"review", "local", "succeeded", "approve"},
		{"review", "gitlab", "succeeded", ""}, {"review", "answer", "succeeded", "accept"},
		{"review", "update", "succeeded", "approve"}, {"review", "files", "succeeded", "accept"},
		{"failed", "correction", "failed", "approve"}, {"stopped", "correction", "canceled", "approve"},
		{"failed", "update", "failed", "update"}, {"stopped", "update", "canceled", "update"},
	} {
		reasons := []restjobs.Failure{""}
		if tc.status == restjobs.StatusFailed {
			reasons = append(reasons, reviewFailures...)
		}
		for _, reason := range reasons {
			t.Run(string(tc.state)+"/"+tc.kind+"/"+string(reason), func(t *testing.T) {
				s := original
				result := original.Jobs[0]
				s.Jobs = []restjobs.Snapshot{result}
				want := tc.want
				switch tc.kind {
				case "none":
					s.Jobs = nil
				case "published":
					if tc.state == restjobs.ThreadStateDone {
						now := time.Now()
						s.Thread.CompletedAt = &now
					}
				case "local":
					s.Jobs[0].Worker = nil
				case "gitlab":
					provider := *result.Provider
					provider.Provider = restjobs.ProviderGitLab
					s.Jobs[0].Provider = &provider
				default:
					next := result
					next.ID, next.Status, next.Provider = "later", tc.status, nil
					next.Verification = &restjobs.VerificationEvidence{Failure: reason}
					switch tc.kind {
					case "question":
						next.Verification.AwaitingAnswer = &restjobs.AwaitingAnswer{Question: "What next?"}
					case "answer":
						next.Verification.Reply = "Done"
					case "files":
						evidence := changed("file.txt")
						next.Verification = &evidence
					case "update":
						next.Request.UpdateOf = result.ID
						if tc.status == restjobs.StatusSucceeded {
							next.Verification.Reply = "Already current"
						}
						if reason.DescriptionRefused() {
							want = "approve"
						}
					}
					s.Jobs = append(s.Jobs, next)
				}
				s.Thread.Status = restjobs.DeriveThreadStatus(s.Jobs, nil)
				if state := restjobs.DeriveThreadState(restjobs.SummarizeThread(s)); state != tc.state {
					t.Fatalf("state = %s", state)
				}
				rows, err := json.Marshal(f.handler.projectThreadJobs(t.Context(), s, alice))
				if err != nil {
					t.Fatal(err)
				}
				for field, action := range map[string]string{"can_merge": "approve", "update": "update", "can_accept": "accept"} {
					if strings.Contains(string(rows), `"`+field+`":true`) != (want == action) {
						t.Fatalf("want %q, got %s", want, rows)
					}
				}
			})
		}
	}
}

func TestMergeReviewUnrelated(t *testing.T) {
	head := strings.Repeat("a", 40)
	f := newMergeFixture(t, githubOutcome(head), restjobs.StatusSucceeded)
	f.github.baseSHA, f.github.head, f.github.comparison = strings.Repeat("b", 40), head, `{"behind_by":1,"files":[{"status":"modified","filename":"other.ts"}]}`
	if res := f.merge(t, alice, true); res.Code != 200 || f.github.puts.Load() != 1 || f.github.shas[0] != head {
		t.Fatal(res.Code, res.Body.String())
	}
}

func TestMergeReviewInputs(t *testing.T) {
	for _, input := range []string{"base", "head", "comparison", "status"} {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/late=%v", input, late), func(t *testing.T) {
				f := newMergeFixture(t, githubOutcome(strings.Repeat("a", 40)), restjobs.StatusSucceeded)
				omit := func() {
					switch input {
					case "base":
						f.github.baseSHA = ""
					case "head":
						f.github.head = ""
					case "comparison":
						f.github.comparison = "{}"
					case "status":
						f.github.comparison = `{"behind_by":1,"files":[{"filename":"new.ts"}]}`
					}
				}
				if late {
					f.github.onRead = func() { f.github.onRead = omit }
				} else {
					omit()
					f.wantOffer(t, true)
				}
				res := f.merge(t, alice, true)
				if res.Code != 200 || f.github.puts.Load() != 1 || f.github.shas[0] != strings.Repeat("a", 40) {
					t.Fatal(res.Body.String())
				}
			})
		}
	}
}

func TestMergeReviewDuringApproval(t *testing.T) {
	for _, file := range []string{"map.ts", "other.ts"} {
		t.Run(file, func(t *testing.T) {
			f := newMergeFixture(t, githubOutcome(strings.Repeat("a", 40)), restjobs.StatusSucceeded)
			reads := 0
			f.github.onRead = func() {
				reads++
				if reads == 2 {
					f.github.baseSHA = strings.Repeat("c", 40)
					f.github.comparison = fmt.Sprintf(`{"behind_by":1,"files":[{"status":"modified","filename":%q}]}`, file)
				}
			}
			wantMergeError(t, f.merge(t, alice, true), 409, "behind")
			if reads != 2 || f.github.puts.Load() != 0 {
				t.Fatal("did not recheck main", reads)
			}
		})
	}
}

func TestMergeReviewMoved(t *testing.T) {
	for _, reason := range []string{"available", "old Worker", "offline", "paused", "wrong project", "no ready agent", "operator", "no admission"} {
		t.Run(reason, func(t *testing.T) {
			f := newGitHubMergeFixture(t)
			f.github.comparison = `{"behind_by":1,"files":[{"status":"modified","filename":"map.ts"}]}`
			h := f.handler
			caller := alice
			h.keepWorkerLocked("worker", func(w *workerIsolation) {
				switch reason {
				case "old Worker":
					w.updatePR = false
					w.continuePR = true
				case "offline":
					w.seen = time.Time{}
				case "paused":
					h.harness.compute["worker"] = computeRecord{paused: true}
				case "wrong project":
					w.offer.projects = []string{"other"}
				case "no ready agent":
					w.offer.agents = nil
				case "operator":
					caller = restserver.Principal{ID: "ops", Role: "operator"}
				case "no admission":
					delete(h.config.RepositoryAliases, "widget")
				}
			})
			path := "/v1/threads/" + f.threadID
			var detail *httptest.ResponseRecorder
			if caller.Role == "operator" {
				detail = httptest.NewRecorder()
				h.ServeAsDashboardOperator(detail, httptest.NewRequest(http.MethodGet, path, nil))
			} else {
				detail = teammateGet(t, h, path, caller)
			}
			update := reason == "available"
			if strings.Contains(detail.Body.String(), `"update":true`) != update || strings.Contains(detail.Body.String(), `"can_merge":true`) == update {
				t.Fatalf("wrong review actions: %s", detail.Body.String())
			}
			res := f.merge(t, caller, true)
			if update {
				wantMergeError(t, res, 409, "behind")
				if f.github.puts.Load() != 0 {
					t.Fatal("merged despite Update")
				}
			} else if res.Code != 200 || f.github.puts.Load() != 1 {
				t.Fatal(res.Code, res.Body.String())
			}
		})
	}
}

func TestMergeDestination(t *testing.T) {
	for _, earlier := range []bool{false, true} {
		for _, tc := range []struct {
			name, shown, base string
			late, conflict    bool
		}{
			{"same", "fix%2Fone", "fix/one", false, false},
			{"changed", "main", "release", false, true},
			{"late", "main", "main", true, true},
			{"omitted", "", "release", false, false},
			{"unknown", "main", "", false, false},
		} {
			t.Run(fmt.Sprintf("earlier=%t/%s", earlier, tc.name), func(t *testing.T) {
				f := newGitHubMergeFixture(t)
				if earlier {
					f.finish(t, f.followUp(t, "again"), restjobs.StatusFailed, restjobs.VerificationEvidence{})
				}
				f.github.base = tc.base
				if tc.late {
					f.github.onRead = func() { f.github.onRead = func() { f.github.base = "release" } }
				}
				req := httptest.NewRequest(http.MethodPost, "/v1/threads/"+f.threadID+"/merge", nil)
				if tc.shown != "" {
					req.Header.Set("Factory-Expected-Base", tc.shown)
				}
				res := httptest.NewRecorder()
				f.handler.ServeAsDashboardSubmitter(res, req, alice)
				if tc.conflict {
					wantMergeError(t, res, 409, "base_changed")
					if f.github.puts.Load() != 0 || !strings.Contains(res.Body.String(), "now goes into release") {
						t.Fatalf("expected refusal before merge: %s", res.Body.String())
					}
					f.wantOffer(t, true)
					if res := teammateGet(t, f.handler, "/v1/threads/"+f.threadID, alice); !strings.Contains(res.Body.String(), `"base":"release"`) {
						t.Fatalf("the ticket names the old destination: %s", res.Body.String())
					}
				} else if res.Code != 200 || f.github.puts.Load() != 1 {
					t.Fatalf("expected one merge: %d %s", res.Code, res.Body.String())
				}
			})
		}
	}
}

func TestMergeDestinationMustBeEncoded(t *testing.T) {
	f := newGitHubMergeFixture(t)
	req := httptest.NewRequest(http.MethodPost, "/v1/threads/"+f.threadID+"/merge", nil)
	req.Header.Set("Factory-Expected-Base", "%zz")
	res := httptest.NewRecorder()
	f.handler.ServeAsDashboardSubmitter(res, req, alice)
	wantMergeError(t, res, 400, "invalid_request")
	if f.github.puts.Load() != 0 {
		t.Fatal("merged with an unreadable destination")
	}
}

func TestMergeEarlierPullRequest(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   restjobs.Status
		evidence restjobs.VerificationEvidence
	}{
		{"no changes", restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureNoChanges}},
		{"failed", restjobs.StatusFailed, restjobs.VerificationEvidence{}},
		{"failed with unfinished files", restjobs.StatusFailed, changed("half.txt")},
		{"stopped", restjobs.StatusCanceled, restjobs.VerificationEvidence{}},
		{"stopped with unfinished files", restjobs.StatusCanceled, changed("half.txt")},
		{"answered", restjobs.StatusSucceeded, restjobs.VerificationEvidence{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGitHubMergeFixture(t)
			attempt := f.followUp(t, "question")
			f.github.onRead = func() { t.Error("read GitHub while working") }
			f.wantOffer(t, false)
			wantMergeError(t, f.merge(t, alice, false), 409, "run_in_progress")
			f.github.onRead = nil
			f.finish(t, attempt, tc.status, tc.evidence)
			f.github.comparison = `{"behind_by":1,"files":[{"status":"modified","filename":"map.ts"}]}`
			f.wantOffer(t, true)
			wantMergeError(t, f.merge(t, mallory, false), 404, "not_found")
			for _, retry := range []bool{false, true} {
				res := f.merge(t, bob, true)
				if res.Code != 200 || !strings.Contains(res.Body.String(), fmt.Sprintf(`"already_merged":%t`, retry)) {
					t.Fatalf("merge: %d %s", res.Code, res.Body.String())
				}
				f.wantOffer(t, false)
			}
			s, err := f.manager.GetThread(f.threadID)
			if err != nil || s.Thread.CompletedAt == nil || s.Jobs[1].Status != tc.status || len(f.mergeEntries(t)) != 1 || f.github.puts.Load() != 1 || f.github.shas[0] != "abc1234" {
				t.Fatalf("expected one pinned merge and completed thread: %+v %v", s, err)
			}
		})
	}
}

func TestMergeEarlierPullRequestSafety(t *testing.T) {
	for _, state := range []string{"changes_requested", "closed", "merged", "moved", "newer"} {
		t.Run(state, func(t *testing.T) {
			older := githubOutcome("def1234")
			older.Number, older.URL = 20, "https://github.com/example/widget/pull/20"
			f := newMergeFixture(t, older, restjobs.StatusSucceeded)
			f.github.head = "abc1234"
			attempt := f.followUp(t, "second")
			if err := f.manager.RecordProviderOutcomeForAttempt(attempt, githubOutcome("abc1234")); err != nil {
				t.Fatal(err)
			}
			evidence := changed("title.txt")
			evidence.AwaitingAnswer = &restjobs.AwaitingAnswer{Question: "Which title?"}
			f.finish(t, attempt, restjobs.StatusSucceeded, evidence)
			f.github.head = "abc1234"
			f.github.closed, f.github.merged = state == "closed", state == "merged"
			if state == "changes_requested" {
				f.github.review = "CHANGES_REQUESTED"
			}
			f.wantOffer(t, false)
			wantMergeError(t, f.merge(t, alice, false), 422, "not_available")
			f.finish(t, f.followUp(t, "answer"), restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailurePublish})
			f.wantOffer(t, state == "moved" || state == "newer")
			switch state {
			case "closed":
				wantMergeError(t, f.merge(t, alice, false), 409, "pr_closed")
			case "changes_requested":
				wantMergeError(t, f.merge(t, alice, false), 409, "changes_requested")
			case "merged":
				if res := f.merge(t, alice, false); res.Code != 200 || !strings.Contains(res.Body.String(), `"already_merged":true`) {
					t.Fatalf("merged elsewhere: %s", res.Body.String())
				}
			case "moved":
				f.github.refuse, f.github.message = 409, "Head branch was modified. Review and try the merge again."
				wantMergeError(t, f.merge(t, alice, false), 409, "branch_changed")
				if f.github.shas[0] != "abc1234" {
					t.Fatalf("wrong head: %v", f.github.shas)
				}
				return
			case "newer":
				f.github.onRead = func() {
					if _, _, _, err := f.manager.AdmitThreadJobAs(f.threadID, "newer", "alice", restjobs.Request{Repository: "widget", Task: "Again"}); err != nil {
						t.Error(err)
					}
				}
				wantMergeError(t, f.merge(t, alice, false), 404, "not_found")
			}
			if f.github.puts.Load() != 0 {
				t.Fatal("unexpected merge")
			}
		})
	}
}

func TestApproveAnswerLeavesEarlierPullRequestAlone(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.finish(t, f.followUp(t, "Is the title readable?"), restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Yes"})
	f.github.onRead = func() { t.Error("read GitHub to approve an answer") }
	s, err := f.manager.GetThread(f.threadID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(f.handler.projectThreadJobs(t.Context(), s, alice))
	if err != nil || strings.Contains(string(data), "can_merge") || !strings.Contains(string(data), `"can_accept":true`) || !strings.Contains(string(data), s.Jobs[0].Provider.URL) {
		t.Fatalf("expected a linked change and an approvable answer: %s %v", data, err)
	}
	wantMergeError(t, f.merge(t, mallory, false), 404, "not_found")
	res := f.merge(t, alice, true)
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"merged":false`) || f.github.puts.Load() != 0 {
		t.Fatalf("approve: %d %s", res.Code, res.Body.String())
	}
	wantMergeError(t, f.merge(t, bob, true), 409, "thread_closed")
}

func TestMergeEarlierPullRequestRequiresHead(t *testing.T) {
	f := newMergeFixture(t, githubOutcome("invalid"), restjobs.StatusSucceeded)
	f.finish(t, f.followUp(t, "answer"), restjobs.StatusSucceeded, restjobs.VerificationEvidence{})
	f.github.onRead = func() { t.Error("read GitHub without a valid head") }
	f.wantOffer(t, false)
	f.github.onRead = nil
	wantMergeError(t, f.merge(t, alice, false), 422, "not_available")

	// The store rejects empty commits on write. Also check a snapshot missing one.
	s, err := f.manager.GetThread(f.threadID)
	if err != nil {
		t.Fatal(err)
	}
	s.Jobs[0].Provider.Commit = ""
	data, err := json.Marshal(f.handler.projectThreadJobs(t.Context(), s, alice))
	if err != nil || strings.Contains(string(data), "can_merge") || strings.Contains(string(data), "can_accept") {
		t.Fatalf("approval without a recorded head: %s %v", data, err)
	}
}

func TestMergeRecoversMissingTime(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.handler.config.People = []Person{{ID: "alice", Name: "Alice Ray", Role: "submitter"}}
	now := time.Now()
	f.handler.now = func() time.Time { return now }
	var reads atomic.Int32
	f.github.onRead = func() {
		if f.github.merged {
			// The first read after the PUT cannot confirm the delivery.
			if reads.Add(1) == 1 {
				f.github.number = 22
			} else {
				f.github.number = 21
			}
		}
	}
	if res := f.merge(t, alice, false); res.Code != 200 {
		t.Fatal(res.Code)
	}
	check := func(wantTime bool) {
		t.Helper()
		body := teammateGet(t, f.handler, "/v1/threads/"+f.threadID, alice).Body.String()
		if !strings.Contains(body, `"factory_by":"Alice Ray"`) || strings.Contains(body, "hosting-login") || strings.Contains(body, `"at":"2026-01-02T11:00:00Z"`) != wantTime {
			t.Fatalf("wrong merge credit or time: %s", body)
		}
	}
	check(false)
	check(false)
	if reads.Load() != 2 {
		t.Fatalf("got %d reads after merge, want one confirmation and one retry", reads.Load())
	}
	at := time.Date(2026, 1, 2, 11, 0, 0, 0, time.UTC)
	f.github.mergedAt = &at
	now = now.Add(5 * time.Minute)
	check(true)
	f.handler.config.GitHubReviewer = nil
	check(true)
	f.handler.config.RepositoryAliases = map[string]struct{}{"widget": {}}
	for _, test := range []struct {
		caller restserver.Principal
		want   string
	}{{alice, "you"}, {bob, "Alice Ray"}, {mallory, ""}, {ops, ""}} {
		code := f.handler.viewerOf(test.caller).CodeFolders(t.Context())
		if len(code) != 1 || !code[0].UpdatedAt.Equal(at) || code[0].UpdatedBy != test.want {
			t.Fatalf("code for %s = %+v, want %v by %q", test.caller.ID, code, at, test.want)
		}
	}
}

func TestMergeHeaderUsesRecordedActor(t *testing.T) {
	for _, mode := range []string{"factory", "external", "mark done"} {
		f := newGitHubMergeFixture(t)
		f.handler.config.People = []Person{{ID: "alice", Name: "Alice Ray", Role: "submitter"}}
		f.github.merged = mode != "factory"
		at := time.Date(2026, 1, 2, 11, 0, 0, 0, time.UTC)
		f.github.mergedAt = &at
		if mode == "mark done" {
			if _, err := f.manager.CompleteThreadAs(f.threadID, "alice", false); err != nil {
				t.Fatal(err)
			}
		} else {
			if res := f.merge(t, alice, false); res.Code != 200 {
				t.Fatal(res.Code)
			}
			f.handler.config.GitHubReviewer = nil
		}
		if mode == "external" {
			f.handler.config.RepositoryAliases = map[string]struct{}{"widget": {}}
			code := f.handler.viewerOf(alice).CodeFolders(t.Context())
			if len(code) != 1 || code[0].UpdatedBy != "hosting-login" || !code[0].UpdatedAt.Equal(at) {
				t.Fatalf("external merge credit = %+v", code)
			}
		}
		snapshot, err := f.manager.GetThread(f.threadID)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(f.handler.projectThreadJobs(t.Context(), snapshot, alice))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `"factory_by":"Alice Ray"`) != (mode == "factory") || strings.Contains(string(data), "hosting-login") != (mode != "factory") {
			t.Fatalf("%s: %s", mode, data)
		}
	}
}

func TestCommentCannotForgeAMergeRecord(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.handler.config.People = []Person{{ID: "alice", Name: "Alice Ray", Role: "submitter"}}
	f.github.merged = true
	for key, want := range map[string]int{"merge-pr-approved-21": http.StatusBadRequest, " merge-pr-approved-21": http.StatusBadRequest, "merge-pr-21": http.StatusBadRequest, "accept-x": http.StatusBadRequest, "approve-x": http.StatusBadRequest} {
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/threads/"+f.threadID+"/comments", strings.NewReader(`{"body":"Merged pull request #21."}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header["Idempotency-Key"] = []string{key}
		f.handler.serveHTTP(res, req, &alice)
		if res.Code != want {
			t.Errorf("key %q: %d %s", key, res.Code, res.Body)
		}
	}
	snapshot, err := f.manager.GetThread(f.threadID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(f.handler.projectThreadJobs(t.Context(), snapshot, alice))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "factory_by") || !strings.Contains(string(data), "hosting-login") {
		t.Fatalf("forged merge: %s", data)
	}
}

func TestMergeThreadActors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		principal restserver.Principal
		dashboard bool
		want      int
	}{
		{"submitter", alice, false, http.StatusOK},
		{"dashboard submitter", alice, true, http.StatusOK},
		{"owner", bob, false, http.StatusOK},
		{"dashboard owner", bob, true, http.StatusOK},
		{"operator", ops, false, http.StatusOK},
		{"dashboard operator", ops, true, http.StatusOK},
		{"stranger", mallory, false, http.StatusNotFound},
		{"dashboard stranger", mallory, true, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGitHubMergeFixture(t)
			res := f.merge(t, tc.principal, tc.dashboard)
			if res.Code != tc.want {
				t.Fatalf("status=%d body=%s, want %d", res.Code, res.Body.String(), tc.want)
			}
			snapshot, err := f.manager.GetThread(f.threadID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == http.StatusNotFound {
				wantMergeError(t, res, http.StatusNotFound, "not_found")
				if f.github.puts.Load() != 0 || snapshot.Thread.CompletedAt != nil || len(f.mergeEntries(t)) != 0 {
					t.Fatal("a stranger's approval merged or changed the Thread")
				}
				return
			}
			var body struct {
				Thread        json.RawMessage `json:"thread"`
				Merged        bool            `json:"merged"`
				AlreadyMerged bool            `json:"already_merged"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || !body.Merged || body.AlreadyMerged || !strings.Contains(string(body.Thread), f.threadID) {
				t.Fatalf("body=%s", res.Body.String())
			}
			// API operators read every Thread in full, as GET /v1/threads/{id} gives them.
			if (tc.principal.ID == "bob" || tc.dashboard && tc.principal.ID == "ops") && strings.Contains(string(body.Thread), "ship it") {
				t.Fatalf("non-submitter sees the private task: %s", body.Thread)
			}
			if snapshot.Thread.CompletedAt == nil || snapshot.Thread.CompletedBy != tc.principal.ID {
				t.Fatalf("thread=%+v, want completed by %s", snapshot.Thread, tc.principal.ID)
			}
			entries := f.mergeEntries(t)
			if len(entries) != 1 || entries[0].Author != tc.principal.ID || entries[0].Body != "Merged pull request #21 (squash)." {
				t.Fatalf("entries=%+v, want one squash entry by %s", entries, tc.principal.ID)
			}
			if f.github.shas[0] != "abc1234" {
				t.Fatalf("merge sha=%q, want the Job's head", f.github.shas[0])
			}
		})
	}
}

func TestMergeThreadRechecksOwnerBeforePut(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.github.onRead = func() {
		if _, err := f.manager.AssignThreadOwnerAs(f.threadID, "alice", false, ""); err != nil {
			t.Error(err)
		}
	}
	wantMergeError(t, f.merge(t, bob, false), http.StatusNotFound, "not_found")
	if f.github.puts.Load() != 0 {
		t.Fatal("former owner merged the pull request")
	}
}

func TestMergeThreadRefusesNewRunDuringReview(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.github.onRead = func() {
		f.github.onRead = nil
		if _, _, _, err := f.manager.AdmitThreadJobAs(f.threadID, "newer", "alice", restjobs.Request{Repository: "widget", Task: "Revise the title"}); err != nil {
			t.Error(err)
		}
	}
	wantMergeError(t, f.merge(t, alice, false), 404, "not_found")
	if f.github.puts.Load() != 0 {
		t.Fatal("merged a stale pull request")
	}
}

func TestMergeThreadRecordsAMergeItCannotComplete(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.handler.manager = beforeAcceptance{f.manager, func() {
		if _, _, _, err := f.manager.AdmitThreadJobAs(f.threadID, "newer", "alice", restjobs.Request{Repository: "widget", Task: "Revise the title"}); err != nil {
			t.Error(err)
		}
	}}
	wantMergeError(t, f.merge(t, alice, false), http.StatusConflict, "merged_not_done")
	snapshot, err := f.manager.GetThread(f.threadID)
	if err != nil {
		t.Fatal(err)
	}
	// The record must not start or instruct a run, so only the newer run was added.
	if snapshot.Thread.CompletedAt != nil || len(snapshot.Jobs) != 2 || f.github.puts.Load() != 1 || len(f.mergeEntries(t)) != 1 {
		t.Fatalf("thread=%+v jobs=%d puts=%d entries=%+v", snapshot.Thread, len(snapshot.Jobs), f.github.puts.Load(), f.mergeEntries(t))
	}
}

func TestMergeThreadUnknownReview(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.server.Close()
	wantMergeError(t, f.merge(t, alice, false), 503, "provider_unavailable")
	s, err := f.manager.GetThread(f.threadID)
	if err != nil || s.Thread.CompletedAt != nil {
		t.Fatalf("thread=%+v err=%v", s.Thread, err)
	}
}

func TestMergeThreadAlreadyMergedIsIdempotent(t *testing.T) {
	f := newGitHubMergeFixture(t)
	if res := f.merge(t, alice, false); res.Code != http.StatusOK {
		t.Fatalf("first: %d %s", res.Code, res.Body.String())
	}
	res := f.merge(t, bob, false)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"merged":true,"already_merged":true`) {
		t.Fatalf("second: %d %s", res.Code, res.Body.String())
	}
	if f.github.puts.Load() != 1 || len(f.mergeEntries(t)) != 1 {
		t.Fatalf("puts=%d entries=%+v, want one merge and one entry", f.github.puts.Load(), f.mergeEntries(t))
	}
	snapshot, _ := f.manager.GetThread(f.threadID)
	if snapshot.Thread.CompletedBy != "alice" {
		t.Fatalf("completed by %q, want the first approver kept", snapshot.Thread.CompletedBy)
	}
}

func TestMergeThreadMergedElsewhereRecordsOnce(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.github.merged = true
	for range 2 {
		res := f.merge(t, alice, false)
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"already_merged":true`) {
			t.Fatalf("%d %s", res.Code, res.Body.String())
		}
	}
	entries := f.mergeEntries(t)
	if f.github.puts.Load() != 0 || len(entries) != 1 || entries[0].Body != "Merged pull request #21." {
		t.Fatalf("puts=%d entries=%+v", f.github.puts.Load(), entries)
	}
}

func TestMergeThreadRefusals(t *testing.T) {
	for _, tc := range []struct {
		status  int
		message string
		want    int
		code    string
	}{
		{405, "Required status check \"ci\" is expected.", 409, "checks_pending"},
		{405, "Required status check \"ci\" is failing.", 409, "checks_failed"},
		{405, "At least 1 approving review is required by reviewers with write access.", 409, "review_required"},
		{405, "Pull Request has a merge conflict", 409, "conflicts"},
		{409, "Head branch was modified. Review and try the merge again.", 409, "branch_changed"},
		{409, "Merge conflict", 409, "conflicts"},
		{403, "Resource not accessible by integration " + mergeToken, 422, "not_permitted"},
		{422, "Something else", 422, "not_permitted"},
		{503, "down", 503, "provider_unavailable"},
	} {
		t.Run(tc.code+" "+tc.message, func(t *testing.T) {
			f := newGitHubMergeFixture(t)
			f.github.refuse, f.github.message = tc.status, tc.message
			res := f.merge(t, alice, false)
			wantMergeError(t, res, tc.want, tc.code)
			if strings.Contains(res.Body.String(), tc.message) {
				t.Fatalf("response echoes GitHub's text: %s", res.Body.String())
			}
			snapshot, _ := f.manager.GetThread(f.threadID)
			if snapshot.Thread.CompletedAt != nil || len(f.mergeEntries(t)) != 0 {
				t.Fatal("a refused merge completed the Thread or added an entry")
			}
		})
	}
}

func TestMergeThreadBehindAndClosed(t *testing.T) {
	f := newGitHubMergeFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/example/widget/pulls/21/reviews":
			fmt.Fprint(w, `[]`)
		case r.URL.Path == "/repos/example/widget/pulls/21" && r.Method == http.MethodGet:
			fmt.Fprint(w, `{"number":21,"head":{"repo":{"full_name":"example/widget"},"ref":"factory/branch","sha":"abc1234"},"base":{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","repo":{"full_name":"example/widget"}},"state":"open","merged":false,"mergeable_state":"behind"}`)
		case strings.Contains(r.URL.Path, "/compare/"):
			fmt.Fprint(w, `{"behind_by":0}`)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
			fmt.Fprint(w, `{"message":"Base branch was modified."}`)
		}
	}))
	defer srv.Close()
	f.handler.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(srv.URL, mergeToken, srv.Client(), nil)
	res := f.merge(t, alice, false)
	wantMergeError(t, res, http.StatusConflict, "behind")
	if !strings.Contains(res.Body.String(), `"message":"This change is behind the project. Refresh the ticket and choose Update. If it is not offered, update on GitHub."`) {
		t.Fatalf("unexpected update guidance: %s", res.Body.String())
	}

	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"number":21,"head":{"repo":{"full_name":"example/widget"},"ref":"factory/branch"},"base":{"repo":{"full_name":"example/widget"}},"state":"closed","merged":false}`)
	}))
	defer closed.Close()
	f.handler.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(closed.URL, mergeToken, closed.Client(), nil)
	wantMergeError(t, f.merge(t, alice, false), http.StatusConflict, "pr_closed")
}

func TestMergeThreadChangesRequested(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.github.review = "CHANGES_REQUESTED"
	wantMergeError(t, f.merge(t, bob, false), http.StatusConflict, "changes_requested")
	if f.github.puts.Load() != 0 {
		t.Fatal("merged despite a request for changes")
	}
}

func TestMergeThreadNotAvailable(t *testing.T) {
	t.Run("gitlab", func(t *testing.T) {
		f := newMergeFixture(t, restjobs.ProviderOutcome{Provider: "gitlab", Repository: "group/widget", Number: 7, URL: "https://gitlab.example.com/group/widget/-/merge_requests/7", Branch: "factory/branch", Commit: "abc1234", State: "open"}, restjobs.StatusSucceeded)
		wantMergeError(t, f.merge(t, alice, false), http.StatusUnprocessableEntity, "not_available")
	})
	t.Run("no publisher", func(t *testing.T) {
		f := newGitHubMergeFixture(t)
		f.handler.config.GitHubReviewer = nil
		wantMergeError(t, f.merge(t, alice, false), http.StatusUnprocessableEntity, "not_available")
	})
	t.Run("failed job", func(t *testing.T) {
		f := newMergeFixture(t, githubOutcome("abc1234"), restjobs.StatusFailed)
		wantMergeError(t, f.merge(t, alice, false), http.StatusUnprocessableEntity, "not_available")
		if f.github.puts.Load() != 0 {
			t.Fatal("merged a failed Job's pull request")
		}
	})
}

func TestMergeThreadAlreadyMergedSource(t *testing.T) {
	for _, name := range []string{"single", "multiple", "lost answer", "unknown"} {
		t.Run(name, func(t *testing.T) {
			outcome := githubOutcome("abc1234")
			if name == "multiple" {
				outcome.Additional = []restjobs.DeliveredRequest{{Number: 22, Branch: "factory/second", URL: "https://github.com/example/widget/pull/22", Commit: "def5678"}}
			}
			f := newMergeFixture(t, outcome, restjobs.StatusSucceeded)
			f.github.head = outcome.Commit
			path := "/v1/threads/" + f.threadID
			if !strings.Contains(teammateGet(t, f.handler, path, alice).Body.String(), `"can_merge":true`) {
				t.Fatal("missing initial approval")
			}
			f.github.dropFirst = name == "lost answer"
			f.github.merged = !f.github.dropFirst
			f.github.onRead = func() {
				if f.github.merged {
					f.github.head = strings.Repeat("d", 40)
					if name == "unknown" {
						f.github.head = ""
					}
				}
			}
			blocker := "changed"
			if name == "unknown" {
				blocker = "unknown"
				wantMergeError(t, f.merge(t, alice, true), 422, "not_available")
			} else {
				wantMergeError(t, f.merge(t, alice, true), 409, "branch_changed")
			}
			body := teammateGet(t, f.handler, path, alice).Body.String()
			if !strings.Contains(body, `"state":"merged"`) || !strings.Contains(body, `"merge_blocked":"`+blocker+`"`) || strings.Contains(body, "can_merge") || strings.Contains(body, "completed_at") || len(f.mergeEntries(t)) != 0 {
				t.Fatalf("expected GitHub merge without approval: %s", body)
			}
		})
	}
}

func TestMergeThreadRetriesWhenGitHubDropsTheAnswer(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.github.dropFirst = true
	res := f.merge(t, alice, false)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"already_merged":true`) {
		t.Fatalf("%d %s", res.Code, res.Body.String())
	}
	if f.github.puts.Load() != 1 || len(f.mergeEntries(t)) != 1 {
		t.Fatalf("puts=%d entries=%d, want one merge and one entry", f.github.puts.Load(), len(f.mergeEntries(t)))
	}
}

func TestMergeThreadRequiresRecordedCommit(t *testing.T) {
	f := newMergeFixture(t, githubOutcome("abc123"), restjobs.StatusSucceeded)
	wantMergeError(t, f.merge(t, alice, false), 422, "not_available")
	if f.github.puts.Load() != 0 {
		t.Fatal("attempted an unpinned merge")
	}
}

func TestLegacyAlreadyMergedRetry(t *testing.T) {
	f := newMergeFixture(t, githubOutcome("invalid"), restjobs.StatusSucceeded)
	f.github.merged = true
	for range 2 {
		wantMergeError(t, f.merge(t, alice, false), 422, "not_available")
	}
	if f.github.puts.Load() != 0 || len(f.mergeEntries(t)) != 0 {
		t.Fatal("approved without a recorded commit")
	}
}

func TestSuccessivePullRequestResults(t *testing.T) {
	f := newGitHubMergeFixture(t)
	path := "/v1/threads/" + f.threadID
	view := func() string { return teammateGet(t, f.handler, path, bob).Body.String() }
	f.github.head = "abc1234"
	if !strings.Contains(view(), `"head":"abc1234"`) {
		t.Fatal("first head missing")
	}
	attempt := f.followUp(t, "change")
	if err := f.manager.RecordProviderOutcomeForAttempt(attempt, githubOutcome("def5678")); err != nil {
		t.Fatal(err)
	}
	f.finish(t, attempt, restjobs.StatusSucceeded, changed("next.txt"))
	f.github.mu.Lock()
	f.github.head = "def5678"
	f.github.mu.Unlock()
	body := view()
	if !strings.Contains(body, `"head":"def5678"`) || !strings.Contains(body, `"can_merge":true`) || strings.Count(body, `"head":`) != 1 {
		t.Errorf("stale or duplicate review: %s", body)
	}
	for _, person := range []restserver.Principal{alice, bob} {
		body := teammateGet(t, f.handler, path, person).Body.String()
		if !strings.Contains(body, `"commit":"abc1234"`) || !strings.Contains(body, `"commit":"def5678"`) {
			t.Errorf("%s lost history", person.ID)
		}
	}
	operator := httptest.NewRecorder()
	f.handler.ServeAsDashboardOperator(operator, httptest.NewRequest(http.MethodGet, path, nil))
	if strings.Contains(operator.Body.String(), "abc1234") || !strings.Contains(operator.Body.String(), "def5678") {
		t.Error("operator should see only the approvable commit")
	}
	if body := teammateGet(t, f.handler, path, mallory).Body.String(); strings.Contains(body, "abc1234") || strings.Contains(body, "def5678") {
		t.Error("non-holder saw a commit")
	}
}

func TestEarlierGitLabResult(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"web_url":"https://%s/group/widget/-/merge_requests/7","iid":7,"project_id":1,"target_project_id":1,"source_project_id":1,"source_branch":"factory/branch","state":"opened","sha":"def5678"}`, r.Host)
	}))
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	publisher, err := restprovider.NewGitLabPublisher(restprovider.GitLabConfig{BaseURL: srv.URL, RootCAs: roots, Token: mergeToken})
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []restjobs.Status{restjobs.StatusFailed, restjobs.StatusSucceeded} {
		f := newMergeFixture(t, restjobs.ProviderOutcome{Provider: "gitlab", Repository: "group/widget", Number: 7, URL: srv.URL + "/group/widget/-/merge_requests/7", Branch: "factory/branch", Commit: "abc1234", State: "open"}, restjobs.StatusSucceeded)
		f.handler.config.GitLabReviewer = publisher
		f.finish(t, f.followUp(t, "answer"), status, restjobs.VerificationEvidence{Reply: "Yes"})
		body := teammateGet(t, f.handler, "/v1/threads/"+f.threadID, alice).Body.String()
		if !strings.Contains(body, `"commit":"abc1234"`) || !strings.Contains(body, `"head":"def5678"`) || strings.Contains(body, "can_merge") {
			t.Errorf("earlier GitLab result: %s", body)
		}
	}
}

func TestMergeThreadNewCommit(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.github.head = "abc1234"
	view := func() string {
		return teammateGet(t, f.handler, "/v1/threads/"+f.threadID, bob).Body.String()
	}
	if body := view(); !strings.Contains(body, `"commit":"abc1234"`) || !strings.Contains(body, `"can_merge":true`) {
		t.Fatalf("missing approved target: %s", body)
	}
	// A person pushes while the old review is still cached.
	f.github.mu.Lock()
	f.github.head = "def5678"
	f.github.mu.Unlock()
	wantMergeError(t, f.merge(t, alice, false), 409, "branch_changed")
	if f.github.puts.Load() != 0 {
		t.Fatal("attempted to merge a different commit")
	}
	if body := view(); !strings.Contains(body, `"commit":"abc1234"`) || !strings.Contains(body, `"head":"def5678"`) || strings.Contains(body, "can_merge") {
		t.Fatalf("missing change of head: %s", body)
	}
}

func TestMergeThreadOneAtATime(t *testing.T) {
	f := newGitHubMergeFixture(t)
	reached, hold := make(chan struct{}), make(chan struct{})
	f.github.reached, f.github.hold = reached, hold
	first := make(chan *httptest.ResponseRecorder)
	go func() { first <- f.merge(t, alice, false) }()
	<-reached
	wantMergeError(t, f.merge(t, bob, false), http.StatusConflict, "merge_in_progress")
	close(hold)
	if res := <-first; res.Code != http.StatusOK {
		t.Fatalf("first: %d %s", res.Code, res.Body.String())
	}
	if res := f.merge(t, bob, false); res.Code != http.StatusOK {
		t.Fatalf("after release: %d %s", res.Code, res.Body.String())
	}
}

func TestMergeThreadRejectsBodyAndOtherMethods(t *testing.T) {
	f := newGitHubMergeFixture(t)
	res := httptest.NewRecorder()
	f.handler.serveHTTP(res, httptest.NewRequest(http.MethodPost, "/v1/threads/"+f.threadID+"/merge", strings.NewReader(`{"repository":"evil/repo"}`)), &alice)
	wantMergeError(t, res, http.StatusBadRequest, "invalid_request")
	res = httptest.NewRecorder()
	f.handler.serveHTTP(res, httptest.NewRequest(http.MethodGet, "/v1/threads/"+f.threadID+"/merge", nil), &ops)
	if res.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status=%d", res.Code)
	}
	if f.github.puts.Load() != 0 {
		t.Fatal("merged on a rejected request")
	}
}

func TestDashboardThreadCanMerge(t *testing.T) {
	f := newGitHubMergeFixture(t)
	path := "/v1/threads/" + f.threadID
	view := func(want bool) {
		t.Helper()
		res := teammateGet(t, f.handler, path, alice)
		if res.Code != http.StatusOK || strings.Contains(res.Body.String(), `"can_merge":true`) != want {
			t.Fatalf("can_merge want %t: %d %s", want, res.Code, res.Body.String())
		}
	}
	view(true)
	if res := teammateGet(t, f.handler, path, mallory); strings.Contains(res.Body.String(), "can_merge") {
		t.Fatalf("a teammate sees can_merge: %s", res.Body.String())
	}
	// A fresh publisher drops the cached review.
	f.handler.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(f.server.URL, mergeToken, f.server.Client(), nil)
	f.github.mu.Lock()
	f.github.review = "CHANGES_REQUESTED"
	f.github.mu.Unlock()
	view(false)
	f.handler.config.GitHubReviewer = nil
	view(false)
}

// The owner and the dashboard operator may approve a Thread they did not submit, so
// its detail view offers Approve to them too, without the submitter's private Job details.
func TestDashboardThreadCanMergeForOwnerAndOperator(t *testing.T) {
	f := newGitHubMergeFixture(t)
	path := "/v1/threads/" + f.threadID
	operatorGet := func() *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		f.handler.ServeAsDashboardOperator(res, httptest.NewRequest(http.MethodGet, path, nil))
		return res
	}
	views := map[string]func() *httptest.ResponseRecorder{
		"owner":    func() *httptest.ResponseRecorder { return teammateGet(t, f.handler, path, bob) },
		"operator": operatorGet,
	}
	for name, view := range views {
		res := view()
		body := res.Body.String()
		if res.Code != http.StatusOK || !strings.Contains(body, `"can_merge":true`) || !strings.Contains(body, `"number":21`) {
			t.Fatalf("%s: want can_merge: %d %s", name, res.Code, body)
		}
		if strings.Contains(body, "ship it") || strings.Contains(body, mergeToken) {
			t.Fatalf("%s sees a private Job detail: %s", name, body)
		}
	}
	if res := teammateGet(t, f.handler, path, mallory); res.Code != http.StatusOK || strings.Contains(res.Body.String(), "can_merge") {
		t.Fatalf("a teammate sees can_merge: %d %s", res.Code, res.Body.String())
	}
	if res := operatorListing(t, f.handler); strings.Contains(res.Body.String(), "can_merge") {
		t.Fatalf("the board listing carries can_merge: %s", res.Body.String())
	}

	// While GitHub asks for changes, the owner gets no can_merge and the operator's redacted Job no pull request.
	f.handler.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(f.server.URL, mergeToken, f.server.Client(), nil)
	f.github.mu.Lock()
	f.github.review = "CHANGES_REQUESTED"
	f.github.mu.Unlock()
	if body := views["owner"]().Body.String(); strings.Contains(body, "can_merge") {
		t.Fatalf("owner: can_merge over a request for changes: %s", body)
	}
	if body := operatorGet().Body.String(); strings.Contains(body, "pull_request") {
		t.Fatalf("operator: pull request shown while Approve is not offered: %s", body)
	}

	f = newGitHubMergeFixture(t)
	path = "/v1/threads/" + f.threadID
	if _, err := f.manager.CompleteThreadAs(f.threadID, "alice", false); err != nil {
		t.Fatal(err)
	}
	if body := teammateGet(t, f.handler, path, bob).Body.String(); strings.Contains(body, "can_merge") {
		t.Fatalf("owner: can_merge on a completed Thread: %s", body)
	}
	res := httptest.NewRecorder()
	f.handler.ServeAsDashboardOperator(res, httptest.NewRequest(http.MethodGet, path, nil))
	if strings.Contains(res.Body.String(), "pull_request") {
		t.Fatalf("operator: pull request on a completed Thread: %s", res.Body.String())
	}
}

func operatorListing(t *testing.T, handler *Handler) *httptest.ResponseRecorder {
	t.Helper()
	res := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(res, httptest.NewRequest(http.MethodGet, "/v1/threads?limit=50", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("listing: %d %s", res.Code, res.Body.String())
	}
	return res
}

func TestDashboardThreadCannotMergeWhenMergedOrCompleted(t *testing.T) {
	f := newGitHubMergeFixture(t)
	path := "/v1/threads/" + f.threadID
	f.github.merged = true
	if res := teammateGet(t, f.handler, path, alice); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"state":"merged"`) || strings.Contains(res.Body.String(), "can_merge") {
		t.Fatalf("merged pull request: %d %s", res.Code, res.Body.String())
	}

	f = newGitHubMergeFixture(t)
	if _, err := f.manager.CompleteThreadAs(f.threadID, "alice", false); err != nil {
		t.Fatal(err)
	}
	if res := teammateGet(t, f.handler, "/v1/threads/"+f.threadID, alice); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"review":`) || strings.Contains(res.Body.String(), "can_merge") {
		t.Fatalf("completed Thread: %d %s", res.Code, res.Body.String())
	}
}

// The dashboard warms the review cache before Approve; a request for changes
// made since then must still stop the merge.
func TestMergeThreadReadsTheReviewFresh(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.github.review = "APPROVED"
	if res := teammateGet(t, f.handler, "/v1/threads/"+f.threadID, alice); !strings.Contains(res.Body.String(), `"can_merge":true`) {
		t.Fatalf("warm view: %s", res.Body.String())
	}
	f.github.mu.Lock()
	f.github.review = "CHANGES_REQUESTED"
	f.github.mu.Unlock()
	wantMergeError(t, f.merge(t, alice, true), http.StatusConflict, "changes_requested")
	if f.github.puts.Load() != 0 {
		t.Fatal("merged over a fresh request for changes")
	}
}

// A comment that only looks like the merge entry neither hides nor replaces it.
func TestMergeThreadIgnoresLookalikeComments(t *testing.T) {
	for _, mergedElsewhere := range []bool{false, true} {
		f := newGitHubMergeFixture(t)
		f.github.merged = mergedElsewhere
		if _, err := f.manager.AddComment(context.Background(), restjobs.Comment{ThreadID: f.threadID, Author: "carol", Key: "fake", Body: "Merged pull request #21."}); err != nil {
			t.Fatal(err)
		}
		if res := f.merge(t, alice, false); res.Code != http.StatusOK {
			t.Fatalf("%d %s", res.Code, res.Body.String())
		}
		if res := f.merge(t, alice, false); res.Code != http.StatusOK {
			t.Fatalf("repeat: %d %s", res.Code, res.Body.String())
		}
		var real []restjobs.ThreadEntry
		for _, entry := range f.mergeEntries(t) {
			if entry.Author == "alice" {
				real = append(real, entry)
			}
		}
		if len(real) != 1 || len(f.mergeEntries(t)) != 2 {
			t.Fatalf("merged elsewhere=%t entries=%+v, want the lookalike and one real entry", mergedElsewhere, f.mergeEntries(t))
		}
	}
}

type failingApproval struct{ *restjobs.LocalManager }

func (f failingApproval) CompleteApprovedThreadAs(string, string, bool, string, restjobs.ApprovedReview) (restjobs.ThreadSnapshot, error) {
	return restjobs.ThreadSnapshot{}, restjobs.ErrManagerClosed
}

func TestMergeThreadRepairsFailedSave(t *testing.T) {
	f := newGitHubMergeFixture(t)
	f.handler.manager = failingApproval{f.manager}
	res := f.merge(t, alice, false)
	wantMergeError(t, res, http.StatusConflict, "merged_not_done")
	if !strings.Contains(res.Body.String(), "was merged") {
		t.Fatal(res.Body.String())
	}
	f.handler.manager = f.manager
	path := "/v1/threads/" + f.threadID
	teammateGet(t, f.handler, path, alice)
	f.handler.config.GitHubReviewer = nil
	body := teammateGet(t, f.handler, path, alice).Body.String()
	if !strings.Contains(body, `"state":"merged"`) || f.github.puts.Load() != 1 {
		t.Fatalf("missing repaired merge: %s", body)
	}
}

// failingEntries stores Threads normally but cannot add comments.
type failingEntries struct{ *restjobs.LocalManager }

func (failingEntries) AddComment(context.Context, restjobs.Comment) (restjobs.ThreadEntry, error) {
	return restjobs.ThreadEntry{}, restjobs.ErrManagerClosed
}

func TestMergeThreadSucceedsWhenTheEntryCannotBeSaved(t *testing.T) {
	f := newGitHubMergeFixture(t)
	handler := newTestHandler(t, failingEntries{f.manager}, nil)
	handler.config.GitHubReviewer = f.handler.config.GitHubReviewer
	f.handler = handler
	res := f.merge(t, alice, false)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"merged":true,"already_merged":false`) {
		t.Fatalf("%d %s", res.Code, res.Body.String())
	}
	snapshot, _ := f.manager.GetThread(f.threadID)
	if f.github.puts.Load() != 1 || snapshot.Thread.CompletedAt == nil || len(f.mergeEntries(t)) != 0 {
		t.Fatalf("puts=%d thread=%+v", f.github.puts.Load(), snapshot.Thread)
	}
}

// A later run can fail before it starts, while an earlier one still works.
func TestNoResultWhileAnEarlierRunWorks(t *testing.T) {
	f := newMergeFixture(t, githubOutcome(strings.Repeat("a", 40)), restjobs.StatusSucceeded)
	snapshot, err := f.manager.GetThread(f.threadID)
	if err != nil {
		t.Fatal(err)
	}
	delivered := snapshot.Jobs[0]
	failed := delivered
	failed.ID, failed.Status, failed.Provider = "update", restjobs.StatusFailed, nil
	failed.Request.UpdateOf = delivered.ID
	for _, status := range []restjobs.Status{restjobs.StatusQueued, restjobs.StatusRunning, restjobs.StatusFailed} {
		earlier := failed
		earlier.ID, earlier.Status = "earlier", status
		thread := snapshot
		thread.Jobs = []restjobs.Snapshot{delivered, earlier, failed}
		result := f.handler.publishedResult(thread)
		if status == restjobs.StatusFailed && (result == nil || result.ID != delivered.ID) || status != restjobs.StatusFailed && result != nil {
			t.Errorf("earlier run %s: got %v", status, result != nil)
		}
	}
}

type interruptedRun struct {
	restjobs.Manager
	id string
}

func (m interruptedRun) RecoveryNeeded(id string) bool { return id == m.id }

func TestInterruptedRunKeepsTheNewerResult(t *testing.T) {
	f := newMergeFixture(t, githubOutcome(strings.Repeat("a", 40)), restjobs.StatusSucceeded)
	snapshot, err := f.manager.GetThread(f.threadID)
	if err != nil {
		t.Fatal(err)
	}
	stopped := snapshot.Jobs[0]
	stopped.ID, stopped.Status, stopped.Provider = "stopped", restjobs.StatusRunning, nil
	snapshot.Jobs = []restjobs.Snapshot{stopped, snapshot.Jobs[0]}
	f.handler.manager = interruptedRun{f.manager, "stopped"}
	if result := f.handler.publishedResult(snapshot); result == nil || result.ID != snapshot.Jobs[1].ID {
		t.Fatal("an interrupted run hid the newer result")
	}
}
