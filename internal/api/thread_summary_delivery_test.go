package restapi

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// A finished card names where its newest change went when there is no pull request, in the
// request page's terms: saved in the projects folder, or a zip to download. Only the owner sees it.
func TestThreadListingDeliveryFollowsTheRequestPage(t *testing.T) {
	const (
		zipJob    = "00000000-0000-4000-8000-0000000000a1"
		folderJob = "00000000-0000-4000-8000-0000000000a2"
		noteJob   = "00000000-0000-4000-8000-0000000000a3"
		otherJob  = "00000000-0000-4000-8000-0000000000a4"
	)
	downloads, err := newJobDownloads(filepath.Join(t.TempDir(), "downloads"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{zipJob, noteJob, otherJob} {
		if err := downloads.save(t.Context(), id, testChangeZip(t, "the change")); err != nil {
			t.Fatal(err)
		}
	}
	folders := newFolderRegistry(func() time.Time { return time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC) })
	folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "site", State: "ready"}}})
	handler := &Handler{downloads: downloads, folders: folders}

	changes := []restjobs.ChangedFile{{Path: "footer.html", Added: 1}}
	result := func(id, repository string, limitations ...string) *restjobs.Snapshot {
		return &restjobs.Snapshot{ID: id, Status: restjobs.StatusSucceeded, Request: restjobs.Request{Repository: repository}, Verification: &restjobs.VerificationEvidence{Changes: changes, Limitations: limitations}}
	}
	thread := func(id string, status restjobs.ThreadStatus, job *restjobs.Snapshot) restjobs.ThreadSummary {
		return restjobs.ThreadSummary{ID: id, Status: status, Submitter: "alice", Result: job}
	}
	withPR := thread("pr", restjobs.ThreadStatusDone, result(otherJob, "widget"))
	withPR.PullRequest = &restjobs.ThreadPullRequest{URL: "https://github.com/example/widget/pull/4", Number: 4}
	cases := []struct {
		name   string
		thread restjobs.ThreadSummary
		want   string
	}{
		{name: "pull request", thread: withPR, want: ""},
		{name: "zip", thread: thread("zip", restjobs.ThreadStatusDone, result(zipJob, "widget")), want: "download"},
		{name: "projects folder", thread: thread("folder", restjobs.ThreadStatusDone, result(folderJob, "site")), want: "folder"},
		{name: "notebook", thread: thread("notebook", restjobs.ThreadStatusDone, result(noteJob, "notes", restjobs.LimitationNotebookChecksSkipped)), want: ""},
		{name: "not finished", thread: thread("open", restjobs.ThreadStatusNeedAttention, result(otherJob, "widget")), want: ""},
		{name: "no change", thread: thread("none", restjobs.ThreadStatusDone, nil), want: ""},
	}
	for _, tc := range cases {
		rows := handler.projectDashboardThreadSummaries([]restjobs.ThreadSummary{tc.thread}, "alice")
		if len(rows) != 1 || rows[0].Delivery != tc.want && !(rows[0].Delivery == nil && tc.want == "") {
			t.Errorf("%s: delivery = %+v, want %q", tc.name, rows, tc.want)
		}
		for _, viewer := range []string{"", "bob"} {
			body, err := json.Marshal(handler.projectDashboardThreadSummaries([]restjobs.ThreadSummary{tc.thread}, viewer))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(body), "delivery") {
				t.Errorf("%s: viewer %q saw the delivery: %s", tc.name, viewer, body)
			}
		}
		for _, viewer := range []string{"alice", "bob"} {
			body, err := json.Marshal(handler.projectTeammateThreadRow(tc.thread, viewer, ""))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(body), "delivery") {
				t.Errorf("%s: project listing row for viewer %q carries the delivery: %s", tc.name, viewer, body)
			}
		}
	}
}
