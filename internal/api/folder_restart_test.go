package restapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// A folder job's result line survives a Controller restart: the new handler, on the
// reopened store, rebuilds it from the stored job without any in-memory record.
func TestFolderResultSurvivesControllerRestart(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "jobs.db")
	open := func() *restjobs.SQLiteStore {
		t.Helper()
		store, err := restjobs.OpenSQLiteStore(path, managerConfig(4, 8, 8))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		return store
	}
	store := open()
	job, _, err := store.AdmitAs("folder-job", "alice", restjobs.Request{Repository: "site", Task: "add a contact page"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	evidence := restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{}, Changes: []restjobs.ChangedFile{{Path: "contact.html", Added: 3}}}
	if err := store.RecordVerificationEvidenceForAttempt(claim.Attempt, evidence); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	queued, _, err := store.AdmitAs("queued-folder-job", "alice", restjobs.Request{Repository: "site", Task: "not started yet"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}

	store = open()
	handler := newPrincipalTestHandler(t, store,
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true})
	handler.config.DashboardOperatorID = "admin"
	// The Worker's last report listed the project; a fresh Controller has no publish record.
	handler.folders.mu.Lock()
	handler.folders.projects = []FolderProject{{Name: "site", Versioned: true, State: "ready"}}
	handler.folders.mu.Unlock()

	wantLine := `"folder_result":{"project":"site","branch":"factory/` + job.ID[:8] + `","applied":false,"undone":false}`
	operator := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(operator, httptest.NewRequest(http.MethodGet, "/v1/jobs/"+job.ID, nil))
	if operator.Code != http.StatusOK || !strings.Contains(operator.Body.String(), wantLine) {
		t.Fatalf("operator detail after restart status=%d body=%s", operator.Code, operator.Body.String())
	}
	teammate := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(teammate, httptest.NewRequest(http.MethodGet, "/v1/jobs/"+job.ID, nil), restserver.Principal{ID: "alice", Role: "submitter"})
	if teammate.Code != http.StatusOK || !strings.Contains(teammate.Body.String(), wantLine) {
		t.Fatalf("submitter detail after restart status=%d body=%s", teammate.Code, teammate.Body.String())
	}

	notYet := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(notYet, httptest.NewRequest(http.MethodGet, "/v1/jobs/"+queued.ID, nil))
	if notYet.Code != http.StatusOK || strings.Contains(notYet.Body.String(), "folder_result") {
		t.Fatalf("queued folder job offered a result: status=%d body=%s", notYet.Code, notYet.Body.String())
	}
}
