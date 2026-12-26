package restapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func testChangeZip(t *testing.T, text string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	file, err := writer.Create("READ-ME.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func downloadUploadBody(content []byte) string {
	return fmt.Sprintf(`{"generation":3,"owner_token":%q,"worker_id":"worker-1","boot_id":"boot-1","zip":%q}`, remoteTestToken, base64.StdEncoding.EncodeToString(content))
}

func TestWorkerSendsTheChangeDownloadForItsAttempt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "downloads")
	store := &remoteWorkerStoreFake{}
	manager := newTestManager(t, restjobs.Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 10, MaxEventsPerJob: 10, MaxTaskBytes: 128})
	handler, err := New(manager, testAPIKeyObject(t), Config{
		MaxRequestBodyBytes: 2048,
		MaxTaskBytes:        128,
		RepositoryAliases:   map[string]struct{}{"widget": {}},
		Ready:               func() bool { return true },
		ReadyError:          func(context.Context) error { return nil },
		RemoteWorkerAPI:     &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store},
		FileStore:           filestore.NewFolder(dir),
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/worker/attempts/" + remoteTestJobID + "/download"
	content := testChangeZip(t, "the change")

	if response := remoteRequest(handler, path, downloadUploadBody(content), "wrong-secret"); response.Code != http.StatusUnauthorized {
		t.Fatalf("wrong secret: %d", response.Code)
	}
	if response := remoteRequest(handler, path, downloadUploadBody([]byte("not a zip")), remoteTestSecret); response.Code != http.StatusBadRequest {
		t.Fatalf("not a zip: %d", response.Code)
	}
	store.heartbeatErr = restjobs.ErrStaleAttempt
	if response := remoteRequest(handler, path, downloadUploadBody(content), remoteTestSecret); response.Code == http.StatusOK {
		t.Fatalf("a Worker that lost the attempt saved a download")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("download saved for a lost attempt: %v", err)
	}
	store.heartbeatErr = nil
	if response := remoteRequest(handler, path, downloadUploadBody(content), remoteTestSecret); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"recorded"`) {
		t.Fatalf("upload: %d %s", response.Code, response.Body.String())
	}
	files, err := manager.ReadyFiles(t.Context(), []string{remoteTestJobID})
	if err != nil {
		t.Fatal(err)
	}
	saved := filepath.Join(dir, files[remoteTestJobID].Key)
	got, err := os.ReadFile(saved)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("saved download differs: %v", err)
	}
	if info, err := os.Stat(saved); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("download readable by others: %v %v", info.Mode(), err)
	}
}

func TestOnlyTheOwnerDownloadsAFinishedChange(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	h := newPrincipalTestHandler(t, manager,
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true},
	)
	h.config.DashboardOperatorID = "admin"
	downloads, err := newJobDownloads(filepath.Join(t.TempDir(), "downloads"))
	if err != nil {
		t.Fatal(err)
	}
	h.downloads = downloads
	job, _, err := manager.AdmitAs("download-job", "alice", restjobs.Request{Repository: "widget", Task: "fix the hours"})
	if err != nil {
		t.Fatal(err)
	}
	content := testChangeZip(t, "the change")
	if err := downloads.save(t.Context(), job.ID, content); err != nil {
		t.Fatal(err)
	}
	get := func(who, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		if who == "admin" {
			h.ServeAsDashboardOperator(w, r)
		} else {
			h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: who, Role: "submitter"})
		}
		return w
	}
	path := "/v1/jobs/" + job.ID + "/download"
	// A Job still running has no download yet.
	if response := get("alice", path); response.Code != http.StatusNotFound {
		t.Fatalf("queued job download: %d", response.Code)
	}
	claim, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	response := get("alice", path)
	if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), content) || response.Header().Get("Content-Type") != "application/zip" || !strings.HasPrefix(response.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("owner download: %d %v", response.Code, response.Header())
	}
	for _, who := range []string{"bob", "admin"} {
		if response := get(who, path); response.Code != http.StatusNotFound {
			t.Fatalf("%s downloaded alice's change: %d", who, response.Code)
		}
	}
	downloads.objects = filestore.NewFolder("/dev/null")
	if err := downloads.save(t.Context(), job.ID, content); err == nil {
		t.Fatal("saved to unavailable store")
	}
	if got := get("alice", path); got.Code != http.StatusServiceUnavailable || !strings.Contains(got.Body.String(), "file store") {
		t.Fatalf("unavailable download: %d", got.Code)
	}
	if expired, err := downloads.files.ExpiredFiles(t.Context(), time.Now().Add(time.Hour)); err != nil || len(expired) != 1 {
		t.Fatal("failed upload not pending", err)
	}
	detail := get("alice", "/v1/jobs/"+job.ID)
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `"download":true`) {
		t.Fatalf("owner detail does not offer the download: %s", detail.Body.String())
	}
	if other := get("bob", "/v1/jobs/"+job.ID); strings.Contains(other.Body.String(), `"download"`) {
		t.Fatalf("another person sees the download: %s", other.Body.String())
	}
}

func newJobDownloads(dir string) (*jobDownloads, error) {
	objects := filestore.NewFolder(filepath.Join(dir, "objects"))
	return &jobDownloads{dir: dir, files: &restjobs.LocalManager{}, objects: objects}, objects.Check(context.Background())
}

func TestDownloadsKeepOldResultsAndCheckIntegrity(t *testing.T) {
	d, err := newJobDownloads(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	zip := testChangeZip(t, "first")
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", 0)
	legacy := filepath.Join(d.dir, id+".zip")
	if err := os.WriteFile(legacy, zip, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := d.read(ctx, id); err != nil || !bytes.Equal(got, zip) {
		t.Fatal("legacy download", err)
	}
	current := testChangeZip(t, "new")
	for i := range 202 {
		if err := d.save(ctx, fmt.Sprintf("00000000-0000-4000-8000-%012d", i), current); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := d.read(ctx, id); err != nil || !bytes.Equal(got, current) {
		t.Fatal("lost download", err)
	}
	files, err := d.files.ReadyFiles(ctx, []string{id})
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{len(current), len(current) - 1} {
		if err := os.WriteFile(filepath.Join(d.dir, "objects", files[id].Key), make([]byte, size), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := d.read(ctx, id); err != errDownloadUnavailable {
			t.Fatal("corrupt download", err)
		}
	}
	if got, err := os.ReadFile(legacy); err != nil || !bytes.Equal(got, zip) {
		t.Fatal("changed legacy file")
	}
}

func TestThreadDetailOffersDownloadsOnlyToTheOwner(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	h := newTestHandler(t, manager, nil)
	h.config.DashboardOperatorID = "admin"
	downloads, err := newJobDownloads(filepath.Join(t.TempDir(), "downloads"))
	if err != nil {
		t.Fatal(err)
	}
	h.downloads = downloads
	threads := map[string]string{}
	for _, who := range []string{"alice", "admin"} {
		created, _, err := manager.AdmitThreadAs("download-"+who, who, restjobs.Request{Repository: "widget", Task: who + " task"})
		if err != nil {
			t.Fatal(err)
		}
		threads[who] = created.Thread.ID
		claim, err := manager.ClaimNextAttemptForWorker("worker", "boot")
		if err != nil {
			t.Fatal(err)
		}
		if err := downloads.save(t.Context(), claim.Attempt.JobID, testChangeZip(t, who)); err != nil {
			t.Fatal(err)
		}
		if err := manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
			t.Fatal(err)
		}
	}
	view := func(threadID string, principal *restserver.Principal) string {
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/threads/"+threadID, nil)
		if principal == nil {
			h.ServeAsDashboardOperator(res, req)
		} else {
			h.ServeAsDashboardSubmitter(res, req, *principal)
		}
		if res.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	if body := view(threads["alice"], &restserver.Principal{ID: "alice", Role: "submitter"}); !strings.Contains(body, `"download":true`) {
		t.Errorf("owner's thread does not offer the download: %s", body)
	}
	if body := view(threads["alice"], nil); strings.Contains(body, `"download"`) {
		t.Errorf("operator sees another person's download: %s", body)
	}
	if body := view(threads["admin"], nil); !strings.Contains(body, `"download":true`) {
		t.Errorf("operator's own thread does not offer the download: %s", body)
	}
}
