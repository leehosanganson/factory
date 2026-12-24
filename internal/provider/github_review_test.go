package restprovider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestGitHubReview(t *testing.T) {
	const open = `{"state":"open","merged":false,"base":{"ref":"main"}}`
	const approved = `{"state":"APPROVED","user":{"login":"Ada"},"submitted_at":"2026-01-02T11:00:00Z"}`
	const changes = `{"state":"CHANGES_REQUESTED","user":{"login":"ada"},"submitted_at":"2026-01-01T10:00:00Z"}`
	const other = `{"state":"CHANGES_REQUESTED","user":{"login":"sam"},"submitted_at":"2026-01-02T10:00:00Z"}`
	for _, tc := range []struct{ name, pr, reviews, want string }{
		{"waiting", open, `[{"state":"COMMENTED"},{"state":"DISMISSED"}]`, `{"state":"waiting","base":"main"}`},
		{"approved", open, `[` + changes + `,` + approved + `,{"state":"COMMENTED"}]`, `{"state":"approved","by":"Ada","at":"2026-01-02T11:00:00Z","base":"main"}`},
		{"changes_requested", open, `[` + changes + `,` + other + `,` + approved + `]`, `{"state":"changes_requested","by":"sam","at":"2026-01-02T10:00:00Z","base":"main"}`},
		{"merged", `{"state":"closed","merged":true,"merged_at":"2026-02-01T10:00:00Z","merged_by":{"login":"Lee"},"base":{"ref":"release/1.0"}}`, "", `{"state":"merged","by":"Lee","at":"2026-02-01T10:00:00Z","base":"release/1.0"}`},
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
				got, err := json.Marshal(p.Review(t.Context(), "example/site", 3))
				if err != nil || string(got) != tc.want {
					t.Fatalf("got %s (%v), want %s", got, err, tc.want)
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
		if p.Review(t.Context(), "example/site", 3) != nil {
			t.Error("unexpected review")
		}
	}
	if calls.Load() != 1 {
		t.Errorf("got %d calls, want one", calls.Load())
	}
}
