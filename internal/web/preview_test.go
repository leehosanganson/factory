package restweb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type previewStore struct {
	fail  bool
	calls int
}

func (s *previewStore) ListJobs(ctx context.Context, snapshot, before uint64, limit int) (restjobs.JobPage, error) {
	s.calls++
	if limit != 25 || snapshot != 0 || before != 0 {
		return restjobs.JobPage{}, errors.New("unbounded request")
	}
	if s.fail {
		return restjobs.JobPage{}, errors.New("private storage error")
	}
	return restjobs.JobPage{Jobs: []restjobs.JobSummary{{ID: "job-<script>", Status: restjobs.StatusQueued}}, HasMore: true}, nil
}
func (s *previewStore) ListThreads(ctx context.Context, snapshot, before uint64, limit int) (restjobs.ThreadPage, error) {
	s.calls++
	if limit != 25 || snapshot != 0 || before != 0 {
		return restjobs.ThreadPage{}, errors.New("unbounded request")
	}
	return restjobs.ThreadPage{Threads: []restjobs.ThreadSummary{{ID: "thread-safe", Status: restjobs.ThreadStatusInProgress}}, HasMore: true}, nil
}

func (*previewStore) ProjectAccess(context.Context) (restjobs.ProjectAccessState, error) {
	return restjobs.ProjectAccessState{AllOpen: true}, nil
}

// unreadAccess fails, and says that everything is open.
type unreadAccess struct{}

func (unreadAccess) ProjectAccess(context.Context) (restjobs.ProjectAccessState, error) {
	return restjobs.ProjectAccessState{AllOpen: true}, errors.New("private storage error")
}

func TestPreviewRequestBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, peer, host, path, method string
		status                         int
	}{
		{"ipv4", "127.0.0.1:1234", "localhost:8080", "/ui/preview", "GET", 200},
		{"ipv6", "[::1]:1234", "[::1]:8080", "/ui/preview", "GET", 200},
		{"remote peer", "192.0.2.1:1234", "localhost", "/ui/preview", "GET", 404},
		{"external authority", "127.0.0.1:1234", "external.example", "/ui/preview", "GET", 404},
		{"public name through the proxy", "172.18.0.5:1234", "factory.example.com", "/ui/preview", "GET", 404},
		{"query", "127.0.0.1:1234", "localhost", "/ui/preview?task=secret", "GET", 404},
		{"other path", "127.0.0.1:1234", "localhost", "/ui/preview/", "GET", 404},
		{"mutation", "127.0.0.1:1234", "localhost", "/ui/preview", "POST", 405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &previewStore{}
			request := httptest.NewRequest(tc.method, tc.path, nil)
			request.RemoteAddr, request.Host = tc.peer, tc.host
			request.Header.Set("X-Forwarded-For", "127.0.0.1")
			request.Header.Set("X-Forwarded-Host", "localhost")
			response := httptest.NewRecorder()
			NewLocalPreview(store, store, store).ServeHTTP(response, request)
			if response.Code != tc.status {
				t.Fatalf("status = %d, want %d", response.Code, tc.status)
			}
			if tc.status != 200 && store.calls != 0 {
				t.Fatal("rejected request read storage")
			}
			if response.Header().Get("Cache-Control") != "no-store" || len(response.Result().Cookies()) != 0 {
				t.Fatal("preview must not cache or create a session")
			}
			if tc.status == 200 {
				for _, expected := range []string{"job-&lt;script&gt;", "thread-safe", "Showing the first 25 Jobs", "Showing the first 25 Threads"} {
					if !strings.Contains(response.Body.String(), expected) {
						t.Errorf("missing %q", expected)
					}
				}
				if strings.Contains(response.Body.String(), "<script>") {
					t.Fatal("unescaped identifier")
				}
			}
		})
	}
}

func TestPreviewStorageErrorsAreRedacted(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fail   bool
		access previewAccess
		calls  int
	}{
		{"runs cannot be read", true, &previewStore{}, 1},
		{"access cannot be read", false, unreadAccess{}, 0},
		{"no access store", false, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &previewStore{fail: tc.fail}
			request := httptest.NewRequest("GET", "/ui/preview", nil)
			request.RemoteAddr, request.Host = "127.0.0.1:1234", "localhost"
			response := httptest.NewRecorder()
			NewLocalPreview(store, store, tc.access).ServeHTTP(response, request)
			if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "private") || store.calls != tc.calls {
				t.Fatalf("unsafe error response after %d reads: %d %s", store.calls, response.Code, response.Body.String())
			}
		})
	}
}
