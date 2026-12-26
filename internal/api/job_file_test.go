package restapi

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// testChangeFilesZip builds a change zip with a READ-ME and the given files under files/.
func testChangeFilesZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entries := map[string][]byte{"READ-ME.txt": []byte("read me")}
	for name, content := range files {
		entries["files/"+name] = content
	}
	for name, content := range entries {
		file, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestOwnerPreviewsAChangedFileOnly(t *testing.T) {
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
	job, _, err := manager.AdmitAs("preview-job", "alice", restjobs.Request{Repository: "widget", Task: "update the page"})
	if err != nil {
		t.Fatal(err)
	}
	page := []byte("<!doctype html><h1>Hours</h1>")
	secret := []byte("the secret text")
	zipContent := testChangeFilesZip(t, map[string][]byte{
		"index.html":   page,
		"secret.txt":   secret,
		"picture.html": {0x00, 0x01, 0x02},
		"big.html":     bytes.Repeat([]byte("a"), maxJobPreviewBytes+1),
		"broken.html":  {0xff, 0xfe, 'h', 'i'},
	})
	if err := downloads.save(t.Context(), job.ID, zipContent); err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNext()
	if err != nil {
		t.Fatal(err)
	}
	evidence := restjobs.VerificationEvidence{Changes: []restjobs.ChangedFile{
		{Path: "index.html", Added: 1},
		{Path: "picture.html", Binary: true},
		{Path: "big.html", Added: 1},
		{Path: "broken.html", Added: 1},
		{Path: "docs/index.html", Added: 1},
	}}
	if err := manager.RecordVerificationEvidence(claim.ID, evidence); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(claim.ID, restjobs.StatusSucceeded); err != nil {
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
	fileURL := func(relative string) string {
		return "/v1/jobs/" + job.ID + "/files?path=" + url.QueryEscape(relative)
	}

	response := get("alice", fileURL("index.html"))
	if response.Code != http.StatusOK || response.Body.String() != string(page) {
		t.Fatalf("owner preview: %d %q", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("preview content type: %q", got)
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("preview cache control: %q", got)
	}
	if got := response.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("preview nosniff: %q", got)
	}
	if got := response.Header().Get("Content-Security-Policy"); got != "sandbox; default-src 'none'" {
		t.Fatalf("preview content security policy: %q", got)
	}

	for name, path := range map[string]string{
		"traversal":            fileURL("../secret.txt"),
		"nested traversal":     fileURL("files/../secret.txt"),
		"absolute path":        fileURL("/etc/passwd"),
		"backslash":            fileURL(`..\secret.txt`),
		"empty path":           "/v1/jobs/" + job.ID + "/files",
		"dot segment":          fileURL("./index.html"),
		"control character":    fileURL("index.html\n"),
		"escaping change path": fileURL("../escape.html"),
	} {
		response := get("alice", path)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", name, response.Code, response.Body.String())
		}
	}
	for name, path := range map[string]string{
		"unlisted zip entry":  fileURL("secret.txt"),
		"path not in changes": fileURL("docs/index.html"),
		"binary change":       fileURL("picture.html"),
	} {
		response := get("alice", path)
		if response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), string(secret)) {
			t.Fatalf("%s: %d %s", name, response.Code, response.Body.String())
		}
	}
	if response := get("alice", fileURL("big.html")); response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too large: %d", response.Code)
	}
	if response := get("alice", fileURL("broken.html")); response.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("invalid UTF-8: %d %s", response.Code, response.Body.String())
	}
	for _, who := range []string{"bob", "admin"} {
		if response := get(who, fileURL("index.html")); response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), string(page)) {
			t.Fatalf("%s previewed alice's file: %d", who, response.Code)
		}
	}
	if response := get("alice", "/v1/jobs/"+job.ID+"/files?path=index.html"); response.Code != http.StatusOK {
		t.Fatalf("owner preview after wrong-owner checks: %d", response.Code)
	}
}

func TestJobFilePreviewRefusesWhatIsNotAFinishedChange(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	h := newPrincipalTestHandler(t, manager,
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
	)
	downloads, err := newJobDownloads(filepath.Join(t.TempDir(), "downloads"))
	if err != nil {
		t.Fatal(err)
	}
	h.downloads = downloads
	job, _, err := manager.AdmitAs("preview-queued", "alice", restjobs.Request{Repository: "widget", Task: "update the page"})
	if err != nil {
		t.Fatal(err)
	}
	// A zip that exists while the Job is still queued must not be previewed.
	if err := downloads.save(t.Context(), job.ID, testChangeFilesZip(t, map[string][]byte{"index.html": []byte("<p>draft</p>")})); err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNext()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.RecordVerificationEvidence(claim.ID, restjobs.VerificationEvidence{Changes: []restjobs.ChangedFile{{Path: "index.html", Added: 1}}}); err != nil {
		t.Fatal(err)
	}
	path := "/v1/jobs/" + job.ID + "/files?path=index.html"
	r := httptest.NewRequest(http.MethodGet, path, nil)
	w := httptest.NewRecorder()
	h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: "alice", Role: "submitter"})
	if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "draft") {
		t.Fatalf("running job previewed: %d %s", w.Code, w.Body.String())
	}
}

func TestJobFilePreviewIsReadOnly(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	h := newPrincipalTestHandler(t, manager,
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
	)
	downloads, err := newJobDownloads(filepath.Join(t.TempDir(), "downloads"))
	if err != nil {
		t.Fatal(err)
	}
	h.downloads = downloads
	job, _, err := manager.AdmitAs("preview-method", "alice", restjobs.Request{Repository: "widget", Task: "update the page"})
	if err != nil {
		t.Fatal(err)
	}
	if err := downloads.save(t.Context(), job.ID, testChangeFilesZip(t, map[string][]byte{"index.html": []byte("<p>page</p>")})); err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNext()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.RecordVerificationEvidence(claim.ID, restjobs.VerificationEvidence{Changes: []restjobs.ChangedFile{{Path: "index.html", Added: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(claim.ID, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		r := httptest.NewRequest(method, "/v1/jobs/"+job.ID+"/files?path=index.html", nil)
		w := httptest.NewRecorder()
		h.serveJobFile(w, r, job.ID, restserver.Principal{ID: "alice", Role: "submitter"})
		if w.Code != http.StatusMethodNotAllowed || strings.Contains(w.Body.String(), "page") {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
		if allow := w.Header().Get("Allow"); allow != http.MethodGet {
			t.Fatalf("%s allow header: %q", method, allow)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/jobs/"+job.ID+"/files?path=index.html", nil)
	w := httptest.NewRecorder()
	h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: "alice", Role: "submitter"})
	if w.Code == http.StatusOK {
		t.Fatalf("POST through the router reached the preview: %d", w.Code)
	}
}

// Opened in a tab of its own, a changed page would look like part of Factory, so only a frame gets it as a page.
func TestChangedFileIsAPageOnlyInAFrame(t *testing.T) {
	for _, test := range []struct {
		query, destination string
		want               bool
	}{
		{"?path=index.html", "iframe", false},
		{"?path=index.html&view=page", "iframe", true},
		{"?path=index.html&view=page", "", true}, // Plain HTTP on a home network: the browser does not say.
		{"?path=index.html&view=page", "document", false},
		{"?path=index.html&view=page", "empty", false},
		{"?path=index.html&view=page", "object", false},
	} {
		r := httptest.NewRequest(http.MethodGet, "/v1/jobs/x/files"+test.query, nil)
		if test.destination != "" {
			r.Header.Set("Sec-Fetch-Dest", test.destination)
		}
		if got := previewsAsPage(r); got != test.want {
			t.Errorf("%s to %q as a page = %v, want %v", test.query, test.destination, got, test.want)
		}
	}
}
