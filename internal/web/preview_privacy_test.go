package restweb

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/jobs"
)

type previewListCall struct {
	before, snapshot uint64
	limit            int
}

type previewFixture struct {
	jobs                  []restjobs.Snapshot
	threads               []restjobs.Thread
	jobCalls, threadCalls []previewListCall
}

func (f *previewFixture) ListJobs(_ context.Context, before, snapshot uint64, limit int) (restjobs.JobPage, error) {
	f.jobCalls = append(f.jobCalls, previewListCall{before, snapshot, limit})
	page := restjobs.JobPage{SnapshotSequence: 987654321, NextSequence: 876543210, HasMore: len(f.jobs) > limit}
	for i := 0; i < len(f.jobs) && i < limit; i++ {
		j := f.jobs[i]
		page.Jobs = append(page.Jobs, restjobs.JobSummary{ID: j.ID, Status: j.Status, CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt})
	}
	return page, nil
}

func (f *previewFixture) ListThreads(_ context.Context, before, snapshot uint64, limit int) (restjobs.ThreadPage, error) {
	f.threadCalls = append(f.threadCalls, previewListCall{before, snapshot, limit})
	page := restjobs.ThreadPage{SnapshotSequence: 987654321, NextSequence: 876543210, HasMore: len(f.threads) > limit}
	for i := 0; i < len(f.threads) && i < limit; i++ {
		th := f.threads[i]
		page.Threads = append(page.Threads, restjobs.ThreadSummary{ID: th.ID, Status: th.Status, CreatedAt: th.CreatedAt, UpdatedAt: th.UpdatedAt, CompletedAt: th.CompletedAt})
	}
	return page, nil
}

func (*previewFixture) ProjectAccess(context.Context) (restjobs.ProjectAccessState, error) {
	return restjobs.ProjectAccessState{AllOpen: true}, nil
}

func populatedPreviewFixture() *previewFixture {
	f := &previewFixture{}
	at := time.Date(2097, 11, 23, 12, 34, 56, 0, time.UTC)
	for i := 0; i < 26; i++ {
		f.jobs = append(f.jobs, restjobs.Snapshot{
			ID: fmt.Sprintf("job-%02d", i), Status: restjobs.StatusRunning, CreatedAt: at, UpdatedAt: at,
			Submitter: "PRIVATE_JOB_OWNER", Request: restjobs.Request{Repository: "PRIVATE_REPOSITORY", Task: "PRIVATE_TASK"},
			Verification: &restjobs.VerificationEvidence{Reply: "PRIVATE_REPLY", Limitations: []string{"PRIVATE_LIMITATION"}},
			Provider:     &restjobs.ProviderOutcome{URL: "https://PRIVATE_PROVIDER/path", Branch: "PRIVATE_BRANCH"},
			Worker:       &restjobs.WorkerSummary{WorkerID: "PRIVATE_WORKER", BootID: "PRIVATE_BOOT"},
			Progress:     &restjobs.ProgressSummary{Stage: "PRIVATE_STAGE", State: "PRIVATE_STATE"},
		})
		f.threads = append(f.threads, restjobs.Thread{
			ID: fmt.Sprintf("thread-%02d", i), Status: restjobs.ThreadStatusDone, CreatedAt: at, UpdatedAt: at,
			Submitter: "PRIVATE_THREAD_OWNER", Owner: "PRIVATE_OWNER", JobIDs: []string{"PRIVATE_MEMBER_JOB"}, CompletedAt: &at, CompletedBy: "PRIVATE_COMPLETER",
		})
	}
	f.jobs[0].ID = `<script>alert("job")</script>&`
	f.threads[0].ID = `<img src=x onerror="thread">&`
	return f
}

func previewRequest(method, path string) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	r.RemoteAddr = "127.0.0.1:45678"
	r.Host = "localhost:8080"
	return r
}

func assertPreviewNoSession(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	if cookies := response.Header().Values("Set-Cookie"); len(cookies) != 0 {
		t.Errorf("preview sets cookies: %v", cookies)
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", response.Header().Get("Cache-Control"))
	}
	for _, marker := range []string{cookieName, "PRIVATE_COOKIE", "PRIVATE_TOKEN", `"csrf"`, "/ui/session", "<script", "<form"} {
		if strings.Contains(response.Body.String(), marker) {
			t.Errorf("preview contains session or active content marker %q", marker)
		}
	}
}

func TestLocalPreviewAllowlistedSummariesAndBoundedListing(t *testing.T) {
	f := populatedPreviewFixture()
	handler := NewLocalPreview(f, f, f)
	var firstBody string
	for _, withCookie := range []bool{false, true} {
		r := previewRequest(http.MethodGet, "/ui/preview")
		if withCookie {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: "PRIVATE_COOKIE"})
			r.Header.Set("Authorization", "Bearer PRIVATE_TOKEN")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, r)
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
		}
		assertPreviewNoSession(t, response)
		if got := response.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Errorf("Content-Type = %q", got)
		}
		body := response.Body.String()
		if withCookie && body != firstBody {
			t.Error("cookie or token changed the anonymous preview")
		}
		firstBody = body
		for _, marker := range []string{"PRIVATE_", "PRIVATE_OWNER", "2097", "987654321", "876543210", "job-25", "thread-25"} {
			if strings.Contains(body, marker) {
				t.Errorf("preview leaked non-allowlisted value %q", marker)
			}
		}
		rows := regexp.MustCompile(`<div class="(?:job|thread)-row">.*?</div>`).FindAllString(body, -1)
		if len(rows) != 50 {
			t.Fatalf("rendered %d rows, want 25 Threads and 25 Jobs", len(rows))
		}
		for i := 0; i < 25; i++ {
			wantThread := fmt.Sprintf(`<div class="thread-row"><code class="job-link">%s</code><span class="status done">done</span></div>`, html.EscapeString(f.threads[i].ID))
			wantJob := fmt.Sprintf(`<div class="job-row"><code class="job-link">%s</code><span class="status running">running</span></div>`, html.EscapeString(f.jobs[i].ID))
			if rows[i] != wantThread || rows[i+25] != wantJob {
				t.Errorf("row %d does not contain only escaped ID and status: %q / %q", i, rows[i], rows[i+25])
			}
		}
		for _, kind := range []string{"Threads", "Jobs"} {
			if !strings.Contains(body, "Showing the first 25 "+kind+". Sign in to see more.") {
				t.Errorf("missing bounded %s notice", kind)
			}
		}
	}
	for name, calls := range map[string][]previewListCall{"jobs": f.jobCalls, "threads": f.threadCalls} {
		if len(calls) != 2 {
			t.Fatalf("%s listing calls = %v, want two", name, calls)
		}
		for _, call := range calls {
			if call != (previewListCall{0, 0, 25}) {
				t.Errorf("%s listing arguments = %+v, want (0, 0, 25)", name, call)
			}
		}
	}
}

func TestLocalPreviewRejectsRemotePeersAndForgedForwarding(t *testing.T) {
	for _, tc := range []struct{ name, peer, host string }{
		{"remote IPv4", "192.0.2.10:1234", "localhost:8080"},
		{"remote IPv6", "[2001:db8::1]:1234", "[::1]:8080"},
		{"missing peer port", "127.0.0.1", "localhost"},
		{"hostname peer", "localhost:1234", "localhost"},
		{"nonlocal authority", "127.0.0.1:1234", "attacker.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := populatedPreviewFixture()
			r := previewRequest(http.MethodGet, "/ui/preview")
			r.RemoteAddr, r.Host = tc.peer, tc.host
			r.Header.Set("Forwarded", `for=127.0.0.1;host=localhost;proto=https`)
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
			r.Header.Set("X-Real-IP", "127.0.0.1")
			r.Header.Set("X-Forwarded-Host", "localhost")
			r.Header.Set("X-Forwarded-Proto", "https")
			response := httptest.NewRecorder()
			NewLocalPreview(f, f, f).ServeHTTP(response, r)
			if response.Code != http.StatusNotFound {
				t.Errorf("status = %d, want 404", response.Code)
			}
			assertPreviewNoSession(t, response)
			if len(f.jobCalls)+len(f.threadCalls) != 0 {
				t.Error("rejected request read preview data")
			}
		})
	}
}

func TestLocalPreviewDeniesNonGETAndSessionRoutes(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{http.MethodHead, "/ui/preview", http.StatusMethodNotAllowed},
		{http.MethodPost, "/ui/preview", http.StatusMethodNotAllowed},
		{http.MethodPut, "/ui/preview", http.StatusMethodNotAllowed},
		{http.MethodPatch, "/ui/preview", http.StatusMethodNotAllowed},
		{http.MethodDelete, "/ui/preview", http.StatusMethodNotAllowed},
		{http.MethodOptions, "/ui/preview", http.StatusMethodNotAllowed},
		{http.MethodGet, "/ui/session", http.StatusNotFound},
		{http.MethodPost, "/ui/login", http.StatusNotFound},
		{http.MethodGet, "/ui/preview?limit=100", http.StatusNotFound},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			f := populatedPreviewFixture()
			response := httptest.NewRecorder()
			NewLocalPreview(f, f, f).ServeHTTP(response, previewRequest(tc.method, tc.path))
			if response.Code != tc.status {
				t.Errorf("status = %d, want %d", response.Code, tc.status)
			}
			if tc.status == http.StatusMethodNotAllowed && response.Header().Get("Allow") != http.MethodGet {
				t.Errorf("Allow = %q, want GET", response.Header().Get("Allow"))
			}
			assertPreviewNoSession(t, response)
			if len(f.jobCalls)+len(f.threadCalls) != 0 {
				t.Error("denied request read preview data")
			}
		})
	}
}
