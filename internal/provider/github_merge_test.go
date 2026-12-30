package restprovider

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const mergeTestToken = "ghp_secretmergetoken"

const openPR = `{"state":"open","merged":false,"mergeable_state":"%s","base":{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"head":{"sha":"0123456789abcdef"}}`

type mergeCall struct {
	Method, Path, Auth string
	Body               map[string]string
}

// mergeServer serves the pull request, the repository settings and one merge
// response per PUT, in order, and records each request.
type mergeServer struct {
	t      *testing.T
	pr     string
	repo   string
	merges []func(http.ResponseWriter)
	mu     sync.Mutex
	calls  []mergeCall
}

func (m *mergeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	call := mergeCall{Method: r.Method, Path: r.URL.Path, Auth: r.Header.Get("Authorization")}
	if r.Method == http.MethodPut {
		data, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(data, &call.Body); err != nil {
			m.t.Errorf("merge body: %v", err)
		}
	}
	m.mu.Lock()
	m.calls = append(m.calls, call)
	puts := 0
	for _, c := range m.calls {
		if c.Method == http.MethodPut {
			puts++
		}
	}
	pr, repo := m.pr, m.repo
	m.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/repos/example/site/pulls/3":
		fmt.Fprint(w, pr)
	case r.Method == http.MethodGet && r.URL.Path == "/repos/example/site/pulls/3/reviews":
		fmt.Fprint(w, `[]`)
	case r.URL.Path == "/repos/example/site/compare/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa...0123456789abcdef":
		fmt.Fprint(w, `{"behind_by":0}`)
	case r.Method == http.MethodGet && r.URL.Path == "/repos/example/site":
		fmt.Fprint(w, repo)
	case r.Method == http.MethodPut && r.URL.Path == "/repos/example/site/pulls/3/merge" && puts <= len(m.merges):
		m.merges[puts-1](w)
	default:
		m.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusTeapot)
	}
}

func (m *mergeServer) puts() []mergeCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	var puts []mergeCall
	for _, c := range m.calls {
		if c.Method == http.MethodPut {
			puts = append(puts, c)
		}
	}
	return puts
}

func respond(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}
}

func newMergeTest(t *testing.T, m *mergeServer) *GitHubPublisher {
	m.t = t
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	return NewGitHubPublisherWithTokenPushAt(srv.URL, mergeTestToken, srv.Client(), nil)
}

func TestGitHubMergeSquash(t *testing.T) {
	m := &mergeServer{pr: fmt.Sprintf(openPR, "clean"), merges: []func(http.ResponseWriter){
		respond(200, `{"sha":"abc123","merged":true,"message":"Pull Request successfully merged"}`),
	}}
	p := newMergeTest(t, m)
	got, err := p.Merge(t.Context(), "example/site", 3, "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if got != (MergeResult{Method: "squash", SHA: "abc123"}) {
		t.Errorf("got %+v", got)
	}
	puts := m.puts()
	if len(puts) != 1 {
		t.Fatalf("got %d merge requests, want 1", len(puts))
	}
	if puts[0].Auth != "Bearer "+mergeTestToken || puts[0].Body["merge_method"] != "squash" || puts[0].Body["sha"] != "0123456789abcdef" {
		t.Errorf("merge request %+v", puts[0])
	}
}

func TestGitHubMergeOmitsEmptySHA(t *testing.T) {
	m := &mergeServer{pr: fmt.Sprintf(openPR, "clean"), merges: []func(http.ResponseWriter){
		respond(200, `{"sha":"abc123","merged":true}`),
	}}
	if _, err := newMergeTest(t, m).Merge(t.Context(), "example/site", 3, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.puts()[0].Body["sha"]; ok {
		t.Error("empty expected head SHA was sent")
	}
}

func TestGitHubMergeAlreadyMerged(t *testing.T) {
	m := &mergeServer{pr: `{"state":"closed","merged":true,"merge_commit_sha":"def456"}`}
	got, err := newMergeTest(t, m).Merge(t.Context(), "example/site", 3, "")
	if err != nil || got != (MergeResult{AlreadyMerged: true, SHA: "def456"}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if len(m.puts()) != 0 {
		t.Error("merge request sent for a merged pull request")
	}
}

func TestGitHubMergeClosed(t *testing.T) {
	m := &mergeServer{pr: `{"state":"closed","merged":false}`}
	_, err := newMergeTest(t, m).Merge(t.Context(), "example/site", 3, "")
	if !errors.Is(err, ErrMergeClosed) {
		t.Fatalf("got %v", err)
	}
	if len(m.puts()) != 0 {
		t.Error("merge request sent for a closed pull request")
	}
}

func TestGitHubMergeSquashFallback(t *testing.T) {
	for _, tc := range []struct{ repo, want string }{
		{`{"allow_squash_merge":false,"allow_merge_commit":true,"allow_rebase_merge":true}`, "merge"},
		{`{"allow_squash_merge":false,"allow_merge_commit":false,"allow_rebase_merge":true}`, "rebase"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			m := &mergeServer{pr: fmt.Sprintf(openPR, "clean"), repo: tc.repo, merges: []func(http.ResponseWriter){
				respond(405, `{"message":"Squash merges are not allowed on this repository."}`),
				respond(200, `{"sha":"abc123","merged":true}`),
			}}
			got, err := newMergeTest(t, m).Merge(t.Context(), "example/site", 3, "0123456789abcdef")
			if err != nil || got.Method != tc.want {
				t.Fatalf("got %+v, %v", got, err)
			}
			puts := m.puts()
			if len(puts) != 2 || puts[1].Body["merge_method"] != tc.want || puts[1].Body["sha"] != "0123456789abcdef" {
				t.Errorf("merge requests %+v", puts)
			}
		})
	}
}

func TestGitHubMergeFallbackChecksTheNewBase(t *testing.T) {
	const pr = `{"state":"open","merged":false,"base":{"ref":"%s"}}`
	m := &mergeServer{pr: fmt.Sprintf(pr, "main"), repo: `{"allow_merge_commit":true}`}
	m.merges = []func(http.ResponseWriter){func(w http.ResponseWriter) {
		m.mu.Lock()
		m.pr = fmt.Sprintf(pr, "release")
		m.mu.Unlock()
		respond(405, `{"message":"Squash merges are not allowed on this repository."}`)(w)
	}}
	moved := errors.New("base changed")
	_, err := newMergeTest(t, m).MergeIf(t.Context(), "example/site", 3, "", func(base, _ string) error {
		if base != "main" {
			return moved
		}
		return nil
	})
	if !errors.Is(err, moved) {
		t.Fatalf("got %v", err)
	}
	if len(m.puts()) != 1 {
		t.Errorf("got %d merge requests, want 1", len(m.puts()))
	}
}

func TestGitHubMergeFallsBackOnlyOnce(t *testing.T) {
	notAllowed := respond(405, `{"message":"Merge commits are not allowed on this repository."}`)
	m := &mergeServer{pr: fmt.Sprintf(openPR, "clean"), repo: `{"allow_merge_commit":true}`, merges: []func(http.ResponseWriter){
		respond(405, `{"message":"Squash merges are not allowed on this repository."}`), notAllowed, notAllowed,
	}}
	_, err := newMergeTest(t, m).Merge(t.Context(), "example/site", 3, "")
	if !errors.Is(err, ErrMergeRefused) {
		t.Fatalf("got %v", err)
	}
	if len(m.puts()) != 2 {
		t.Errorf("got %d merge requests, want 2", len(m.puts()))
	}
}

func TestGitHubMergeNoAllowedFallback(t *testing.T) {
	m := &mergeServer{pr: fmt.Sprintf(openPR, "clean"), repo: `{"allow_squash_merge":false}`, merges: []func(http.ResponseWriter){
		respond(405, `{"message":"Squash merges are not allowed on this repository."}`),
	}}
	if _, err := newMergeTest(t, m).Merge(t.Context(), "example/site", 3, ""); !errors.Is(err, ErrMergeRefused) {
		t.Fatalf("got %v", err)
	}
}

func TestGitHubMergeRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		status      int
		body        string
		want        error
	}{
		{"checks failing", "blocked", 405, `{"message":"Required status check \"ci\" is failing."}`, ErrMergeChecksFailed},
		{"checks pending", "blocked", 405, `{"message":"Required status check \"ci\" is expected."}`, ErrMergeChecksPending},
		{"review required", "blocked", 405, `{"message":"At least 1 approving review is required by reviewers with write access."}`, ErrMergeReviewRequired},
		{"not mergeable dirty", "dirty", 405, `{"message":"Pull Request is not mergeable"}`, ErrMergeConflict},
		{"not mergeable behind", "behind", 405, `{"message":"Pull Request is not mergeable"}`, ErrMergeBehind},
		{"not mergeable unstable", "unstable", 405, `{"message":"Pull Request is not mergeable"}`, ErrMergeChecksFailed},
		{"conflict", "clean", 409, `{"message":"Merge conflict"}`, ErrMergeConflict},
		{"head changed", "clean", 409, `{"message":"Head branch was modified. Review and try the merge again."}`, ErrMergeHeadChanged},
		{"shared wording stays a conflict", "clean", 409, `{"message":"Branch shared with another merge"}`, ErrMergeConflict},
		{"head sha mismatch", "clean", 409, `{"message":"Head sha does not match the expected value"}`, ErrMergeHeadChanged},
		{"forbidden", "clean", 403, `{"message":"Resource not accessible by integration"}`, ErrMergeNotPermitted},
		{"not found", "clean", 404, `{"message":"Not Found"}`, ErrMergeNotPermitted},
		{"server error", "clean", 502, `<html>bad gateway</html>`, ErrMergeUnavailable},
		{"unconfirmed", "clean", 200, `{"merged":false}`, ErrMergeUnavailable},
		{"invalid", "clean", 422, `{"message":"Validation Failed"}`, ErrMergeRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &mergeServer{pr: fmt.Sprintf(openPR, tc.state), merges: []func(http.ResponseWriter){respond(tc.status, tc.body)}}
			_, err := newMergeTest(t, m).Merge(t.Context(), "example/site", 3, "0123456789abcdef")
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if strings.Contains(err.Error(), "<html>") {
				t.Errorf("raw body leaked into %q", err)
			}
			if len(m.puts()) != 1 {
				t.Errorf("got %d merge requests, want 1", len(m.puts()))
			}
		})
	}
}

func TestGitHubMergePullRequestReadFails(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   error
	}{{403, ErrMergeNotPermitted}, {404, ErrMergeNotPermitted}, {503, ErrMergeUnavailable}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected %s", r.Method)
			}
			w.WriteHeader(tc.status)
		}))
		p := NewGitHubPublisherWithTokenPushAt(srv.URL, mergeTestToken, srv.Client(), nil)
		if _, err := p.Merge(t.Context(), "example/site", 3, ""); !errors.Is(err, tc.want) {
			t.Errorf("HTTP %d: got %v, want %v", tc.status, err, tc.want)
		}
		srv.Close()
	}
}

func TestGitHubMergeTransportFailure(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	p := NewGitHubPublisherWithTokenPushAt(srv.URL, mergeTestToken, srv.Client(), nil)
	if _, err := p.Merge(t.Context(), "example/site", 3, ""); !errors.Is(err, ErrMergeUnavailable) {
		t.Fatalf("got %v", err)
	}
}

func TestGitHubMergeInvalidRequest(t *testing.T) {
	p := NewGitHubPublisherWithTokenPushAt("http://127.0.0.1:1", mergeTestToken, nil, nil)
	for _, tc := range []struct {
		repo   string
		number int
		sha    string
	}{{"../site", 3, ""}, {"example/site", 0, ""}, {"example/site", 3, "not-a-sha"}} {
		if _, err := p.Merge(t.Context(), tc.repo, tc.number, tc.sha); err == nil || errors.Is(err, ErrMergeUnavailable) {
			t.Errorf("%+v: got %v", tc, err)
		}
	}
}

func TestGitHubMergeRefreshesReview(t *testing.T) {
	m := &mergeServer{pr: fmt.Sprintf(openPR, "clean"), merges: []func(http.ResponseWriter){
		respond(200, `{"sha":"abc123","merged":true}`),
	}}
	p := newMergeTest(t, m)
	if review := p.Review(t.Context(), "example/site", 3, "run-1"); review == nil || review.State != "waiting" {
		t.Fatalf("review before merge: %+v", review)
	}
	if _, err := p.Merge(t.Context(), "example/site", 3, ""); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.pr = `{"state":"closed","merged":true,"merged_by":{"login":"Lee"}}`
	m.mu.Unlock()
	if review := p.Review(t.Context(), "example/site", 3, "run-1"); review == nil || review.State != "merged" {
		t.Fatalf("review after merge: %+v", review)
	}
}

func TestGitHubMergeErrorsOmitToken(t *testing.T) {
	echo := `{"message":"bad credentials ` + mergeTestToken + `"}`
	for _, status := range []int{401, 403, 405, 409, 422, 500} {
		m := &mergeServer{pr: fmt.Sprintf(openPR, "blocked"), merges: []func(http.ResponseWriter){respond(status, echo)}}
		_, err := newMergeTest(t, m).Merge(t.Context(), "example/site", 3, "")
		if err == nil || strings.Contains(err.Error(), mergeTestToken) {
			t.Errorf("HTTP %d: error %v", status, err)
		}
	}
}
