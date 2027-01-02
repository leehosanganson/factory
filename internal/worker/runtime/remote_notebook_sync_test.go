package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

// notebookFakeController is a Controller stand-in for the notebook sync endpoint. answer picks the
// status and body for the nth request, counting from 1.
type notebookFakeController struct {
	mu       sync.Mutex
	requests []notebookSyncRequest
	answer   func(n int, req notebookSyncRequest) (int, string)
}

func (f *notebookFakeController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req notebookSyncRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.requests = append(f.requests, req)
	n := len(f.requests)
	f.mu.Unlock()
	status, body := f.answer(n, req)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func (f *notebookFakeController) snapshot() []notebookSyncRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]notebookSyncRequest(nil), f.requests...)
}

const notebookEmptySync = `{"hot":false,"ops":[]}`

// runNotebookSyncUntil runs the Worker's sync loop against a fake Controller until the requests
// seen satisfy done, then stops the loop and returns every request it sent.
func runNotebookSyncUntil(t *testing.T, answer func(int, notebookSyncRequest) (int, string), done func([]notebookSyncRequest) bool) []notebookSyncRequest {
	t.Helper()
	fake := &notebookFakeController{answer: answer}
	server := httptest.NewServer(fake)
	defer server.Close()
	previousIdle, previousHot := notebookSyncInterval, notebookHotInterval
	notebookSyncInterval, notebookHotInterval = 2*time.Millisecond, time.Millisecond
	defer func() { notebookSyncInterval, notebookHotInterval = previousIdle, previousHot }()

	const secret = "0123456789abcdef0123456789abcdef"
	config := restserver.RemoteWorkerConfig{ControllerBaseURL: server.URL, SharedSecretFile: "/run/worker-secret", WorkerID: "worker-a", Repositories: map[string]string{"widget": "/srv/widget"}, HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"profile": {Executable: "pi", Args: []string{"{system_prompt}", "{task}"}, Repositories: []string{"widget"}}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 1024}, ProjectsFolder: t.TempDir()}
	client, err := newRemoteWorkerClient(config, []byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	client.bootID = "boot-a"
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runNotebookSync(ctx, config, client)
	}()
	defer func() {
		cancel()
		<-stopped
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !done(fake.snapshot()) {
		if time.Now().After(deadline) {
			t.Fatalf("sync did not reach the expected point after %d requests", len(fake.snapshot()))
		}
		time.Sleep(time.Millisecond)
	}
	return fake.snapshot()
}

// resultIDs lists the result IDs one request carried.
func resultIDs(req notebookSyncRequest) []string {
	ids := make([]string, 0, len(req.Results))
	for _, result := range req.Results {
		ids = append(ids, result.ID)
	}
	return ids
}

// createOps hands the Worker two create calls in one sync answer.
func createOps(ids ...string) string {
	ops := make([]string, 0, len(ids))
	for i, id := range ids {
		ops = append(ops, `{"id":"`+id+`","kind":"create","notebook":"","args":{"title":"Trip `+string(rune('A'+i))+`","template":"blank"},"queued_ms":0}`)
	}
	return `{"hot":true,"ops":[` + strings.Join(ops, ",") + `]}`
}

func TestNotebookWorkerPostsEachResultInItsOwnRequest(t *testing.T) {
	requests := runNotebookSyncUntil(t, func(n int, _ notebookSyncRequest) (int, string) {
		if n == 1 {
			return http.StatusOK, createOps("op-one", "op-two")
		}
		return http.StatusOK, notebookEmptySync
	}, func(reqs []notebookSyncRequest) bool {
		posted := 0
		for _, req := range reqs {
			posted += len(req.Results)
		}
		return posted >= 2
	})
	seen := map[string]bool{}
	for _, req := range requests {
		if len(req.Results) > 1 {
			t.Fatalf("one request carried %d results, want at most 1: %v", len(req.Results), resultIDs(req))
		}
		for _, id := range resultIDs(req) {
			seen[id] = true
		}
	}
	if !seen["op-one"] || !seen["op-two"] {
		t.Fatalf("results posted = %v, want op-one and op-two", seen)
	}
}

func TestNotebookWorkerDropsResultsTheControllerPermanentlyRefuses(t *testing.T) {
	refusedBody := `{"error":{"code":"invalid_request","message":"Request is invalid."}}`
	for _, tc := range []struct {
		status int
		keep   bool
	}{
		{http.StatusBadRequest, false},
		{http.StatusUnauthorized, false},
		{http.StatusNotFound, false},
		{http.StatusConflict, false},
		{http.StatusTooManyRequests, true},
		{http.StatusInternalServerError, true},
		{http.StatusServiceUnavailable, true},
	} {
		requests := runNotebookSyncUntil(t, func(n int, req notebookSyncRequest) (int, string) {
			switch {
			case n == 1:
				return http.StatusOK, createOps("op-refused")
			case n == 2:
				return tc.status, refusedBody
			}
			return http.StatusOK, notebookEmptySync
		}, func(reqs []notebookSyncRequest) bool { return len(reqs) >= 3 })
		retried := len(requests) >= 3 && len(requests[2].Results) == 1 && requests[2].Results[0].ID == "op-refused"
		if retried != tc.keep {
			t.Fatalf("status %d: result retried=%v, want %v; requests=%+v", tc.status, retried, tc.keep, requests)
		}
	}
}

func TestNotebookWorkerReportsAnOversizeResultAsPageTooLarge(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	created := deliverNow(ctx, root, notebookCallFor(t, "c1", "create", "", map[string]string{"title": "Big notes", "template": "blank"}))
	if !created.OK {
		t.Fatalf("create: %+v", created)
	}
	var made struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(created.Data, &made); err != nil || made.Name == "" {
		t.Fatalf("create data=%s err=%v", created.Data, err)
	}
	// Each "<" is six bytes once JSON escapes it, so 200000 of them pass the page limit and
	// still make a result larger than the sync body the Controller accepts.
	big := filepath.Join(root, made.Name, "pages", "big.md")
	if err := os.WriteFile(big, []byte(strings.Repeat("<", 200000)), 0o644); err != nil {
		t.Fatal(err)
	}
	result := deliverNow(ctx, root, notebookCallFor(t, "c2", "read_page", made.Name, map[string]string{"path": "pages/big.md"}))
	if result.OK || result.Code != "page_too_large" {
		t.Fatalf("oversize read: ok=%v code=%q message=%q, want page_too_large", result.OK, result.Code, result.Message)
	}
}

func TestNotebookCallReceivedTooLongAgoIsNotRun(t *testing.T) {
	root := t.TempDir()
	call := notebookCallFor(t, "old", "create", "", map[string]string{"title": "Late trip"})
	result := runNotebookDelivery(context.Background(), root, call, time.Now().Add(-(notebookCallMaxQueued + time.Second)))
	if result.OK || result.Code != "timeout" || result.Message != notebookTimeoutMessage {
		t.Fatalf("old receipt: %+v", result)
	}
	if scan, _ := scanProjectsFolder(context.Background(), root); len(scan) != 0 {
		t.Fatalf("a call received too long ago changed the folder: %+v", scan)
	}
	fresh := runNotebookDelivery(context.Background(), root, call, time.Now())
	if !fresh.OK {
		t.Fatalf("fresh receipt should run: %+v", fresh)
	}
}
