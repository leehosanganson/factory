package restapi

import (
	"context"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
)

func TestMergedReviewRequiresPublishedIdentity(t *testing.T) {
	for _, tc := range []struct{ host, from, to string }{
		{"github", `"number":21`, `"number":23`},
		{"github", `"base":{"repo":{"full_name":"example/widget"}}`, `"base":{"repo":{"full_name":"other/widget"}}`},
		{"github", `"head":{"repo":{"full_name":"example/widget"}`, `"head":{"repo":{"full_name":"fork/widget"}`},
		{"github", "factory/branch", "other"},
		{"gitlab", `"iid":21`, `"iid":23`},
		{"gitlab", `"target_project_id":1`, `"target_project_id":2`},
		{"gitlab", `"source_project_id":1`, `"source_project_id":2`},
		{"gitlab", "factory/branch", "other"},
	} {
		t.Run(tc.host+tc.from, func(t *testing.T) {
			start := httptest.NewServer
			if tc.host == "gitlab" {
				start = httptest.NewTLSServer
			}
			host := start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := `{"number":21,"merged":true,"base":{"repo":{"full_name":"example/widget"}},"head":{"repo":{"full_name":"example/widget"},"ref":"factory/branch","sha":"abc1234"}}`
				if tc.host == "gitlab" {
					body = fmt.Sprintf(`{"web_url":"https://%s/example/widget/-/merge_requests/21","iid":21,"project_id":1,"target_project_id":1,"source_project_id":1,"source_branch":"factory/branch","state":"merged","sha":"abc1234"}`, r.Host)
				}
				fmt.Fprint(w, strings.Replace(body, tc.from, tc.to, 1))
			}))
			defer host.Close()
			outcome := githubOutcome("abc1234")
			if tc.host == "gitlab" {
				outcome.Provider = "gitlab"
				outcome.URL = host.URL + "/example/widget/-/merge_requests/21"
			}
			f := newMergeFixture(t, outcome, restjobs.StatusSucceeded)
			if tc.host == "gitlab" {
				roots := x509.NewCertPool()
				roots.AddCert(host.Certificate())
				publisher, err := restprovider.NewGitLabPublisher(restprovider.GitLabConfig{BaseURL: host.URL, RootCAs: roots, Token: mergeToken})
				if err != nil {
					t.Fatal(err)
				}
				f.handler.config.GitLabReviewer = publisher
			}
			f.handler.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(host.URL, mergeToken, host.Client(), nil)
			f.handler.checkMergedReviews(t.Context(), f.manager)
			if got, err := f.manager.GetThread(f.threadID); err != nil || got.Thread.CompletedAt != nil {
				t.Fatal("wrong request finished ticket")
			}
		})
	}
}

func TestReviewPollControllersShareLimits(t *testing.T) {
	for _, limit := range []string{"open", "retry", "reset"} {
		t.Run(limit, func(t *testing.T) {
			fixture := newGitHubMergeFixture(t)
			var calls atomic.Int32
			start := time.Now()
			host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				switch limit {
				case "retry":
					w.Header().Set("Retry-After", "600")
					w.WriteHeader(429)
					return
				case "reset":
					w.Header().Set("X-RateLimit-Remaining", "0")
					w.Header().Set("X-RateLimit-Reset", fmt.Sprint(start.Add(10*time.Minute).Unix()))
				}
				fixture.github.ServeHTTP(w, r)
			}))
			defer host.Close()
			run := func(after time.Duration, want int32) {
				t.Helper()
				h := newTestHandler(t, fixture.manager, nil)
				h.now = func() time.Time { return start.Add(after) }
				h.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(host.URL, mergeToken, host.Client(), nil)
				h.checkMergedReviews(t.Context(), fixture.manager)
				if calls.Load() != want {
					t.Fatalf("after %v: %d host calls, want %d", after, calls.Load(), want)
				}
			}
			run(0, 1)
			run(0, 1)
			run(4*time.Minute, 1)
			if limit == "open" {
				run(5*time.Minute, 2)
			} else {
				run(5*time.Minute, 1)
				run(11*time.Minute, 2)
			}
		})
	}
}

func TestPostgresReviewPollProgress(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		for _, scenario := range []string{"reopened", "limited"} {
			t.Run(backend+"/"+scenario, func(t *testing.T) {
				checkReviewPollProgress(t, backend, scenario)
			})
		}
	}
}

func checkReviewPollProgress(t *testing.T, backend, scenario string) {
	type pollStore interface {
		restjobs.Store
		restjobs.ThreadStore
	}
	var store pollStore
	path := filepath.Join(t.TempDir(), "jobs.db")
	if backend == "sqlite" {
		if err := os.Chmod(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		store = sqliteLiveStore(t, path)
	} else {
		store = newPostgresAPIStore(t, 2, managerConfig(4, 16, 20))
	}
	var oldest string
	for n := 21; n <= 23; n++ {
		outcome := githubOutcome("abc1234")
		outcome.Number = n
		outcome.URL = fmt.Sprintf("https://github.com/example/widget/pull/%d", n)
		created, _, err := store.AdmitThreadAs(fmt.Sprint(n), "alice", restjobs.Request{Repository: "widget", Task: "Check the map"})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := store.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if err := store.RecordProviderOutcomeForAttempt(claim.Attempt, outcome); err != nil {
			t.Fatal(err)
		}
		if err := store.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		if n == 21 {
			oldest = created.Thread.ID
		}
		if scenario == "reopened" {
			break
		}
	}
	initial, err := store.GetThread(oldest)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Truncate(time.Second)
	run := func(minutes int, done bool, want ...int) {
		t.Helper()
		now := start.Add(time.Duration(minutes) * time.Minute)
		var reads atomic.Int32
		host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var n int
			fmt.Sscanf(r.URL.Path, "/repos/example/widget/pulls/%d", &n)
			read := int(reads.Add(1))
			if read > len(want) || want[read-1] != n {
				t.Errorf("minute %d: read #%d was %d, want sequence %v", minutes, read, n, want)
			}
			if read == 2 && scenario == "limited" {
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", fmt.Sprint(now.Add(10*time.Minute).Unix()))
			}
			closed := scenario == "reopened" && minutes == 0
			fake := &fakeGitHub{number: n, head: "abc1234", closed: closed, merged: !closed && n == 21}
			r.URL.Path = "/repos/example/widget/pulls/21"
			fake.ServeHTTP(w, r)
		}))
		defer host.Close()
		h := newTestHandler(t, store, nil)
		h.now = func() time.Time { return now }
		h.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(host.URL, mergeToken, host.Client(), nil)
		h.checkMergedReviews(t.Context(), store)
		current, err := store.GetThread(oldest)
		if !done && !current.Thread.UpdatedAt.Equal(initial.Thread.UpdatedAt) {
			t.Fatalf("minute %d: poll changed update time from %v to %v", minutes, initial.Thread.UpdatedAt, current.Thread.UpdatedAt)
		}
		if err != nil || int(reads.Load()) != len(want) || (current.Thread.CompletedAt != nil) != done {
			t.Fatalf("minute %d: %d reads, completion %v, error %v; want %d reads, done=%v", minutes, reads.Load(), current.Thread.CompletedAt, err, len(want), done)
		}
	}
	if scenario == "reopened" {
		run(0, false, 21)
	} else {
		run(0, false, 23, 22)
	}
	if db, ok := store.(*restjobs.SQLiteStore); ok {
		if err := db.CloseStore(); err != nil {
			t.Fatal(err)
		}
		store = sqliteLiveStore(t, path)
	}
	run(5, false)
	if scenario == "reopened" {
		run(29, false)
		run(30, true, 21)
	} else {
		run(10, true, 21, 23)
		run(20, true, 22, 23)
	}
}

func TestPendingMergeAfterControllerRestart(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "jobs.db")
	store := sqliteLiveStore(t, path)
	created, _, err := store.AdmitThreadAs("pending", "alice", restjobs.Request{Repository: "widget", Task: "Check the map"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordProviderOutcomeForAttempt(claim.Attempt, githubOutcome("abc1234")); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	handler := newTestHandler(t, store, nil)
	handler.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(host.URL, mergeToken, host.Client(), nil)
	handler.checkMergedReviews(t.Context(), store)
	host.Close()
	if current, err := store.GetThread(created.Thread.ID); err != nil || current.Thread.CompletedAt != nil {
		t.Fatal("outage finished ticket")
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	store = sqliteLiveStore(t, path)
	host = httptest.NewServer(&fakeGitHub{head: "abc1234", merged: true})
	defer host.Close()
	handler = newTestHandler(t, store, nil)
	handler.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(host.URL, mergeToken, host.Client(), nil)
	handler.now = func() time.Time { return time.Now().Add(6 * time.Minute) }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go handler.RunMergedReviews(ctx, done)
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		current, err := store.GetThread(created.Thread.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.Thread.CompletedAt != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("pending review did not finish on restart")
}

func TestCurrentResultNeedsBothMerges(t *testing.T) {
	t.Run("approve first", func(t *testing.T) { checkBothMerges(t, true) })
	t.Run("external first", func(t *testing.T) { checkBothMerges(t, false) })
}

func checkBothMerges(t *testing.T, approve bool) {
	outcome := githubOutcome("abc1234")
	outcome.Additional = []restjobs.DeliveredRequest{{Number: 22, Branch: "factory/second", URL: "https://github.com/example/widget/pull/22", Commit: "def5678"}}
	fixture := newMergeFixture(t, outcome, restjobs.StatusSucceeded)
	fixture.github.head = "abc1234"
	second := &fakeGitHub{head: "def5678", number: 22, branch: "factory/second"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/22") {
			r.URL.Path = strings.Replace(r.URL.Path, "/22", "/21", 1)
			second.ServeHTTP(w, r)
			return
		}
		fixture.github.ServeHTTP(w, r)
	}))
	defer server.Close()
	check := func(done bool) {
		t.Helper()
		fixture.handler.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(server.URL, mergeToken, server.Client(), nil)
		fixture.handler.checkMergedReviews(t.Context(), fixture.manager)
		response := teammateGet(t, fixture.handler, "/v1/threads/"+fixture.threadID, alice)
		lines := threadLines(t, response.Body.Bytes())
		if len(lines) != 2 || lines[0].State != "merged" || (lines[1].State == "merged") != done || strings.Contains(response.Body.String(), `"merge_blocked":"pending"`) == done {
			t.Fatalf("request states: %+v", lines)
		}
		snapshot, err := fixture.manager.GetThread(fixture.threadID)
		if err != nil || (snapshot.Thread.CompletedAt != nil) != done {
			t.Fatalf("completion %v, %v", snapshot.Thread.CompletedAt, err)
		}
	}
	fixture.handler.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(server.URL, mergeToken, server.Client(), nil)
	if approve {
		if response := fixture.merge(t, alice, false); response.Code != 200 || fixture.github.puts.Load() != 1 || second.puts.Load() != 0 {
			t.Fatalf("approve: %d %s", response.Code, response.Body)
		}
		fixture.handler.config.GitHubReviewer = nil
		lines := threadLines(t, teammateGet(t, fixture.handler, "/v1/threads/"+fixture.threadID, alice).Body.Bytes())
		if len(lines) != 2 || lines[0].State != "merged" || lines[1].State == "merged" {
			t.Fatalf("disconnected after approval: %+v", lines)
		}
	} else {
		fixture.github.merged = true
	}
	check(false)
	second.merged = true
	fixture.handler.now = func() time.Time { return time.Now().Add(6 * time.Minute) }
	check(true)
	second.merged = false
	check(true)
}

func TestSavedReviewWithoutConnection(t *testing.T) {
	for _, state := range []string{"merged", "closed"} {
		t.Run(state, func(t *testing.T) {
			f := newGitHubMergeFixture(t)
			f.github.head, f.github.merged, f.github.closed = "abc1234", state == "merged", true
			path := "/v1/threads/" + f.threadID
			teammateGet(t, f.handler, path, alice)
			f.handler.config.GitHubReviewer = nil
			body := teammateGet(t, f.handler, path, alice).Body.String()
			if !strings.Contains(body, `"state":"`+state+`"`) || strings.Contains(body, "can_merge") || state == "merged" && !strings.Contains(body, `"by":"hosting-login"`) {
				t.Fatalf("lost saved review: %s", body)
			}
			wantMergeError(t, f.merge(t, alice, true), 422, "not_available")
		})
	}
}

func TestOpenRequestKeepsStateDuringOutage(t *testing.T) {
	fixture := newGitHubMergeFixture(t)
	fixture.github.head, fixture.github.review = "abc1234", "APPROVED"
	fixture.handler.checkMergedReviews(t.Context(), fixture.manager)
	fixture.server.Close()
	fixture.handler.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(fixture.server.URL, mergeToken, fixture.server.Client(), nil)
	response := teammateGet(t, fixture.handler, "/v1/threads/"+fixture.threadID, bob)
	lines := threadLines(t, response.Body.Bytes())
	if len(lines) != 1 || lines[0].State != "open" || strings.Contains(response.Body.String(), `"can_merge":true`) {
		t.Fatalf("expected last confirmed open state without approval: %+v", lines)
	}
}

func TestMergeWaitsForCriteriaAndKeepsCreditDuringOutage(t *testing.T) {
	fixture := newGitHubMergeFixture(t)
	fixture.github.head, fixture.github.merged = "abc1234", true
	text := "Check the map"
	line, err := fixture.manager.ChangeCriterionAs(fixture.threadID, "alice", false, restjobs.CriterionChange{Text: &text})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	fixture.github.onRead = func() { calls.Add(1) }
	fixture.handler.checkMergedReviews(t.Context(), fixture.manager)
	if calls.Load() != 0 {
		t.Fatal("polled before criteria were satisfied")
	}
	path := "/v1/threads/" + fixture.threadID
	if body := teammateGet(t, fixture.handler, path, alice).Body.String(); !strings.Contains(body, `"merge_blocked":"criteria"`) || !strings.Contains(body, `"open":1`) {
		t.Fatal("missing open criterion")
	}
	fixture.server.Close()
	fixture.handler.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(fixture.server.URL, mergeToken, fixture.server.Client(), nil)
	request := httptest.NewRequest(http.MethodPut, path+"/criteria/"+line.ID, strings.NewReader(`{"checked":true}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("If-Match", fmt.Sprintf(`"%d"`, line.Revision))
	response := httptest.NewRecorder()
	fixture.handler.ServeAsDashboardSubmitter(response, request, alice)
	if response.Code != http.StatusOK {
		t.Fatalf("check criterion: %d %s", response.Code, response.Body)
	}
	select {
	case id := <-fixture.handler.reviewWake:
		current, err := fixture.manager.GetThread(id)
		if err != nil {
			t.Fatal(err)
		}
		fixture.handler.checkMergedResult(t.Context(), fixture.manager, restjobs.SummarizeThread(current))
	default:
		t.Fatal("no recheck after last tick")
	}
	if body := teammateGet(t, fixture.handler, path, alice).Body.String(); !strings.Contains(body, `"completed_at":`) || !strings.Contains(body, `"by":"hosting-login"`) {
		t.Fatal("missing completion or merge credit")
	}
}

func TestOldMergeCannotFinishCorrection(t *testing.T) {
	fixture := newGitHubMergeFixture(t)
	fixture.github.head, fixture.github.merged = "abc1234", true
	attempt := fixture.followUp(t, "correction")
	check := func() {
		fixture.handler.checkMergedReviews(t.Context(), fixture.manager)
		current, err := fixture.manager.GetThread(fixture.threadID)
		if err != nil || current.Thread.CompletedAt != nil {
			t.Fatal("old result closed correction")
		}
	}
	check()
	fixture.finish(t, attempt, restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "No further changes"})
	check()
}

func TestGitLabMergedReview(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"web_url":"https://%s/group/widget/-/merge_requests/7","iid":7,"project_id":1,"target_project_id":1,"source_project_id":1,"source_branch":"factory/branch","state":"merged","sha":"abc1234","author":{"username":"author"},"merge_user":{"username":"fern"}}`, r.Host)
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	publisher, err := restprovider.NewGitLabPublisher(restprovider.GitLabConfig{BaseURL: server.URL, RootCAs: roots, Token: mergeToken})
	if err != nil {
		t.Fatal(err)
	}
	fixture := newMergeFixture(t, restjobs.ProviderOutcome{Provider: "gitlab", Repository: "group/widget", Number: 7, URL: server.URL + "/group/widget/-/merge_requests/7", Branch: "factory/branch", Commit: "abc1234", State: "open"}, restjobs.StatusSucceeded)
	fixture.handler.config.GitLabReviewer = publisher
	fixture.handler.checkMergedReviews(t.Context(), fixture.manager)
	path := "/v1/threads/" + fixture.threadID
	if body := teammateGet(t, fixture.handler, path, alice).Body.String(); !strings.Contains(body, `"completed_at":`) || !strings.Contains(body, `"by":"fern"`) || strings.Contains(body, `"can_merge":true`) {
		t.Fatal("missing GitLab completion or credit")
	}
	if body := teammateGet(t, fixture.handler, path, mallory).Body.String(); strings.Contains(body, "fern") {
		t.Fatal("teammate saw merge account")
	}
}

func TestMergedReviewSweep(t *testing.T) {
	for _, test := range []struct {
		name, head, reason string
		closed             bool
	}{
		{"matching source", "abc1234", "", false},
		{"later commits", "def5678", "changed", false},
		{"missing source", "", "unknown", false},
		{"closed", "abc1234", "closed", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newGitHubMergeFixture(t)
			fixture.github.head, fixture.github.merged, fixture.github.closed = test.head, !test.closed, test.closed
			fixture.handler.checkMergedReviews(t.Context(), fixture.manager)
			page, err := fixture.manager.ListThreads(t.Context(), 0, 0, 10)
			if err != nil || len(page.Threads) != 1 {
				t.Fatal(err)
			}
			row := page.Threads[0]
			if (restjobs.DeriveThreadState(row) == restjobs.ThreadStateDone) != (test.reason == "") || fixture.github.puts.Load() != 0 {
				t.Fatalf("unexpected board state: %s", restjobs.DeriveThreadState(row))
			}
			snapshot, err := fixture.manager.GetThread(fixture.threadID)
			if err != nil {
				t.Fatal(err)
			}
			reviews := fixture.handler.resultReviews(t.Context(), snapshot.Jobs[0])
			if reviews[0].MergeBlocked != test.reason {
				t.Fatalf("blocked: %q", reviews[0].MergeBlocked)
			}
			if !test.closed && reviews[0].Review.By != "hosting-login" {
				t.Fatal("missing host credit")
			}
		})
	}
}
