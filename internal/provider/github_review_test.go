package restprovider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReviewLarge(t *testing.T) {
	for _, behind := range []int{0, 1} {
		t.Run(fmt.Sprint(behind), func(t *testing.T) {
			var lists atomic.Int32
			base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("per_page") != "1" {
					t.Error("large page")
				}
				if r.URL.Query().Get("page") == "2" {
					fmt.Fprintf(w, `{"behind_by":%d}`, behind)
					return
				}
				lists.Add(1)
				fmt.Fprintf(w, `{"behind_by":%d,"files":[{"filename":"large","patch":%q}]}`, behind, strings.Repeat("a", 1<<20))
			}))
			defer srv.Close()
			p := NewGitHubPublisherWithTokenPushAt(srv.URL, "test-token", srv.Client(), nil)
			fit := true
			got := p.compareReview(t.Context(), srv.URL+"/repos/example/site/pulls/3", base, head, &fit)
			if (behind == 0 && got != current) || (behind > 0 && got != unavailable) || int(lists.Load()) != behind {
				t.Fatal(got, lists.Load())
			}
		})
	}
}

func TestReviewKnownConflict(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected comparison for known conflict: %s", r.URL.Path)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	p := NewGitHubPublisherWithTokenPushAt(srv.URL, "test-token", srv.Client(), nil)
	mergeable := false
	if got := p.compareReview(t.Context(), srv.URL+"/repos/example/site/pulls/3", strings.Repeat("a", 40), strings.Repeat("b", 40), &mergeable); got != current {
		t.Fatalf("known conflict lost its normal recovery: %v", got)
	}
}

func TestReviewOverlap(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	file := `{"filename":"map.ts","status":"modified"}`
	rename := `{"filename":"new.ts","previous_filename":"map.ts","status":"renamed"}`
	long := fmt.Sprintf(`{"filename":%q,"status":"modified"}`, strings.Repeat("a", 240))
	for _, tc := range []struct {
		name, ticket, project, fit string
		update, incomplete         bool
	}{
		{"empty", "", "", "true", false, false},
		{"other", file, `{"filename":"other.ts","status":"added"}`, "true", false, false},
		{"missing ticket status", `{"filename":"new.ts"}`, file, "true", false, true},
		{"missing project status", file, `{"filename":"new.ts"}`, "true", false, true},
		{"unknown ticket status", `{"filename":"new.ts","status":"other"}`, file, "true", false, true},
		{"unknown project status", file, `{"filename":"new.ts","status":"other"}`, "true", false, true},
		{"incomplete ticket rename", `{"filename":"new.ts","status":"renamed"}`, file, "true", false, true},
		{"incomplete project rename", file, `{"filename":"new.ts","status":"renamed"}`, "true", false, true},
		{"long", long, long, "true", true, false},
		{"shared", file, file, "true", true, false},
		{"rename ticket", rename, file, "true", true, false},
		{"rename project", file, rename, "true", true, false},
		{"deleted", file, `{"filename":"map.ts","status":"removed"}`, "true", true, false},
		{"conflict", file, file, "false", false, false},
		{"unknown fit", file, "", "null", false, true},
		{"failed", file, "error", "true", false, true},
		{"limit", strings.Repeat(file+",", 299) + file, "", "true", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/example/site/pulls/3":
					fmt.Fprintf(w, `{"state":"open","merged":false,"mergeable":%s,"base":{"sha":%q},"head":{"sha":%q}}`, tc.fit, base, head)
				case "/repos/example/site/pulls/3/reviews":
					fmt.Fprint(w, "[]")
				case "/repos/example/site/compare/" + base + "..." + head:
					fmt.Fprintf(w, `{"behind_by":1,"files":[%s]}`, tc.ticket)
				case "/repos/example/site/compare/" + head + "..." + base:
					fmt.Fprintf(w, `{"behind_by":1,"files":[%s]}`, tc.project)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			p := NewGitHubPublisherWithTokenPushAt(srv.URL, "test-token", srv.Client(), nil)
			got := p.Review(t.Context(), "example/site", 3, "run")
			if got == nil || got.Behind != tc.update || got.ComparisonUnavailable != tc.incomplete {
				t.Fatalf("review: %+v", got)
			}
		})
	}
}

func TestGitHubReview(t *testing.T) {
	const open = `{"state":"open","merged":false,"base":{"ref":"main"}}`
	const approved = `{"state":"APPROVED","user":{"login":"Ada"},"submitted_at":"2026-01-02T11:00:00Z"}`
	const changes = `{"state":"CHANGES_REQUESTED","user":{"login":"ada"},"submitted_at":"2026-01-01T10:00:00Z"}`
	const other = `{"state":"CHANGES_REQUESTED","user":{"login":"sam"},"submitted_at":"2026-01-02T10:00:00Z"}`
	for _, tc := range []struct{ name, pr, reviews, want string }{
		{"waiting", open, `[{"state":"COMMENTED"},{"state":"DISMISSED"}]`, `{"state":"waiting","base":"main","comparison_unavailable":true}`},
		{"approved", open, `[` + changes + `,` + approved + `,{"state":"COMMENTED"}]`, `{"state":"approved","by":"Ada","at":"2026-01-02T11:00:00Z","base":"main","comparison_unavailable":true}`},
		{"changes_requested", open, `[` + changes + `,` + other + `,` + approved + `]`, `{"state":"changes_requested","by":"sam","at":"2026-01-02T10:00:00Z","base":"main","comparison_unavailable":true}`},
		{"merged", `{"state":"closed","merged":true,"head":{"sha":"abc1234"},"merge_commit_sha":"def5678","merged_at":"2026-02-01T10:00:00Z","merged_by":{"login":"Lee"},"base":{"ref":"release/1.0"}}`, "", `{"state":"merged","by":"Lee","at":"2026-02-01T10:00:00Z","base":"release/1.0"}`},
		{"anonymous", `{"state":"closed","merged":true,"user":{"login":"Author"},"merged_by":null,"merge_commit_sha":"def5678"}`, "", `{"state":"merged"}`},
		{"closed", `{"state":"closed","merged":false,"base":{"ref":"main"}}`, "", `{"state":"closed","base":"main"}`},
		{"no_branch", `{"state":"closed","merged":false}`, "", `{"state":"closed"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test-token" {
					t.Error("expected authenticated GET")
				}
				switch r.URL.Path {
				case "/repos/example/site/pulls/3":
					fmt.Fprint(w, tc.pr)
				case "/repos/example/site/pulls/3/reviews":
					fmt.Fprint(w, tc.reviews)
				default:
					t.Errorf("unexpected request: %s", r.URL)
				}
			}))
			defer srv.Close()
			p := NewGitHubPublisherWithTokenPushAt(srv.URL, "test-token", srv.Client(), nil)
			for range 2 {
				review := p.Review(t.Context(), "example/site", 3, "run-1")
				got, err := json.Marshal(review)
				if err != nil || string(got) != tc.want {
					t.Fatalf("got %s (%v), want %s", got, err, tc.want)
				}
				if tc.name == "merged" && review.Head != "abc1234" || tc.name == "anonymous" && review.Head != "" {
					t.Fatalf("unexpected source head: %q", review.Head)
				}
			}
			want := int32(1)
			if tc.reviews != "" {
				want++
			}
			if calls.Load() != want {
				t.Errorf("got %d calls, want %d", calls.Load(), want)
			}
		})
	}
}

func TestConcurrentReview(t *testing.T) {
	for _, fresh := range []bool{false, true} {
		var calls atomic.Int32
		started, release := make(chan struct{}), make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				close(started)
				<-release
				fmt.Fprint(w, `{"state":"closed","merged":false}`)
				return
			}
			fmt.Fprint(w, `{"state":"closed","merged":true}`)
		}))
		p := NewGitHubPublisherWithTokenPushAt(srv.URL, "test-token", srv.Client(), nil)
		read := func() *PullRequestReview { return p.Review(t.Context(), "example/site", 3, "run-1") }
		done := make(chan *PullRequestReview, 1)
		go func() { done <- read() }()
		<-started
		if fresh {
			got := p.ReviewFresh(t.Context(), "example/site", 3, "run-1")
			close(release)
			<-done
			if got == nil || got.State != "merged" || read().State != "merged" || calls.Load() != 2 {
				t.Error("old read replaced fresh review")
			}
		} else {
			time.AfterFunc(50*time.Millisecond, func() { close(release) })
			got := read()
			<-done
			if got == nil || got.State != "closed" || calls.Load() != 1 {
				t.Error("simultaneous opens did not share one read")
			}
		}
		srv.Close()
	}
}

func TestGitHubReviewUnavailable(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-r.Context().Done()
	}))
	defer srv.Close()
	client := srv.Client()
	client.Timeout = 100 * time.Millisecond
	for _, token := range []string{"", "test-token"} {
		p := NewGitHubPublisherWithTokenPushAt(srv.URL, token, client, nil)
		for range 2 {
			if p.Review(t.Context(), "example/site", 3, "run-1") != nil {
				t.Error("unexpected review")
			}
		}
	}
	if calls.Load() != 1 {
		t.Errorf("got %d calls, want one", calls.Load())
	}
}
