package restapi

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const fakeGHScript = `#!/bin/sh
set -eu
state="$FAKE_GH_STATE"
[ "$1" = api ] || exit 2
shift
endpoint="$1"
shift
method=GET
while [ $# -gt 0 ]; do
  if [ "$1" = "--method" ]; then method="$2"; shift 2; else shift; fi
done
if [ -e "$state/forbidden" ]; then
  echo "gh: Resource not accessible by personal access token (HTTP 403)" >&2
  exit 1
fi
case "$method $endpoint" in
  "GET repos/octo/gadgets/issues") cat "$state/candidates.json" ;;
  "GET repos/octo/gadgets/issues/"*) cat "$state/issue-${endpoint##*/}.json" ;;
  "DELETE repos/octo/gadgets/issues/"*) echo "$endpoint" >> "$state/deleted.log" ;;
  *) echo "unexpected $method $endpoint" >&2; exit 1 ;;
esac
`

const issueOneJSON = `{"id":101,"number":1,"title":"Fix the login page","body":"Users see a blank page.","state":"open","html_url":"https://github.com/octo/gadgets/issues/1","updated_at":"2026-01-02T03:04:05Z","labels":[{"name":"factory"}]}`

// newIntakeFakeGH puts a fake gh first on PATH. Its state directory holds the
// candidate list, per-issue bodies, a DELETE log, and an optional 403 marker.
func newIntakeFakeGH(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fakeGHScript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "candidates.json"), []byte("["+issueOneJSON+"]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "issue-1.json"), []byte(issueOneJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_GH_STATE", state)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return state
}

func intakeCall(h *Handler, method, path, body string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	h.ServeAsDashboardOperator(response, request)
	return response
}

func TestIssueIntakeNeedsDurableStore(t *testing.T) {
	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	for _, call := range []struct{ method, path, body string }{
		{http.MethodGet, "/v1/intake", ""},
		{http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`},
	} {
		response := intakeCall(h, call.method, call.path, call.body)
		if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"durable_store_required"`) {
			t.Fatalf("%s %s: %d %s", call.method, call.path, response.Code, response.Body.String())
		}
	}
}

func TestIssueIntakeSubmitterGetsNotFound(t *testing.T) {
	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/v1/intake", nil)
	h.ServeAsDashboardSubmitter(response, request, restserver.Principal{ID: "alice", Role: "submitter"})
	if response.Code != http.StatusNotFound {
		t.Fatalf("submitter intake read: %d %s", response.Code, response.Body.String())
	}
}

func newPostgresIntakeFixture(t *testing.T) (*restjobs.PostgresStore, *Handler) {
	t.Helper()
	store, h, _ := newPostgresIntakeFixtureDB(t)
	return store, h
}

// newPostgresIntakeFixtureDB also returns the raw connection, so a test can inject a database fault.
func newPostgresIntakeFixtureDB(t *testing.T) (*restjobs.PostgresStore, *Handler, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL issue intake tests")
	}
	admin, err := openAPIPostgresDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	var schemaBytes [12]byte
	if _, err := rand.Read(schemaBytes[:]); err != nil {
		t.Fatal(err)
	}
	schema := "factory_intake_test_" + hex.EncodeToString(schemaBytes[:])
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	})
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(4)
	store, err := restjobs.NewPostgresStore(db, restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 2, MaxRecords: 64, MaxEventsPerJob: 8, MaxTaskBytes: 4096})
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })

	dir := t.TempDir()
	secretPath := filepath.Join(dir, "model-key-secret")
	if err := os.WriteFile(secretPath, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret, err := restserver.LoadModelKeySecret(secretPath)
	if err != nil {
		t.Fatal(err)
	}
	key, err := restserver.LoadAPIKey(writeAPIKey(t, testAPIKey))
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(store, key, Config{
		MaxRequestBodyBytes: 8192,
		MaxTaskBytes:        4096,
		RepositoryAliases:   map[string]struct{}{"widget": {}},
		DashboardOperatorID: "admin",
		ModelKeySecret:      secret,
		GitHubTokenFile:     filepath.Join(dir, "github-token.json"),
		GitHubProjectsFile:  filepath.Join(dir, "projects.json"),
		Ready:               func() bool { return true },
		ReadyError:          func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return store, h, db
}

func TestPostgresIssueIntakeAdmitsLabelledIssueOnceAsOperator(t *testing.T) {
	state := newIntakeFakeGH(t)
	store, h := newPostgresIntakeFixture(t)
	fake := newFakeGitHub(t)
	h.github.apiBase = fake.URL
	h.github.client = &http.Client{Timeout: time.Second}
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if response := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`); response.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", response.Code, response.Body.String())
	}
	ctx := context.Background()
	if err := h.pollIssueIntake(ctx); err != nil {
		t.Fatalf("first poll: %v", err)
	}
	if got := threadCount(t, store); got != 1 {
		t.Fatalf("threads after first poll = %d, want 1", got)
	}
	page, err := store.ListThreads(ctx, 0, 0, 10)
	if err != nil || len(page.Threads) != 1 {
		t.Fatalf("list threads: %v %+v", err, page)
	}
	if page.Threads[0].Submitter != "admin" {
		t.Fatalf("thread submitter = %q, want the operator who enabled intake", page.Threads[0].Submitter)
	}
	if err := h.pollIssueIntake(ctx); err != nil {
		t.Fatalf("repeat poll: %v", err)
	}
	if got := threadCount(t, store); got != 1 {
		t.Fatalf("threads after repeat poll = %d, want 1 (no duplicate)", got)
	}
	if _, err := os.Stat(filepath.Join(state, "deleted.log")); err != nil {
		t.Fatalf("trigger label removal was not requested: %v", err)
	}
}

func threadCount(t *testing.T, store *restjobs.PostgresStore) int {
	t.Helper()
	page, err := store.ListThreads(context.Background(), 0, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	return len(page.Threads)
}

func TestPostgresIssueIntakeFailsClosedWhenOtherAdapterOwnsLabel(t *testing.T) {
	newIntakeFakeGH(t)
	store, h := newPostgresIntakeFixture(t)
	fake := newFakeGitHub(t)
	h.github.apiBase = fake.URL
	h.github.client = &http.Client{Timeout: time.Second}
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if _, err := store.RegisterIntakeOwner(context.Background(), "octo/gadgets", "factory", restjobs.IntakeOwnerWebhook); err != nil {
		t.Fatal(err)
	}
	response := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "intake_owner_conflict") || !strings.Contains(response.Body.String(), "Ask your administrator.") {
		t.Fatalf("enable against webhook owner: %d %s", response.Code, response.Body.String())
	}
	if rows, err := store.ListIntakeSources(context.Background()); err != nil || len(rows) != 0 {
		t.Fatalf("a rejected enable must not save a setting: %v %+v", err, rows)
	}
	if got := threadCount(t, store); got != 0 {
		t.Fatalf("threads = %d, want 0", got)
	}
}

// A failure after the owner row is written must roll the owner back too, so no
// owner is left registered without its dashboard setting; a retry then converges.
func TestPostgresIssueIntakeRollsBackOwnerWhenSettingWriteFails(t *testing.T) {
	newIntakeFakeGH(t)
	store, h, db := newPostgresIntakeFixtureDB(t)
	fake := newFakeGitHub(t)
	h.github.apiBase = fake.URL
	h.github.client = &http.Client{Timeout: time.Second}
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if _, err := db.Exec(`CREATE FUNCTION fail_intake_write() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected write failure'; END $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER fail_intake_write BEFORE INSERT ON factory_intake_sources FOR EACH ROW EXECUTE FUNCTION fail_intake_write()`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	response := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("enable with failing write: %d %s", response.Code, response.Body.String())
	}
	if _, err := store.GetIntakeOwner(ctx, "octo/gadgets", "factory"); !errors.Is(err, restjobs.ErrIntakeOwnerNotRegistered) {
		t.Fatalf("owner after failed enable = %v, want not registered", err)
	}
	if rows, err := store.ListIntakeSources(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("setting after failed enable: %v %+v", err, rows)
	}
	if _, err := db.Exec(`DROP TRIGGER fail_intake_write ON factory_intake_sources`); err != nil {
		t.Fatal(err)
	}
	if response := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`); response.Code != http.StatusOK {
		t.Fatalf("retry after the fault clears: %d %s", response.Code, response.Body.String())
	}
	owner, err := store.GetIntakeOwner(ctx, "octo/gadgets", "factory")
	if err != nil || owner.Kind != restjobs.IntakeOwnerPoller || owner.Generation != 1 {
		t.Fatalf("owner after retry = %+v, %v; want one poller registration", owner, err)
	}
}

func TestPostgresIssueIntakeReportsIssuesPermissionAsLastError(t *testing.T) {
	state := newIntakeFakeGH(t)
	_, h := newPostgresIntakeFixture(t)
	fake := newFakeGitHub(t)
	h.github.apiBase = fake.URL
	h.github.client = &http.Client{Timeout: time.Second}
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if response := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`); response.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", response.Code, response.Body.String())
	}
	if err := os.WriteFile(filepath.Join(state, "forbidden"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.pollIssueIntake(context.Background()); err == nil {
		t.Fatal("forbidden poll succeeded")
	}
	response := intakeCall(h, http.MethodGet, "/v1/intake", "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"last_error":"issues_forbidden"`) {
		t.Fatalf("list after 403: %d %s", response.Code, response.Body.String())
	}
}

func TestPostgresIssueIntakeRejectsNonOperatorAndBadLabel(t *testing.T) {
	newIntakeFakeGH(t)
	_, h := newPostgresIntakeFixture(t)
	fake := newFakeGitHub(t)
	h.github.apiBase = fake.URL
	h.github.client = &http.Client{Timeout: time.Second}
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	response := httptest.NewRecorder()
	h.ServeAsDashboardSubmitter(response, httptest.NewRequest(http.MethodPut, "/v1/intake/gadgets", strings.NewReader(`{"enabled":true,"label":"factory"}`)), restserver.Principal{ID: "alice", Role: "submitter"})
	if response.Code != http.StatusNotFound {
		t.Fatalf("submitter enable: %d %s", response.Code, response.Body.String())
	}
	if bad := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":" factory"}`); bad.Code != http.StatusBadRequest {
		t.Fatalf("padded label: %d %s", bad.Code, bad.Body.String())
	}
	if missing := intakeCall(h, http.MethodPut, "/v1/intake/nope", `{"enabled":true,"label":"factory"}`); missing.Code != http.StatusNotFound {
		t.Fatalf("unknown alias: %d %s", missing.Code, missing.Body.String())
	}
}
