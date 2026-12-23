package restweb

import (
	"archive/zip"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestDashboardPreviewsAChangedPage(t *testing.T) {
	downloads := t.TempDir()
	f := newAssignedTicketFixture(t, func(config *restapi.Config) { config.DownloadsDir = downloads })
	const page = "<!doctype html><h1>Hours</h1>"
	const file = "pages/opening hours.html"
	id := f.ticket(t, "alice", "site", "widget", "Update the page")
	_, job, _, err := f.manager.AdmitThreadJobAs(id, "first", "alice", restjobs.Request{Repository: "widget", Task: "Update the page"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.RecordVerificationEvidence(job.ID, restjobs.VerificationEvidence{Changes: []restjobs.ChangedFile{{Path: file, Added: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Finish(job.ID, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	archive, err := os.Create(filepath.Join(downloads, job.ID+".zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	writer := zip.NewWriter(archive)
	entry, err := writer.Create("files/" + file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte(page)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	files := "/jobs/" + job.ID + "/files"
	preview := files + "?path=pages%2Fopening%20hours.html"
	response := f.call(t, "alice", http.MethodGet, preview, "")
	if response.Code != http.StatusOK || response.Body.String() != page {
		t.Errorf("preview = %d %q, want the changed page", response.Code, response.Body)
	}
	// Opened on its own, the text must not run as a page of the dashboard.
	for name, want := range map[string]string{
		"Content-Type":            "text/plain; charset=utf-8",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox; default-src 'none'",
		"Cache-Control":           "no-store",
	} {
		if got := response.Header().Values(name); len(got) != 1 || got[0] != want {
			t.Errorf("preview %s = %q, want %q", name, got, want)
		}
	}
	// For the preview frame it is a page, under a policy of its own that allows its inline styles and nothing else.
	const policy = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
	framed := f.call(t, "alice", http.MethodGet, preview+"&view=page", "")
	if framed.Code != http.StatusOK || framed.Body.String() != page {
		t.Errorf("framed preview = %d %q, want the changed page", framed.Code, framed.Body)
	}
	for name, want := range map[string]string{
		"Content-Type":            "text/html; charset=utf-8",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": policy,
		"X-Frame-Options":         "SAMEORIGIN",
		"Cache-Control":           "no-store",
	} {
		if got := framed.Header().Values(name); len(got) != 1 || got[0] != want {
			t.Errorf("framed preview %s = %q, want %q", name, got, want)
		}
	}
	for _, who := range []string{"admin", "bob"} {
		f.want(t, who, http.MethodGet, preview+"&view=page", "", http.StatusNotFound)
		if body := f.want(t, who, http.MethodGet, preview, "", http.StatusNotFound); strings.Contains(body, "Hours") {
			t.Errorf("%s read a page of alice's change", who)
		}
	}
	for _, query := range []string{"?path=", "?path=a.html&path=b.html", "?path=a.html&job=other", "?view=page", "?path=a.html&view=", "?path=a.html&view=text", "?path=a.html&view=page&view=page", "?file=a.html"} {
		f.want(t, "alice", http.MethodGet, files+query, "", http.StatusNotFound)
	}
	f.want(t, "alice", http.MethodPost, files, "", http.StatusNotFound)
}

func TestDashboardAdminManagesLinkProjects(t *testing.T) {
	f := newAssignedTicketFixture(t, func(config *restapi.Config) {
		config.GitLinkProjectsFile = filepath.Join(t.TempDir(), "links.json")
		config.GitHubProjectsRemote = true
	})
	const link = `{"url":"https://gitlab.com/group/site"}`
	admin := f.session["admin"]
	f.session["admin"] = webSession{cookie: admin.cookie, csrf: "wrong"}
	f.want(t, "admin", http.MethodPost, "/git/projects", link, http.StatusForbidden)
	f.session["admin"] = admin
	f.want(t, "admin", http.MethodPost, "/git/projects", link, http.StatusCreated)
	if body := f.want(t, "admin", http.MethodGet, "/git/projects", "", http.StatusOK); !strings.Contains(body, `"alias":"site"`) {
		t.Errorf("link projects = %s", body)
	}
	f.want(t, "alice", http.MethodGet, "/git/projects", "", http.StatusNotFound)
	f.want(t, "alice", http.MethodPost, "/git/projects", link, http.StatusNotFound)
	f.want(t, "alice", http.MethodDelete, "/git/projects/site", "", http.StatusNotFound)
	f.want(t, "admin", http.MethodDelete, "/git/projects/site", "", http.StatusOK)
}
