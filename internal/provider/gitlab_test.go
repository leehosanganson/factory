package restprovider

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	gitLabTestToken   = "glpat-provider-test-secret"
	gitLabTestProject = "group/sub/project"
	gitLabTestEscaped = "/api/v4/projects/group%2Fsub%2Fproject"
)

// fakeGitLab is a TLS GitLab API with a private certificate authority. It
// records every request so tests can check what Factory sent.
type fakeGitLab struct {
	t        *testing.T
	server   *httptest.Server
	caFile   string
	mu       sync.Mutex
	requests []fakeGitLabRequest
	list     func(page string) string
	create   func(body map[string]string) (int, string)
	update   func(iid string, body map[string]string) (int, string)
	user     func() (int, string)
	// override, when set, answers every request instead of the fake API.
	override http.HandlerFunc
}

type fakeGitLabRequest struct {
	Method, RequestURI, Body string
	Header                   http.Header
}

func newFakeGitLab(t *testing.T) *fakeGitLab {
	t.Helper()
	fake := &fakeGitLab{t: t}
	fake.list = func(string) string { return `[]` }
	fake.user = func() (int, string) { return http.StatusOK, `{"id":1,"username":"factory-bot"}` }
	fake.server = httptest.NewUnstartedServer(http.HandlerFunc(fake.serve))
	fake.server.Config.ErrorLog = log.New(io.Discard, "", 0)
	fake.server.StartTLS()
	t.Cleanup(fake.server.Close)
	fake.caFile = filepath.Join(t.TempDir(), "gitlab-ca.pem")
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: fake.server.Certificate().Raw})
	if err := os.WriteFile(fake.caFile, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return fake
}

func (f *fakeGitLab) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.requests = append(f.requests, fakeGitLabRequest{Method: r.Method, RequestURI: r.RequestURI, Body: string(body), Header: r.Header.Clone()})
	override := f.override
	f.mu.Unlock()
	if override != nil {
		override(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	reply := func(status int, payload string) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, payload)
	}
	var fields map[string]string
	_ = json.Unmarshal(body, &fields)
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v4/user":
		reply(f.user())
	case r.Method == http.MethodGet && r.URL.RawPath == gitLabTestEscaped+"/merge_requests":
		reply(http.StatusOK, f.list(r.URL.Query().Get("page")))
	case r.Method == http.MethodPost && r.URL.RawPath == gitLabTestEscaped+"/merge_requests" && f.create != nil:
		reply(f.create(fields))
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.RawPath, gitLabTestEscaped+"/merge_requests/") && f.update != nil:
		reply(f.update(strings.TrimPrefix(r.URL.RawPath, gitLabTestEscaped+"/merge_requests/"), fields))
	default:
		reply(http.StatusNotFound, `{"message":"404 Not Found"}`)
	}
}

func (f *fakeGitLab) seen() []fakeGitLabRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeGitLabRequest(nil), f.requests...)
}

func (f *fakeGitLab) rootCAs(t *testing.T) *x509.CertPool {
	t.Helper()
	data, err := os.ReadFile(f.caFile)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		t.Fatal("test CA file has no certificate")
	}
	return pool
}

// publisher builds the production publisher against the fake with the given
// push function in place of git.
func (f *fakeGitLab) publisher(t *testing.T, push func(context.Context, string, string, string, string, string) error) *GitLabPublisher {
	t.Helper()
	publisher, err := NewGitLabPublisher(GitLabConfig{BaseURL: f.server.URL, Token: gitLabTestToken, RootCAs: f.rootCAs(t), CAFile: f.caFile, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	publisher.push = func(ctx context.Context, token, repo, dir, branch, commit string) (string, error) {
		return "", push(ctx, token, repo, dir, branch, commit)
	}
	return publisher
}

func (f *fakeGitLab) mergeRequest(iid int, mutate func(map[string]any)) string {
	mr := map[string]any{
		"iid": iid, "project_id": 41, "source_project_id": 41, "target_project_id": 41,
		"state": "opened", "source_branch": JobBranch(testJobID), "target_branch": "main", "sha": "commit-sha",
		"description": "Verified\n\n<!-- factory-job:" + testJobID + " -->",
		"web_url":     fmt.Sprintf("%s/%s/-/merge_requests/%d", f.server.URL, gitLabTestProject, iid),
	}
	if mutate != nil {
		mutate(mr)
	}
	data, _ := json.Marshal(mr)
	return string(data)
}

func gitLabTestRequest() PublishRequest {
	return PublishRequest{JobID: testJobID, Repository: gitLabTestProject, Worktree: "/private/worktree", Commit: "commit-sha", Title: "Improve widget", Summary: "Verified", BaseBranch: "main"}
}

func noPush(context.Context, string, string, string, string, string) error { return nil }

func TestGitLabMergeRequestHead(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   string
	}{
		{"open", 200, "abc1234"}, {"fork", 200, ""}, {"merged", 200, ""}, {"closed", 200, ""},
		{"denied", 403, ""}, {"gone", 404, ""}, {"limited", 429, ""}, {"down", 503, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeGitLab(t)
			g := f.publisher(t, noPush)
			link := f.server.URL + "/" + gitLabTestProject + "/-/merge_requests/3"
			f.override = func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.RequestURI != gitLabTestEscaped+"/merge_requests/3" {
					t.Errorf("unexpected request: %s %s", r.Method, r.RequestURI)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, f.mergeRequest(3, func(m map[string]any) {
					m["sha"] = "abc1234"
					switch tc.name {
					case "fork":
						m["source_project_id"] = 18
					case "closed", "merged":
						m["state"] = tc.name
					}
				}))
			}
			if g.MergeRequestHead(t.Context(), gitLabTestProject, 3, "https://elsewhere.invalid", "run-1") != "" || len(f.seen()) != 0 {
				t.Fatal("looked up a result on a different server")
			}
			if head := g.MergeRequestHead(t.Context(), gitLabTestProject, 3, link, "run-1"); head != tc.want {
				t.Fatalf("head = %q, want %q", head, tc.want)
			}
			if tc.want != "" && (g.MergeRequestHead(t.Context(), gitLabTestProject, 3, link, "run-1") != tc.want || len(f.seen()) != 1) {
				t.Fatal("did not reuse review")
			}
			if tc.want != "" && (g.MergeRequestHead(t.Context(), gitLabTestProject, 3, link, "run-2") != tc.want || len(f.seen()) != 2) {
				t.Fatal("a new run reused the previous head")
			}
		})
	}
}

func TestGitLabPublisherCreatesMergeRequestWithEncodedProjectPath(t *testing.T) {
	fake := newFakeGitLab(t)
	var created map[string]string
	fake.create = func(body map[string]string) (int, string) {
		created = body
		return http.StatusCreated, fake.mergeRequest(12, nil)
	}
	var pushed []string
	publisher := fake.publisher(t, func(_ context.Context, token, repository, worktree, branch, commit string) error {
		pushed = []string{token, repository, worktree, branch, commit}
		return nil
	})
	outcome, err := publisher.Publish(context.Background(), gitLabTestRequest())
	if err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
	want := Outcome{Provider: "gitlab", Repository: gitLabTestProject, Number: 12, URL: fake.server.URL + "/group/sub/project/-/merge_requests/12", Branch: JobBranch(testJobID), Commit: "commit-sha", State: "open"}
	if outcome != want {
		t.Fatalf("outcome = %+v, want %+v", outcome, want)
	}
	if strings.Join(pushed, " ") != strings.Join([]string{gitLabTestToken, gitLabTestProject, "/private/worktree", JobBranch(testJobID), "commit-sha"}, " ") {
		t.Fatalf("push = %q", pushed)
	}
	if created["source_branch"] != JobBranch(testJobID) || created["target_branch"] != "main" || created["title"] != "Improve widget" || !strings.HasSuffix(created["description"], "<!-- factory-job:"+testJobID+" -->") {
		t.Fatalf("create payload = %v", created)
	}
	requests := fake.seen()
	if len(requests) != 2 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPost {
		t.Fatalf("requests = %+v", requests)
	}
	for _, request := range requests {
		if !strings.HasPrefix(request.RequestURI, gitLabTestEscaped+"/merge_requests") {
			t.Errorf("project path not sent as one encoded segment: %s", request.RequestURI)
		}
		assertGitLabTokenOnlyInHeader(t, request)
	}
	if !strings.Contains(requests[0].RequestURI, "source_branch=factory%2Fjob%2F"+testJobID) || !strings.Contains(requests[0].RequestURI, "state=all") {
		t.Fatalf("lookup query = %s", requests[0].RequestURI)
	}
}

func assertGitLabTokenOnlyInHeader(t *testing.T, request fakeGitLabRequest) {
	t.Helper()
	if request.Header.Get("PRIVATE-TOKEN") != gitLabTestToken {
		t.Errorf("PRIVATE-TOKEN header = %q", request.Header.Get("PRIVATE-TOKEN"))
	}
	if request.Header.Get("Authorization") != "" || strings.Contains(request.RequestURI, gitLabTestToken) || strings.Contains(request.Body, gitLabTestToken) {
		t.Errorf("token sent outside PRIVATE-TOKEN: %+v", request)
	}
	for name, values := range request.Header {
		if name != "Private-Token" && strings.Contains(strings.Join(values, " "), gitLabTestToken) {
			t.Errorf("token sent in header %s", name)
		}
	}
}

func TestGitLabPublisherUpdatesExistingMergeRequestTitle(t *testing.T) {
	fake := newFakeGitLab(t)
	fake.list = func(string) string { return `[` + fake.mergeRequest(5, nil) + `]` }
	fake.create = func(map[string]string) (int, string) {
		t.Error("existing merge request was created again")
		return http.StatusConflict, `{}`
	}
	var updated string
	fake.update = func(iid string, body map[string]string) (int, string) {
		updated = iid + ":" + body["title"]
		return http.StatusOK, fake.mergeRequest(5, nil)
	}
	outcome, err := fake.publisher(t, noPush).Publish(context.Background(), gitLabTestRequest())
	if err != nil || outcome.Number != 5 || updated != "5:Improve widget" {
		t.Fatalf("Publish() = (%+v, %v), update %q", outcome, err, updated)
	}
}

func TestGitLabPublisherTreatsEveryMismatchAfterPushAsUncertain(t *testing.T) {
	for name, mutate := range map[string]func(map[string]any){
		"state closed":  func(mr map[string]any) { mr["state"] = "closed" },
		"state merged":  func(mr map[string]any) { mr["state"] = "merged" },
		"sha":           func(mr map[string]any) { mr["sha"] = "other-sha" },
		"target branch": func(mr map[string]any) { mr["target_branch"] = "develop" },
		"source branch": func(mr map[string]any) { mr["source_branch"] = "factory/job/other" },
		"web_url host": func(mr map[string]any) {
			mr["web_url"] = "https://gitlab.evil.test/group/sub/project/-/merge_requests/12"
		},
		"web_url project": func(mr map[string]any) {
			mr["web_url"] = strings.Replace(mr["web_url"].(string), "/sub/", "/other/", 1)
		},
		"web_url number": func(mr map[string]any) { mr["web_url"] = strings.Replace(mr["web_url"].(string), "/12", "/13", 1) },
		"web_url query":  func(mr map[string]any) { mr["web_url"] = mr["web_url"].(string) + "?x=1" },
		"fork":           func(mr map[string]any) { mr["source_project_id"] = 99 },
		"other project":  func(mr map[string]any) { mr["project_id"] = 99 },
		"marker":         func(mr map[string]any) { mr["description"] = "Verified" },
		"other marker":   func(mr map[string]any) { mr["description"] = "<!-- factory-job:other -->" },
		"zero iid":       func(mr map[string]any) { mr["iid"] = 0 },
	} {
		t.Run("create "+name, func(t *testing.T) {
			fake := newFakeGitLab(t)
			fake.create = func(map[string]string) (int, string) { return http.StatusCreated, fake.mergeRequest(12, mutate) }
			if _, err := fake.publisher(t, noPush).Publish(context.Background(), gitLabTestRequest()); !errors.Is(err, ErrUncertain) {
				t.Fatalf("Publish() error = %v, want ErrUncertain", err)
			}
		})
		if name == "source branch" {
			// A merge request from another branch is not this job's; the lookup ignores it.
			continue
		}
		t.Run("existing "+name, func(t *testing.T) {
			fake := newFakeGitLab(t)
			fake.list = func(string) string { return `[` + fake.mergeRequest(12, mutate) + `]` }
			fake.create = func(map[string]string) (int, string) {
				t.Error("a mismatched existing merge request led to a create")
				return http.StatusCreated, fake.mergeRequest(13, nil)
			}
			_, err := fake.publisher(t, noPush).Publish(context.Background(), gitLabTestRequest())
			if !errors.Is(err, ErrUncertain) {
				t.Fatalf("Publish() error = %v, want ErrUncertain", err)
			}
		})
	}
}

func TestGitLabPublisherRejectsBadResponsesWithoutLeakingToken(t *testing.T) {
	oversize := `[]` + strings.Repeat(" ", maxGitLabResponseBytes)
	for name, response := range map[string]struct {
		status int
		body   string
	}{
		"server error":   {http.StatusInternalServerError, `{"message":"` + gitLabTestToken + `"}`},
		"forbidden":      {http.StatusForbidden, gitLabTestToken},
		"null entry":     {http.StatusOK, `[null]`},
		"empty entry":    {http.StatusOK, `[{}]`},
		"missing iid":    {http.StatusOK, `[{"source_branch":"other"}]`},
		"missing branch": {http.StatusOK, `[{"iid":1}]`},
		"malformed":      {http.StatusOK, `[{`},
		"trailing":       {http.StatusOK, `[] []`},
		"null":           {http.StatusOK, `null`},
		"empty":          {http.StatusOK, ``},
		"oversize":       {http.StatusOK, oversize},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeGitLab(t)
			fake.override = func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected %s after invalid lookup", r.Method)
				}
				w.WriteHeader(response.status)
				_, _ = io.WriteString(w, response.body)
			}
			publisher := fake.publisher(t, noPush)
			_, publishErr := publisher.Publish(context.Background(), gitLabTestRequest())
			if !errors.Is(publishErr, ErrUncertain) {
				t.Errorf("Publish() error = %v, want ErrUncertain", publishErr)
			}
			_, reconcileErr := publisher.Reconcile(context.Background(), gitLabTestRequest())
			pingErr := publisher.Ping(context.Background())
			for _, err := range []error{publishErr, reconcileErr, pingErr} {
				if err == nil || strings.Contains(err.Error(), gitLabTestToken) {
					t.Errorf("error = %v; want a failure that does not name the token", err)
				}
			}
		})
	}
}

func TestGitLabPublisherDoesNotFollowRedirects(t *testing.T) {
	var followed sync.Map
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed.Store(r.URL.Path, r.Header.Get("PRIVATE-TOKEN"))
		_, _ = io.WriteString(w, `{"username":"elsewhere"}`)
	}))
	defer target.Close()
	fake := newFakeGitLab(t)
	fake.override = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}
	publisher := fake.publisher(t, noPush)
	if err := publisher.Ping(context.Background()); err == nil {
		t.Fatal("Ping() followed a redirect")
	}
	if _, err := publisher.Publish(context.Background(), gitLabTestRequest()); !errors.Is(err, ErrUncertain) {
		t.Fatalf("Publish() error = %v, want ErrUncertain", err)
	}
	followed.Range(func(key, value any) bool {
		t.Errorf("redirect followed to %v with token %q", key, value)
		return true
	})
}

func TestGitLabPublisherDoesNotCallAPIAfterPushFailure(t *testing.T) {
	fake := newFakeGitLab(t)
	publisher := fake.publisher(t, func(context.Context, string, string, string, string, string) error {
		return errors.New("simulated push failure")
	})
	if _, err := publisher.Publish(context.Background(), gitLabTestRequest()); !errors.Is(err, ErrUncertain) {
		t.Fatalf("Publish() error = %v, want ErrUncertain", err)
	}
	if requests := fake.seen(); len(requests) != 0 {
		t.Fatalf("API called after push failure: %+v", requests)
	}
}

func TestGitLabPublisherRejectsInvalidRequestBeforePush(t *testing.T) {
	fake := newFakeGitLab(t)
	for _, repository := range []string{"project", "group/../project", "group/project.git", "group/%2e/project"} {
		pushed := false
		request := gitLabTestRequest()
		request.Repository = repository
		_, err := fake.publisher(t, func(context.Context, string, string, string, string, string) error { pushed = true; return nil }).Publish(context.Background(), request)
		if err == nil || errors.Is(err, ErrUncertain) || pushed {
			t.Errorf("repository %q: error=%v pushed=%v", repository, err, pushed)
		}
	}
}

func TestGitLabPublisherPing(t *testing.T) {
	fake := newFakeGitLab(t)
	if err := fake.publisher(t, noPush).Ping(context.Background()); err != nil {
		t.Fatalf("Ping() error = %v", err)
	}
	requests := fake.seen()
	if len(requests) != 1 || requests[0].RequestURI != "/api/v4/user" {
		t.Fatalf("requests = %+v", requests)
	}
	assertGitLabTokenOnlyInHeader(t, requests[0])
	fake.user = func() (int, string) { return http.StatusOK, `{"username":""}` }
	if err := fake.publisher(t, noPush).Ping(context.Background()); err == nil {
		t.Fatal("Ping() accepted an empty identity")
	}
	fake.user = func() (int, string) { return http.StatusUnauthorized, `{"message":"401 Unauthorized"}` }
	if err := fake.publisher(t, noPush).Ping(context.Background()); err == nil {
		t.Fatal("Ping() accepted a rejected token")
	}
}

func TestGitLabPublisherTrustsPrivateCAOnlyFromCAFile(t *testing.T) {
	fake := newFakeGitLab(t)
	withoutCA, err := NewGitLabPublisher(GitLabConfig{BaseURL: fake.server.URL, Token: gitLabTestToken, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := withoutCA.Ping(context.Background()); err == nil {
		t.Fatal("Ping() trusted a private CA that was not configured")
	}
	if requests := fake.seen(); len(requests) != 0 {
		t.Fatalf("request reached the server without a trusted certificate: %+v", requests)
	}
	if err := fake.publisher(t, noPush).Ping(context.Background()); err != nil {
		t.Fatalf("Ping() with ca_file error = %v", err)
	}
}

func TestNewGitLabPublisherRejectsUnsafeBaseURL(t *testing.T) {
	for _, base := range []string{"", "http://gitlab.example.com", "https://gitlab.example.com/", "https://gitlab.example.com/gitlab", "https://user@gitlab.example.com", "https://gitlab.example.com?x=1", "https://gitlab.example.com#x", "https://"} {
		if _, err := NewGitLabPublisher(GitLabConfig{BaseURL: base, Token: gitLabTestToken}); err == nil {
			t.Errorf("base URL %q accepted", base)
		}
	}
	if _, err := NewGitLabPublisher(GitLabConfig{BaseURL: "https://gitlab.example.com"}); err == nil {
		t.Error("empty token accepted")
	}
}

func TestGitLabPublisherReconcile(t *testing.T) {
	request := gitLabTestRequest()
	request.Branch = JobBranch(testJobID)
	t.Run("found", func(t *testing.T) {
		fake := newFakeGitLab(t)
		fake.list = func(string) string {
			return `[` + fake.mergeRequest(9, func(mr map[string]any) { mr["source_branch"] = "unrelated" }) + `,` + fake.mergeRequest(12, nil) + `]`
		}
		outcome, err := fake.publisher(t, failPushForTest(t)).Reconcile(context.Background(), request)
		if err != nil || outcome.Number != 12 || outcome.Provider != "gitlab" || outcome.State != "open" {
			t.Fatalf("Reconcile() = (%+v, %v)", outcome, err)
		}
		for _, seen := range fake.seen() {
			if seen.Method != http.MethodGet {
				t.Fatalf("Reconcile wrote to GitLab: %+v", seen)
			}
		}
	})
	t.Run("unresolved", func(t *testing.T) {
		fake := newFakeGitLab(t)
		_, err := fake.publisher(t, failPushForTest(t)).Reconcile(context.Background(), request)
		if err != ErrPublicationAbsent || !strings.Contains(err.Error(), "unresolved") {
			t.Fatalf("Reconcile() error = %v, want unresolved", err)
		}
	})
	t.Run("ambiguous", func(t *testing.T) {
		fake := newFakeGitLab(t)
		fake.list = func(string) string { return `[` + fake.mergeRequest(12, nil) + `,` + fake.mergeRequest(13, nil) + `]` }
		_, err := fake.publisher(t, failPushForTest(t)).Reconcile(context.Background(), request)
		if err == nil || !strings.Contains(err.Error(), "unavailable") {
			t.Fatalf("Reconcile() error = %v, want unavailable", err)
		}
	})
	t.Run("pages", func(t *testing.T) {
		fake := newFakeGitLab(t)
		fake.list = func(page string) string {
			if page == "1" {
				items := make([]string, 100)
				for index := range items {
					items[index] = fake.mergeRequest(100+index, func(mr map[string]any) { mr["source_branch"] = "unrelated" })
				}
				return `[` + strings.Join(items, ",") + `]`
			}
			return `[` + fake.mergeRequest(12, nil) + `]`
		}
		outcome, err := fake.publisher(t, failPushForTest(t)).Reconcile(context.Background(), request)
		if err != nil || outcome.Number != 12 {
			t.Fatalf("Reconcile() = (%+v, %v)", outcome, err)
		}
	})
}

func failPushForTest(t *testing.T) func(context.Context, string, string, string, string, string) error {
	return func(context.Context, string, string, string, string, string) error {
		t.Error("Reconcile pushed")
		return errors.New("unexpected push")
	}
}

func TestGitLabPublisherRejectsOversizeResponse(t *testing.T) {
	request := gitLabTestRequest()
	request.Branch = JobBranch(testJobID)
	fake := newFakeGitLab(t)
	fake.list = func(string) string { return `[` + fake.mergeRequest(12, nil) + `]` }
	if _, err := fake.publisher(t, failPushForTest(t)).Reconcile(context.Background(), request); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	fake.list = func(string) string {
		return `[` + fake.mergeRequest(12, nil) + `]` + strings.Repeat(" ", maxGitLabResponseBytes)
	}
	if _, err := fake.publisher(t, failPushForTest(t)).Reconcile(context.Background(), request); err == nil {
		t.Fatal("Reconcile() accepted a response over the size limit")
	}
}

func TestGitLabReview(t *testing.T) {
	for _, tc := range []struct{ name, state, sha, user, legacy, wantState, wantHead, wantBy string }{
		{"open", "opened", "abc1234", "", "", "waiting", "abc1234", ""},
		{"merged", "merged", "abc1234", "Fern", "Older", "merged", "abc1234", "Fern"},
		{"legacy", "merged", "abc1234", "", "Lee", "merged", "abc1234", "Lee"},
		{"anonymous", "merged", "invalid", "", "", "merged", "", ""},
		{"closed", "closed", "abc1234", "Fern", "", "closed", "abc1234", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeGitLab(t)
			publisher := fake.publisher(t, noPush)
			link := fake.server.URL + "/" + gitLabTestProject + "/-/merge_requests/3"
			const mergedAt = "2026-02-01T10:00:00Z"
			fake.override = func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, fake.mergeRequest(3, func(fields map[string]any) {
					fields["state"], fields["sha"] = tc.state, tc.sha
					fields["merge_commit_sha"] = "def5678"
					fields["author"] = map[string]string{"username": "Author"}
					fields["merged_at"] = mergedAt
					if tc.user != "" {
						fields["merge_user"] = map[string]string{"username": tc.user}
					}
					if tc.legacy != "" {
						fields["merged_by"] = map[string]string{"username": tc.legacy}
					}
				}))
			}
			review := publisher.Review(t.Context(), gitLabTestProject, 3, link, "run-1")
			if review == nil || review.State != tc.wantState || review.Head != tc.wantHead || review.By != tc.wantBy || review.Base != "main" {
				t.Fatalf("unexpected review: %+v", review)
			}
			if tc.state == "merged" {
				if review.At == nil || review.At.Format(time.RFC3339) != mergedAt {
					t.Errorf("merge time = %v", review.At)
				}
			} else if review.At != nil {
				t.Errorf("unexpected merge time: %v", review.At)
			}
		})
	}
}
