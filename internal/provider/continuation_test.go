package restprovider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestContinuationThrottle(t *testing.T) {
	for _, tc := range []struct {
		status                 int
		header, value, message string
		want                   restjobs.Failure
	}{
		{403, "X-RateLimit-Remaining", "0", "", restjobs.FailureReviewLookup},
		{403, "Retry-After", "30", "", restjobs.FailureReviewLookup},
		{403, "", "", "You have exceeded a secondary rate limit.", restjobs.FailureReviewLookup},
		{429, "Retry-After", "30", "", restjobs.FailureReviewLookup},
		{403, "", "", "Forbidden", restjobs.FailureReviewPermission},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tc.header != "" {
				w.Header().Set(tc.header, tc.value)
			}
			w.WriteHeader(tc.status)
			json.NewEncoder(w).Encode(map[string]string{"message": tc.message})
		}))
		g := NewGitHubPublisherWithTokenPushAt(srv.URL, "fake", srv.Client(), nil)
		_, got := g.CheckMovedReview(t.Context(), restjobs.RemotePublicationPolicy{Repository: "acme/widget", PullNumber: 3})
		_, err := g.patchContinuation(t.Context(), PublishRequest{Repository: "acme/widget", PullNumber: 3}, []byte(`{}`))
		srv.Close()
		want := ErrUncertain
		if tc.want == restjobs.FailureReviewPermission {
			want = ReviewRefusal(restjobs.FailureDescriptionPermission)
		}
		if !errors.Is(err, want) {
			t.Errorf("%+v: edit got %v, want %v", tc, err, want)
		}
		if got != tc.want {
			t.Errorf("%+v: got %s", tc, got)
		}
	}
}

func TestContinuationKeepsConcurrentNotes(t *testing.T) {
	r := PublishRequest{JobID: testJobID, Repository: "acme/widget", Branch: JobBranch(testJobID), PreviousCommit: strings.Repeat("a", 40), Commit: strings.Repeat("b", 40), Worktree: "/worktree", BaseBranch: "main", Title: "Fix", Summary: "Verified", PullNumber: 3}
	pr := PullRequest{Number: 3, URL: "https://github.com/acme/widget/pull/3", State: "open", Body: reviewBody("", "old", r.JobID)}
	pr.Head.SHA, pr.Head.Ref, pr.Head.Repo.FullName = r.PreviousCommit, r.Branch, r.Repository
	pr.Base.Ref, pr.Base.Repo.FullName = r.BaseBranch, r.Repository
	const note = "\nReviewer note"
	reads, writes := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.Method {
		case "GET":
			reads++
			json.NewEncoder(w).Encode(pr)
			if reads == 2 { // Just after the post-push snapshot.
				pr.Body += note
			}
		case "PATCH":
			writes++
			var fields map[string]string
			if err := json.NewDecoder(q.Body).Decode(&fields); err != nil {
				t.Error(err)
			}
			pr.Body = fields["body"]
			if writes == 1 {
				if !strings.HasSuffix(pr.Body, note) {
					t.Error("edit lost before write")
				}
				pr.Body = "New intro\n" + strings.TrimSuffix(pr.Body, note)
			}
			json.NewEncoder(w).Encode(pr)
		default:
			t.Errorf("unexpected %s", q.Method)
		}
	}))
	defer srv.Close()
	g := newGitHubPublisher("test", srv.Client(), srv.URL, func(context.Context, string, string, string) error {
		pr.Head.SHA = r.Commit
		return nil
	})
	want := "New intro\n" + reviewBody("", r.Summary, r.JobID) + note
	for range 2 {
		if _, err := g.Publish(t.Context(), r); err != nil || pr.Body != want || writes != 2 {
			t.Fatalf("body=%q writes=%d err=%v", pr.Body, writes, err)
		}
	}
}

func TestContinueGitHubReview(t *testing.T) {
	r := PublishRequest{JobID: testJobID, Repository: "acme/widget", Branch: JobBranch("1c9131bb-2cde-4c9d-aaf3-bcc675e482bb"), PreviousCommit: strings.Repeat("a", 40), Commit: strings.Repeat("b", 40), Worktree: "/private/worktree", BaseBranch: "main", Title: "Fix", Summary: "Verified", PullNumber: 3}
	pr := PullRequest{Number: 3, URL: "https://github.com/acme/widget/pull/3", State: "open"}
	pr.Head.SHA, pr.Head.Ref, pr.Head.Repo.FullName = r.PreviousCommit, r.Branch, r.Repository
	pr.Base.Ref, pr.Base.Repo.FullName = r.BaseBranch, r.Repository
	const before, after = "Human intro  \r\n", "\n\nReview notes  \n"
	pr.Title = "A person edited this title"
	pr.Body = before + reviewBody("Factory title", "old", r.JobID) + after
	patches, pushes := 0, 0
	lost := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path != "/repos/acme/widget/pulls/3" {
			t.Errorf("unexpected URL %s", q.URL.Path)
		}
		switch q.Method {
		case "GET":
		case "PATCH":
			patches++
			var payload map[string]string
			if json.NewDecoder(q.Body).Decode(&payload) != nil || payload["title"] != "" || !strings.HasPrefix(payload["body"], before+"<!-- factory:start -->") || !strings.HasSuffix(payload["body"], "<!-- factory:end -->"+after) || !strings.Contains(payload["body"], r.Summary) {
				t.Error("missing description")
			}
			pr.Body = payload["body"]
			if lost {
				w.WriteHeader(503)
				return
			}
		default:
			t.Errorf("unexpected %s", q.Method)
		}
		json.NewEncoder(w).Encode(pr)
	}))
	defer srv.Close()
	g := newGitHubPublisher("test", srv.Client(), srv.URL, func(_ context.Context, repo, dir, branch string) error {
		if branch != r.Branch {
			t.Error("new branch")
		}
		pushes++
		pr.Head.SHA = r.Commit
		return nil
	})
	original := pr
	for _, body := range []string{"human", "<!-- factory:start -->notes", "<!-- factory:end --><!-- factory:start -->", pr.Body + pr.Body} {
		pr.Body = body
		if _, err := g.Publish(t.Context(), r); err != nil || pr.Body != body || patches != 0 {
			t.Errorf("changed unmarked description: %v", err)
		}
		pr = original
		patches, pushes = 0, 0
	}
	for _, change := range []func(){func() { pr.State = "closed" }, func() { pr.Merged = true }, func() { pr.Head.Repo.FullName = "fork/widget" }, func() { pr.Head.Ref = "" }, func() { pr.Base.Ref = "other" }, func() { pr.Head.SHA = strings.Repeat("e", 40) }} {
		change()
		if _, err := g.Publish(t.Context(), r); !errors.Is(err, ErrPushRefused) || errors.Is(err, ErrUncertain) || pushes+patches != 0 {
			t.Fatal("wrote to an unexpected target")
		}
		pr = original
	}
	out, err := g.Publish(t.Context(), r)
	if err != nil || out.Number != 3 || out.Commit != r.Commit {
		t.Fatalf("first correction: %+v %v", out, err)
	}
	r.JobID = "3c9131bb-2cde-4c9d-aaf3-bcc675e482bb"
	r.PreviousCommit, r.Commit = r.Commit, strings.Repeat("c", 40)
	lost = true
	if _, err := g.Publish(t.Context(), r); !errors.Is(err, ErrUncertain) {
		t.Fatalf("lost answer: %v", err)
	}
	out, err = g.Reconcile(t.Context(), r)
	if err != nil || out.Number != 3 || out.Commit != r.Commit || pushes != 2 || patches != 2 {
		t.Fatalf("recovery: %+v %v, pushes=%d edits=%d", out, err, pushes, patches)
	}
}
