package restapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/server"
)

func TestDashboardOwnerGitHubReview(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	path := "/v1/threads/" + answeredTeammateThread(t, manager, "alice", "widget", "task", restjobs.StatusSucceeded)
	h := newTestHandler(t, manager, nil)
	var calls atomic.Int32
	var deny atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/repos/example/widget/pulls/21":
			fmt.Fprint(w, `{"state":"open","merged":false,"body":"secret details","number":21,"head":{"repo":{"full_name":"example/widget"},"ref":"factory/branch"},"base":{"repo":{"full_name":"example/widget"},"ref":"release/1.x"}}`)
		case "/repos/example/widget/pulls/21/reviews":
			if deny.Load() {
				http.Error(w, "secret error", http.StatusForbidden)
				return
			}
			fmt.Fprint(w, `[{"state":"APPROVED","user":{"login":"Ada"},"submitted_at":"2026-01-02T11:00:00Z"}]`)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer srv.Close()
	h.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(srv.URL, "secret token", srv.Client(), nil)
	view := func(person string, want bool) {
		t.Helper()
		res := teammateGet(t, h, path, restserver.Principal{ID: person, Role: "submitter"})
		body := res.Body.String()
		if res.Code != 200 || !strings.Contains(body, teammateLink) || strings.Contains(body, "secret") || strings.Contains(body, `"review":`) != want || want && !strings.Contains(body, `"review":{"state":"approved","by":"Ada","at":"2026-01-02T11:00:00Z","base":"release/1.x","comparison_unavailable":true}`) {
			t.Fatalf("%s: %d %s", person, res.Code, body)
		}
	}
	view("bob", false)
	if calls.Load() != 0 {
		t.Fatal("teammate caused a lookup")
	}
	view("alice", true)
	view("bob", false)
	view("alice", true)
	if calls.Load() != 2 {
		t.Fatal("expected one cached lookup")
	}
	h.config.GitHubReviewer = nil
	view("alice", false)
	delete(h.config.RepositoryAliases, "widget")
	h.github = &githubConnect{apiBase: srv.URL, client: srv.Client(), token: "secret token", projects: []GitHubProject{{Alias: "widget", Repository: "example/widget"}}}
	deny.Store(true)
	view("alice", false)
	deny.Store(false)
	view("alice", false) // The failed lookup is briefly cached.
	h.github.reviewer = nil
	view("alice", true)
}
