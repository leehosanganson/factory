package restprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestConfirmGitHubPush(t *testing.T) {
	for _, tc := range []struct {
		name           string
		staleAt, count int
		other          string
	}{
		{"immediate", 0, 0, ""}, {"first read", 2, 2, ""}, {"before patch", 3, 1, ""}, {"after slow patch", 4, 1, ""},
		{"someone else pushed", 2, 1, strings.Repeat("d", 40)}, {"empty head", 2, 1, "empty"}, {"permission", 2, 1, "403"}, {"lookup failure", 2, 1, "503"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := PublishRequest{JobID: testJobID, Repository: "acme/widget", Branch: JobBranch(testJobID), PreviousCommit: strings.Repeat("a", 40), Commit: strings.Repeat("b", 40), Worktree: "/worktree", BaseBranch: "main", Title: "Fix", Summary: "Verified", PullNumber: 3}
			pr := PullRequest{Number: 3, URL: "https://github.com/acme/widget/pull/3", State: "open", Body: reviewBody("", "old", "earlier")}
			pr.Base.SHA = continuationBase(t, &r)
			pr.Head.Ref, pr.Head.Repo.FullName = r.Branch, r.Repository
			pr.Base.Ref, pr.Base.Repo.FullName = r.BaseBranch, r.Repository
			note := strings.Repeat("x", 5000)
			reads, pushes, patches := 0, 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				pr.Head.SHA = r.Commit
				switch q.Method {
				case "GET":
					reads++
					if reads == 1 || reads >= tc.staleAt && reads < tc.staleAt+tc.count {
						pr.Head.SHA = r.PreviousCommit
						if reads > 1 {
							switch tc.other {
							case "403":
								w.WriteHeader(403)
								return
							case "503":
								w.WriteHeader(503)
								return
							case "empty":
								pr.Head.SHA = ""
							case "":
							default:
								pr.Head.SHA = tc.other
							}
						}
					} else if patches == 0 {
						pr.Body = reviewBody("", "old", "earlier") + note
					}
				case "PATCH":
					patches++
					var fields map[string]string
					if json.NewDecoder(q.Body).Decode(&fields) != nil || !strings.HasSuffix(fields["body"], note) {
						t.Error("lost edit")
					}
					pr.Body = fields["body"]
					time.Sleep(30 * time.Millisecond)
				default:
					t.Errorf("unexpected %s", q.Method)
				}
				json.NewEncoder(w).Encode(pr)
			}))
			defer srv.Close()
			g := newGitHubPublisher("test", srv.Client(), srv.URL, func(context.Context, string, string, string) error { pushes++; return nil })
			out, err := g.Publish(t.Context(), r)
			if tc.other != "" {
				if !errors.Is(err, ErrUncertain) || reads != 2 || pushes != 1 || patches != 0 {
					t.Fatalf("unexpected retry: %v %d %d %d", err, reads, pushes, patches)
				}
			} else if err != nil || out.Commit != r.Commit || reads != 4+tc.count || pushes != 1 || patches != 1 {
				t.Fatalf("err=%v reads=%d pushes=%d patches=%d", err, reads, pushes, patches)
			}
		})
	}
}

func TestConfirmPushBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var reads []time.Duration
		err := confirmPush(t.Context(), start.Add(confirmWindow), func(context.Context) error {
			reads = append(reads, time.Since(start))
			return errPreviousHead
		})
		if !errors.Is(err, ErrUncertain) || time.Since(start) != 20*time.Second || len(reads) != 9 || reads[1] != 250*time.Millisecond || reads[2] != 750*time.Millisecond {
			t.Fatalf("elapsed %s reads %v err %v", time.Since(start), reads, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		start = time.Now()
		err = confirmPush(ctx, start.Add(confirmWindow), func(context.Context) error { cancel(); return errPreviousHead })
		if err != ErrUncertain || time.Since(start) != 0 {
			t.Fatal("waited after cancellation")
		}
	})
}

func TestConfirmAfterHeadOutlastsDescriptionEdit(t *testing.T) {
	r := PublishRequest{JobID: testJobID, Repository: "acme/widget", Branch: JobBranch(testJobID), PreviousCommit: strings.Repeat("a", 40), Commit: strings.Repeat("b", 40), Worktree: "/worktree", BaseBranch: "main", Title: "Fix", Summary: "Verified", PullNumber: 3}
	pr := PullRequest{Number: 3, URL: "https://github.com/acme/widget/pull/3", State: "open", Body: reviewBody("", "old", "earlier")}
	pr.Head.Ref, pr.Head.Repo.FullName, pr.Head.SHA = r.Branch, r.Repository, r.Commit
	pr.Base.Ref, pr.Base.Repo.FullName = r.BaseBranch, r.Repository
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Method != "GET" {
			t.Errorf("unexpected %s", q.Method)
		}
		json.NewEncoder(w).Encode(pr)
	}))
	defer srv.Close()
	g := newGitHubPublisher("test", srv.Client(), srv.URL, nil)
	if out, err := g.Reconcile(t.Context(), r); err != nil || out.Commit != r.Commit {
		t.Fatalf("exact new head with earlier text: %v", err)
	}
	r.PreviousCommit = r.Commit
	if _, err := g.Reconcile(t.Context(), r); err == nil {
		t.Fatal("unmodified head without job marker was accepted")
	}
}

func TestConfirmDescriptionResponse(t *testing.T) {
	for _, host := range []string{"github", "gitlab"} {
		check := func(code int, header http.Header, want error) {
			t.Run(fmt.Sprintf("%s/%d", host, code), func(t *testing.T) {
				client := &http.Client{Transport: providerRoundTripperFunc(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: code, Header: header, Body: io.NopCloser(strings.NewReader("private detail"))}, nil
				})}
				var err error
				if host == "github" {
					g := newGitHubPublisher("test", client, "https://example.org", nil)
					_, err = g.patchContinuation(t.Context(), PublishRequest{Repository: "acme/widget", PullNumber: 3}, []byte("{}"))
				} else {
					g := GitLabPublisher{client: client}
					err = g.doJSON(t.Context(), http.MethodPut, "https://example.org", []byte("{}"), nil)
				}
				if !errors.Is(err, want) {
					t.Fatalf("got %v, want %v", err, want)
				}
				if want != ErrUncertain && (!errors.Is(err, ErrDescriptionRefused) || errors.Is(err, ErrUncertain) || errors.Is(err, ErrPushRefused) || !strings.Contains(err.Error(), "The commit arrived")) {
					t.Errorf("expected a final description refusal, not a check: %v", err)
				}
			})
		}
		for code := 400; code <= 451; code++ {
			switch code {
			case 401, 403:
				check(code, nil, ReviewRefusal("description_permission"))
			case 404, 410:
				check(code, nil, ReviewRefusal("description_missing"))
			case 408, 429:
				check(code, nil, ErrUncertain)
			default:
				check(code, nil, ReviewRefusal("description_invalid"))
			}
		}
		for code := 500; code <= 599; code++ {
			check(code, nil, ErrUncertain)
		}
		for _, header := range []http.Header{{"Retry-After": {"60"}}, {"X-Ratelimit-Remaining": {"0"}}} {
			if host == "github" {
				check(403, header, ErrUncertain)
			} else {
				check(403, header, ReviewRefusal("description_permission"))
			}
		}
	}
}

func TestConfirmFastForwardHead(t *testing.T) {
	worktree, first := gitLabPushWorktree(t)
	bare := t.TempDir()
	runGit(t, bare, "init", "--bare", "-q")
	push := func(commit, want string) {
		t.Helper()
		old, err := pushIsolatedCommit(t.Context(), worktree, commit, JobBranch(testJobID), bare, nil, nil)
		if err != nil || old != want {
			t.Fatalf("previous=%q want=%q err=%v", old, want, err)
		}
	}
	push(first, "")
	runGit(t, worktree, "-c", "user.name=Tester", "-c", "user.email=test@example.org", "commit", "--allow-empty", "-m", "next")
	second, err := gitOutput(t.Context(), worktree, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	second = strings.TrimSpace(second)
	push(second, first)
	r := PublishRequest{JobID: testJobID, Repository: "acme/widget", Branch: JobBranch(testJobID), PreviousCommit: strings.Repeat("a", 40), Commit: first, Worktree: worktree, BaseBranch: "main", Title: "Fix", PullNumber: 3}
	pr := PullRequest{Number: 3, URL: "https://github.com/acme/widget/pull/3", State: "open", Body: reviewBody("", "old", "earlier")}
	pr.Head.Ref, pr.Head.Repo.FullName = r.Branch, r.Repository
	pr.Base.Ref, pr.Base.Repo.FullName = r.BaseBranch, r.Repository
	for _, head := range []string{second, strings.Repeat("d", 40)} {
		pr.Head.SHA = head
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { json.NewEncoder(w).Encode(pr) }))
		g := newGitHubPublisher("test", srv.Client(), srv.URL, nil)
		_, err := g.Reconcile(t.Context(), r)
		srv.Close()
		if !errors.Is(err, ErrPublicationAbsent) {
			t.Fatalf("expected a missing correction for another head, got %v", err)
		}
		f := newFakeGitLab(t)
		mr := f.mergeRequest(3, func(m map[string]any) { m["sha"] = head })
		f.list = func(string) string { return "[" + mr + "]" }
		req := gitLabTestRequest()
		req.Commit = first
		if _, err := f.publisher(t, noPush).Reconcile(t.Context(), req); err == nil || len(f.seen()) != 1 {
			t.Fatal("GitLab failed to check and reject a descendant or unrelated head")
		}
	}
}

func TestConfirmGitLabStopsAtChangedIdentity(t *testing.T) {
	for _, changed := range []string{"missing", "replaced", "other commit"} {
		t.Run(changed, func(t *testing.T) {
			f := newFakeGitLab(t)
			r := gitLabTestRequest()
			r.Commit = strings.Repeat("c", 40)
			previous := strings.Repeat("a", 40)
			calls := 0
			f.list = func(string) string {
				calls++
				head, iid := previous, 3
				if calls > 1 {
					switch changed {
					case "missing":
						return "[]"
					case "replaced":
						head, iid = r.Commit, 4
					case "other commit":
						head = strings.Repeat("b", 40)
					}
				}
				return "[" + f.mergeRequest(iid, func(m map[string]any) { m["sha"] = head }) + "]"
			}
			g := f.publisher(t, noPush)
			g.push = func(context.Context, string, string, string, string, string) (string, error) { return previous, nil }
			if _, err := g.Publish(t.Context(), r); !errors.Is(err, ErrUncertain) || calls != 2 || len(f.seen()) != 2 {
				t.Fatalf("unexpected read or write: calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestConfirmGitLabPush(t *testing.T) {
	f := newFakeGitLab(t)
	r := gitLabTestRequest()
	r.PreviousCommit, r.Commit = strings.Repeat("a", 40), strings.Repeat("b", 40)
	reads, pushes := 0, 0
	mr := func(head string) string {
		return f.mergeRequest(3, func(fields map[string]any) { fields["sha"] = head })
	}
	f.list = func(string) string {
		reads++
		if reads < 3 {
			return "[" + mr(r.PreviousCommit) + "]"
		}
		return "[" + mr(r.Commit) + "]"
	}
	f.update = func(string, map[string]string) (int, string) { return 200, mr(r.Commit) }
	g := f.publisher(t, noPush)
	g.push = func(context.Context, string, string, string, string, string) (string, error) {
		pushes++
		return r.PreviousCommit, nil
	}
	out, err := g.Publish(t.Context(), r)
	if err != nil || out.Commit != r.Commit || reads != 3 || pushes != 1 || len(f.seen()) != 4 {
		t.Fatalf("err=%v reads=%d pushes=%d", err, reads, pushes)
	}
}
