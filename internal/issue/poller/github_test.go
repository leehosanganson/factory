package poller

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	restprovider "github.com/leehosanganson/factory/internal/provider"
)

const issueListBody = `[{"id":1,"number":3,"title":"Issue","body":"body","state":"open","html_url":"https://github.com/acme/repo/issues/3","updated_at":"2026-01-01T00:00:00Z","labels":[{"name":"needs work"}]},{"id":2,"number":4,"title":"PR","body":"","state":"open","html_url":"https://github.com/acme/repo/issues/4","updated_at":"2026-01-01T00:00:00Z","pull_request":{"url":"x"},"labels":[{"name":"needs work"}]},{"id":3,"number":5,"title":"Other","body":"","state":"open","html_url":"https://github.com/acme/repo/issues/5","updated_at":"2026-01-01T00:00:00Z","labels":[{"name":"Needs work"}]}]`

func newTestGitHub(t *testing.T, token string, handler http.HandlerFunc) *GitHub {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return newGitHub(token, server.URL, &http.Client{Timeout: 5 * time.Second, CheckRedirect: refuseRedirect})
}

func TestManualReportIgnoresCommentTime(t *testing.T) {
	entry := githubIssue{ID: 1, Number: 3, Title: "Issue", State: "open", URL: "https://github.com/acme/repo/issues/3", UpdatedAt: time.Unix(1, 0)}
	first, task, err := entry.report("acme/repo")
	if err != nil {
		t.Fatal(err)
	}
	entry.UpdatedAt = time.Unix(2, 0)
	second, next, err := entry.report("acme/repo")
	if err != nil || first.Version != second.Version || next != task {
		t.Fatal("timestamp alone invalidated the review", err)
	}
}

func TestNewGitHubUsesTheProviderAPIOrigin(t *testing.T) {
	client, err := NewGitHub("token")
	if err != nil || client.origin != restprovider.GitHubAPIOrigin {
		t.Fatalf("origin=%q err=%v, want %q", client.origin, err, restprovider.GitHubAPIOrigin)
	}
}

func TestGitHubIssueAddress(t *testing.T) {
	g := newTestGitHub(t, "test", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(issueListBody))
	})
	issues, _, err := g.OpenIssues(t.Context(), "Acme/Repo", 1)
	if err != nil || len(issues) != 2 || issues[0].Repository != "acme/repo" {
		t.Errorf("mixed case page: %v, %d issues", err, len(issues))
	}
	for _, address := range []string{
		"https://github.com/other/Repo/issues/3", "https://github.com/acme/repo/issues/4",
		"https://github.com/acme/repo/issues/3?x", "https://github.com/acme/repo/ISSUES/3",
		"https://github.com.evil.example/acme/repo/issues/3", "http://github.com/acme/repo/issues/3",
	} {
		if validIssueURL(address, "Acme/Repo", 3) {
			t.Errorf("accepted %q", address)
		}
	}
}

func TestGitHubCandidatesQueryOpenIssuesWithExactLabelAndPage(t *testing.T) {
	calls := 0
	client := newTestGitHub(t, "scoped-token", func(w http.ResponseWriter, r *http.Request) {
		calls++
		query := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/repos/acme/repo/issues" || query.Get("state") != "open" || query.Get("labels") != "needs work" || query.Get("per_page") != "10" || query.Get("page") != "2" {
			t.Errorf("unexpected list request: %s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
		}
		if r.Header.Get("Authorization") != "Bearer scoped-token" || r.Header.Get("Accept") != "application/vnd.github+json" {
			t.Errorf("unexpected headers: %v", r.Header)
		}
		_, _ = w.Write([]byte(issueListBody))
	})
	items, err := client.Candidates(context.Background(), "acme/repo", "needs work", 10, 2)
	if err != nil || calls != 1 || len(items.Issues) != 1 || items.Issues[0].Number != 3 || items.HasNext {
		t.Fatalf("items=%+v calls=%d err=%v", items, calls, err)
	}
}

func TestGitHubCandidatesReportNextPageWhenThePageIsFull(t *testing.T) {
	client := newTestGitHub(t, "token", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":1,"number":3,"title":"A","state":"open","html_url":"https://github.com/acme/repo/issues/3","updated_at":"2026-01-01T00:00:00Z","labels":[{"name":"ready"}]},{"id":2,"number":4,"title":"B","state":"open","html_url":"https://github.com/acme/repo/issues/4","updated_at":"2026-01-01T00:00:00Z","labels":[{"name":"ready"}]}]`))
	})
	items, err := client.Candidates(context.Background(), "acme/repo", "ready", 2, 1)
	if err != nil || len(items.Issues) != 2 || !items.HasNext {
		t.Fatalf("items=%+v err=%v, want a full page with HasNext", items, err)
	}
}

func TestGitHubRefetchRejectsPRAndRemoveUsesEscapedExactLabel(t *testing.T) {
	deletes := 0
	client := newTestGitHub(t, "token", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/repo/issues/2":
			_, _ = w.Write([]byte(`{"id":1,"number":2,"title":"PR","state":"open","html_url":"https://github.com/acme/repo/issues/2","updated_at":"2026-01-01T00:00:00Z","pull_request":{"url":"x"}}`))
		case r.Method == http.MethodDelete && r.URL.EscapedPath() == "/repos/acme/repo/issues/2/labels/needs%20work":
			deletes++
			_, _ = w.Write([]byte(`[]`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.EscapedPath())
			w.WriteHeader(http.StatusNotFound)
		}
	})
	if _, _, isPR, err := client.GetIssue(context.Background(), "acme/repo", 2); err != nil || !isPR {
		t.Fatalf("PR refetch=(%t,%v)", isPR, err)
	}
	if err := client.RemoveLabel(context.Background(), "acme/repo", 2, "needs work"); err != nil || deletes != 1 {
		t.Fatalf("remove err=%v deletes=%d", err, deletes)
	}
}

func TestGitHubStatusErrorsKeepOnlyTheirAccessClass(t *testing.T) {
	const token = "secret-token-value"
	tests := []struct {
		name   string
		status int
		header map[string]string
		want   error
	}{
		{name: "401 is a rejected token", status: http.StatusUnauthorized, want: ErrGitHubUnauthorized},
		{name: "plain 403 is missing Issues permission", status: http.StatusForbidden, want: ErrIssuesForbidden},
		{name: "403 with X-RateLimit-Remaining 0 is a rate limit", status: http.StatusForbidden, header: map[string]string{"X-RateLimit-Remaining": "0"}, want: ErrGitHubRateLimited},
		{name: "403 with Retry-After is a rate limit", status: http.StatusForbidden, header: map[string]string{"Retry-After": "60"}, want: ErrGitHubRateLimited},
		{name: "429 is a rate limit", status: http.StatusTooManyRequests, want: ErrGitHubRateLimited},
		{name: "500 has no access class", status: http.StatusInternalServerError},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := newTestGitHub(t, token, func(w http.ResponseWriter, r *http.Request) {
				for key, value := range test.header {
					w.Header().Set(key, value)
				}
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte("provider echoes " + token))
			})
			_, err := client.Candidates(context.Background(), "acme/repo", "ready", 10, 1)
			if err == nil {
				t.Fatal("status error was not reported")
			}
			for _, class := range []error{ErrIssuesForbidden, ErrGitHubUnauthorized, ErrGitHubRateLimited} {
				if errors.Is(err, class) != (test.want == class) {
					t.Fatalf("errors.Is(%v) = %t, want class %v: %v", class, errors.Is(err, class), test.want, err)
				}
			}
			if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "provider echoes") {
				t.Fatalf("token or body leaked: %v", err)
			}
		})
	}
}

func TestGitHubDoesNotFollowRedirectsWithTheToken(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("redirect target received a request with Authorization=%q", r.Header.Get("Authorization"))
	}))
	t.Cleanup(other.Close)
	client := newTestGitHub(t, "token", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	})
	if _, err := client.Candidates(context.Background(), "acme/repo", "ready", 10, 1); err == nil {
		t.Fatal("redirect was accepted")
	}
}

func TestGitHubResponseIsBoundedAndTransportErrorsAreGeneric(t *testing.T) {
	large := newTestGitHub(t, "token", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", githubResponseLimit+1)))
	})
	if _, err := large.do(context.Background(), http.MethodGet, "/repos/acme/repo/issues", nil); err == nil || err.Error() != "GitHub response too large" {
		t.Fatalf("oversized response err=%v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closed := newGitHub("private-token", server.URL, &http.Client{Timeout: time.Second})
	server.Close()
	_, err := closed.Candidates(context.Background(), "acme/repo", "ready", 10, 1)
	if err == nil || strings.Contains(err.Error(), "private-token") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("transport error leaked detail: %v", err)
	}
}

func TestGitHubCandidateResponseRejectsPullRequestNullMarker(t *testing.T) {
	client := newTestGitHub(t, "token", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":1,"number":2,"title":"Issue","state":"open","html_url":"https://github.com/acme/repo/issues/2","updated_at":"2026-01-01T00:00:00Z","pull_request":null,"labels":[{"name":"ready"}]}]`))
	})
	items, err := client.Candidates(context.Background(), "acme/repo", "ready", 10, 1)
	if err != nil || len(items.Issues) != 1 || items.HasNext {
		t.Fatalf("candidate with null PR marker rejected: items=%v err=%v", items, err)
	}
}
