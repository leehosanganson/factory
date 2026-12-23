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
	if body := f.want(t, "alice", http.MethodGet, preview, "", http.StatusOK); body != page {
		t.Errorf("preview = %q, want the changed page", body)
	}
	for _, who := range []string{"admin", "bob"} {
		if body := f.want(t, who, http.MethodGet, preview, "", http.StatusNotFound); strings.Contains(body, "Hours") {
			t.Errorf("%s read a page of alice's change", who)
		}
	}
	for _, query := range []string{"?path=", "?path=a.html&path=b.html", "?path=a.html&job=other", "?file=a.html"} {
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
	f.want(t, "admin", http.MethodPost, "/git/projects", link, http.StatusCreated)
	if body := f.want(t, "admin", http.MethodGet, "/git/projects", "", http.StatusOK); !strings.Contains(body, `"alias":"site"`) {
		t.Errorf("link projects = %s", body)
	}
	f.want(t, "alice", http.MethodGet, "/git/projects", "", http.StatusNotFound)
	f.want(t, "alice", http.MethodPost, "/git/projects", link, http.StatusNotFound)
	f.want(t, "alice", http.MethodDelete, "/git/projects/site", "", http.StatusNotFound)
	f.want(t, "admin", http.MethodDelete, "/git/projects/site", "", http.StatusOK)
}
